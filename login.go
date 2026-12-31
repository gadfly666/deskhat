package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/oauth"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
	"github.com/gadfly666/deskhat/internal/ui"
)

// login gets the account's secret and who it belongs to: from stdin with
// --token-stdin; else the stored token of the account the workspace already
// uses, when it still works; else a device-flow login.
func login(o setupOptions, adapter service.Adapter, base account.Base, workspace string, stores tokenstore.Stores, stdin io.Reader, stderr io.Writer) (tokenstore.Secret, service.User, error) {
	out := ui.New(stderr)
	if o.tokenStdin {
		token, err := readToken(stdin)
		if err != nil {
			return tokenstore.Secret{}, service.User{}, err
		}
		user, err := whoAmI(adapter, base, token)
		return tokenstore.Secret{Token: token}, user, err
	}

	if prev, ok := previousAccount(workspace, adapter.Name(), base); ok {
		sec, _, err := stores.Get(prev.String())
		switch {
		case err == nil:
			user, err := whoAmI(adapter, base, sec.Token)
			if err == nil && user.Username == prev.Username {
				out.Done(prev.String()+" already has a working token", "No login needed.")
				return sec, user, nil
			}
			if err != nil && !errors.Is(err, service.ErrTokenRejected) {
				return tokenstore.Secret{}, service.User{}, err
			}
			out.Info("the stored token of "+prev.String()+" no longer works", "Logging in again.")
		case errors.Is(err, tokenstore.ErrNotFound):
		default:
			// A locked or hanging store: a new login couldn't be stored either.
			return tokenstore.Secret{}, service.User{}, err
		}
	}

	sec, err := deviceLogin(o, adapter, base, stderr)
	if err != nil {
		return tokenstore.Secret{}, service.User{}, err
	}
	user, err := whoAmI(adapter, base, sec.Token)
	return sec, user, err
}

func whoAmI(adapter service.Adapter, base account.Base, token string) (service.User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	user, err := adapter.WhoAmI(ctx, base, token)
	if errors.Is(err, service.ErrTokenRejected) {
		return user, &ui.Problem{Err: err, Head: base.Host + " rejected the token",
			Body: "Check that it is valid, has not expired, and has these scopes:\n" + ui.Bold(strings.ReplaceAll(adapter.DeviceFlow(base).Scope, " ", ", "))}
	}
	if err != nil {
		return user, fmt.Errorf("asking %s who the token belongs to: %w", base.Host, err)
	}
	return user, nil
}

// deviceLogin runs the OAuth device flow: it shows a code and a URL, opens a
// browser when there is one, and polls until the login is approved.
func deviceLogin(o setupOptions, adapter service.Adapter, base account.Base, stderr io.Writer) (tokenstore.Secret, error) {
	flow := adapter.DeviceFlow(base)
	clientID, own, err := chooseClientID(o.clientID, adapter, base)
	if err != nil {
		return tokenstore.Secret{}, err
	}
	if clientID == "" {
		return tokenstore.Secret{}, needsClientID(adapter, base)
	}

	ctx := context.Background()
	dc, err := oauth.RequestCode(ctx, flow.CodeURL, clientID, flow.Scope)
	if errors.Is(err, oauth.ErrNoCode) {
		p := &ui.Problem{Err: err, Head: err.Error(), Body: "Check the client ID, and that its app allows device logins."}
		if !own {
			p.Body = "deskhat's built-in client ID may no longer work. Use an OAuth app of your own with " +
				ui.Code("--client-id <id>") + ", or a token with " + ui.Code("--token-stdin") + "."
		}
		return tokenstore.Secret{}, p
	}
	if err != nil {
		return tokenstore.Secret{}, err
	}

	open := dc.VerificationURI
	if flow.OpenCompleteURI && dc.VerificationURIComplete != "" {
		open = dc.VerificationURIComplete
	}
	copied := ""
	if flow.CopyCode && runtime.GOOS == "darwin" && runHelper("pbcopy", nil, dc.UserCode) == nil {
		copied = " (copied to the clipboard)"
	}
	expiresIn := time.Duration(dc.ExpiresIn) * time.Second
	steps := "Enter it at " + ui.Code(dc.VerificationURI)
	if !own {
		steps += fmt.Sprintf("\nThe page names %s's app, which deskhat logs in through.", adapter.CLI().Name)
	}
	out := ui.New(stderr)
	out.Info(fmt.Sprintf("your one-time code for %s: %s%s", base.Host, ui.Code(dc.UserCode), copied), steps)
	openBrowser(open, o.browser, stderr)
	stop := out.Spin(ui.Muted("Waiting for approval. The code expires in " + minutes(expiresIn) + "."))
	tok, err := oauth.Poll(ctx, flow.TokenURL, clientID, dc)
	stop()
	switch {
	case errors.Is(err, oauth.ErrExpired):
		return tokenstore.Secret{}, &ui.Problem{Err: err, Head: "the login code expired before it was approved", Body: "Run " + ui.Code("deskhat setup") + " again for a new one."}
	case errors.Is(err, oauth.ErrDenied):
		return tokenstore.Secret{}, &ui.Problem{Err: err, Head: "the login was denied", Body: "To try again, run " + ui.Code("deskhat setup") + " again."}
	case err != nil:
		return tokenstore.Secret{}, err
	}

	sec := tokenstore.Secret{Token: tok.AccessToken, RefreshToken: tok.RefreshToken, ClientID: clientID}
	if tok.ExpiresIn > 0 {
		sec.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UTC().Truncate(time.Second)
	}
	if own { // the built-in one isn't saved, so a later deskhat can change it
		if err := gitconfig.Global().Set(clientIDKey(base), clientID); err != nil {
			out.Warn("could not remember the client ID for "+base.Host, err.Error())
		}
	}
	return sec, nil
}

