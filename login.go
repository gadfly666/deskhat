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
)

// login gets the account's secret and who it belongs to: from stdin with
// --token-stdin; else the stored token of the account the workspace already
// uses, when it still works; else a device-flow login.
func login(o setupOptions, adapter service.Adapter, base account.Base, workspace string, stores tokenstore.Stores, stdin io.Reader, stderr io.Writer) (tokenstore.Secret, service.User, error) {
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
				fmt.Fprintf(stderr, "%s already has a working token; no login needed.\n", prev)
				return sec, user, nil
			}
			if err != nil && !errors.Is(err, service.ErrTokenRejected) {
				return tokenstore.Secret{}, service.User{}, err
			}
			fmt.Fprintf(stderr, "The stored token of %s no longer works; logging in again.\n", prev)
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
		return user, fmt.Errorf("%s rejected the token; check that it is valid, not expired, and has the scopes deskhat needs: %w", base.Host, err)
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
	clientID, err := chooseClientID(o.clientID, base)
	if err != nil {
		return tokenstore.Secret{}, err
	}
	if clientID == "" {
		return tokenstore.Secret{}, fmt.Errorf("browser login on %s uses your own OAuth app: %s. "+
			"Then run deskhat setup again with --client-id <its client ID>, or log in with a token using --token-stdin", base.Host, flow.RegisterApp)
	}

	ctx := context.Background()
	dc, err := oauth.RequestCode(ctx, flow.CodeURL, clientID, flow.Scope)
	if err != nil {
		return tokenstore.Secret{}, err
	}

	fmt.Fprintf(stderr, "To log in to %s, open %s and enter the code: %s\n", base.Host, dc.VerificationURI, dc.UserCode)
	open := dc.VerificationURI
	if flow.OpenCompleteURI && dc.VerificationURIComplete != "" {
		open = dc.VerificationURIComplete
	}
	openBrowser(open, o.browser, stderr)
	if flow.CopyCode && runtime.GOOS == "darwin" {
		if err := runHelper("pbcopy", nil, dc.UserCode); err == nil {
			fmt.Fprintln(stderr, "The code is on the clipboard.")
		}
	}

	expiresIn := time.Duration(dc.ExpiresIn) * time.Second
	fmt.Fprintf(stderr, "Waiting for the login to be approved (the code expires in %s)...\n", minutes(expiresIn))
	tty := isTerminal(stderr)
	tick := func(left time.Duration) {
		if tty {
			fmt.Fprintf(stderr, "\r%s left ", clock(left))
		}
	}
	tok, err := oauth.Poll(ctx, flow.TokenURL, clientID, dc, tick)
	if tty {
		fmt.Fprint(stderr, "\r            \r")
	}
	switch {
	case errors.Is(err, oauth.ErrExpired):
		return tokenstore.Secret{}, errors.New("the login code expired before the login was approved; run deskhat setup again")
	case errors.Is(err, oauth.ErrDenied):
		return tokenstore.Secret{}, errors.New("the login was denied; run deskhat setup again to retry")
	case err != nil:
		return tokenstore.Secret{}, err
	}

	sec := tokenstore.Secret{Token: tok.AccessToken, RefreshToken: tok.RefreshToken, ClientID: clientID}
	if tok.ExpiresIn > 0 {
		sec.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UTC().Truncate(time.Second)
	}
	if err := gitconfig.Global().Set(clientIDKey(base), clientID); err != nil {
		fmt.Fprintf(stderr, "warning: could not remember the client ID for %s: %v\n", base.Host, err)
	}
	return sec, nil
}

// clientIDKey is the global git config key that remembers the client ID of
// the user's OAuth app on a host.
func clientIDKey(base account.Base) string {
	return "deskhat." + base.URL() + ".clientId"
}

// chooseClientID is the --client-id value, else the one remembered for the
// host, else "".
func chooseClientID(flag string, base account.Base) (string, error) {
	if flag != "" {
		return flag, nil
	}
	id, _, err := gitconfig.Global().Get(clientIDKey(base))
	if err != nil {
		return "", fmt.Errorf("reading the client ID for %s from the global git config: %w", base.Host, err)
	}
	return strings.TrimSpace(id), nil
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
			fmt.Fprintln(stderr, "-b works only on macOS; opening the default browser.")
		}
	default:
		return
	}
	if err := runHelper(name, append(args, url), ""); err != nil {
		fmt.Fprintf(stderr, "Could not open a browser (%v); open the URL above yourself.\n", err)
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

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func minutes(d time.Duration) string {
	if m := int(d.Round(time.Minute).Minutes()); m > 1 {
		return fmt.Sprintf("%d minutes", m)
	}
	return "a minute"
}

func clock(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