// clientIDKey is the global git config key that remembers the client ID of
// the user's OAuth app on a host.
func clientIDKey(base account.Base) string {
	return "deskhat." + base.URL() + ".clientId"
}

// chooseClientID is the --client-id value, else the one remembered for the
// host, else the built-in one of the service's default host, else "". own is
// true for the user's own app.
func chooseClientID(flag string, adapter service.Adapter, base account.Base) (id string, own bool, err error) {
	if flag != "" {
		return flag, true, nil
	}
	id, _, err = gitconfig.Global().Get(clientIDKey(base))
	if err != nil {
		return "", false, fmt.Errorf("reading the client ID for %s from the global git config: %w", base.Host, err)
	}
	if id = strings.TrimSpace(id); id != "" {
		return id, true, nil
	}
	return adapter.BuiltinClientID(base), false, nil
}

// needsClientID explains how to register an OAuth app on a host deskhat has
// no built-in client ID for.
func needsClientID(adapter service.Adapter, base account.Base) error {
	flow := adapter.DeviceFlow(base)
	host := base.Host
	if base.Scheme != "https" {
		host = base.URL()
	}
	setup := fmt.Sprintf("deskhat setup --%s -H %s ", adapter.Name(), host)
	steps := append(append([]string(nil), flow.RegisterApp...),
		"Run setup with its "+flow.ClientIDName+":\n"+ui.Code(setup+"--client-id <id>"))

	var b strings.Builder
	b.WriteString("Browser login on this host needs your own OAuth app.\n\n")
	for i, s := range steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, strings.ReplaceAll(s, "\n", "\n   "))
	}
	b.WriteString("\nOr log in with a personal access token:\n   " + ui.Code(setup+"--token-stdin < token.txt"))
	return &ui.Problem{Head: "no OAuth app is set for " + base.Host, Body: b.String()}
}

// openBrowser opens url when a browser can be seen: never over SSH, and on
// Linux only with a display. Otherwise the printed URL is the way in.
func openBrowser(url, browser string, stderr io.Writer) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return
	}
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name = "open"
		if browser != "" {
			args = append(args, "-a", browser)
		}
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return
		}
		name = "xdg-open"
		if browser != "" {
			ui.New(stderr).Warn("-b works only on macOS", "Opening the default browser.")
		}
	default:
		return
	}
	if err := runHelper(name, append(args, url), ""); err != nil {
		ui.New(stderr).Warn("could not open a browser", "Open the URL above yourself. The error was: "+err.Error())
	}
}

// runHelper runs a small desktop helper (a browser opener, the clipboard)
// with a time limit.
func runHelper(name string, args []string, stdin string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

func minutes(d time.Duration) string {
	if m := int(d.Round(time.Minute).Minutes()); m > 1 {
		return fmt.Sprintf("%d minutes", m)
	}
	return "a minute"
}
