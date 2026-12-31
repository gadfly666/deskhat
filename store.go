package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/tokenstore"
	"github.com/gadfly666/deskhat/internal/ui"
	ws "github.com/gadfly666/deskhat/internal/workspace"
)

// storeTimeout is deskhat.storeTimeout from the global git config: a Go
// duration such as 60s, or a number of seconds. Default 60 s.
func storeTimeout(stderr io.Writer) time.Duration {
	v, ok, err := gitconfig.Global().Get("deskhat.storeTimeout")
	if err != nil || !ok {
		return tokenstore.DefaultTimeout
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	ui.New(stderr).Warn(fmt.Sprintf("deskhat ignores deskhat.storeTimeout %q", v),
		"Set it to a duration such as 60s:\n"+ui.Code("git config --global deskhat.storeTimeout 60s"))
	return tokenstore.DefaultTimeout
}

// previousAccount is the account the workspace's config already names for
// this service, when it is on the same host.
func previousAccount(workspace, svcName string, base account.Base) (account.Name, bool) {
	cfg := gitconfig.File(filepath.Join(workspace, ws.ConfigName))
	url, ok, err := cfg.Get("deskhat." + svcName + ".url")
	if err != nil || !ok || url != base.URL() {
		return account.Name{}, false
	}
	user, ok, err := cfg.Get("deskhat." + svcName + ".account")
	if err != nil || !ok || user == "" {
		return account.Name{}, false
	}
	return account.Name{Service: svcName, Host: base.Host, Username: user}, true
}

// storeToken writes the account's secret where it belongs and removes it
// from the other place, so it lives in exactly one. want is the --store
// value: "file", "os", or "" to keep the current place (the OS store for a
// new account). It returns where the token went, for the user.
func storeToken(stores tokenstore.Stores, want, account string, secret tokenstore.Secret, stderr io.Writer) (string, error) {
	auto := false
	if want == "" {
		want, auto = "os", true
		if stores.InFile(account) {
			want = "file"
		}
	}

	if want == "os" {
		err := stores.NoOS
		if err == nil {
			err = stores.OS.Check()
		}
		switch {
		case err == nil:
			if err := stores.OS.Set(account, secret); err != nil {
				return "", fmt.Errorf("storing the token: %w", err)
			}
			if err := stores.File.Delete(account); err != nil {
				return "", fmt.Errorf("removing the old token file: %w", err)
			}
			return tokenstore.Describe(stores.OS.Kind()), nil
		case auto && runtime.GOOS == "linux" && errors.Is(err, tokenstore.ErrUnavailable):
			head, _ := ui.Explain(err)
			ui.New(stderr).Warn(head, "The token goes in a file instead, readable only by you:\n"+ui.Path(stores.File.Path(account))+
				"\nTo move it once the Secret Service works, add "+ui.Code("--store os")+" to this setup command.")
		default:
			// A locked store never falls back to the file.
			return "", fmt.Errorf("storing the token: %w", err)
		}
	}

	if err := stores.File.Set(account, secret); err != nil {
		return "", fmt.Errorf("storing the token: %w", err)
	}
	if stores.OS != nil && stores.OS.Check() == nil {
		if err := stores.OS.Delete(account); err != nil {
			ui.New(stderr).Warn("could not remove the old token from "+tokenstore.Describe(stores.OS.Kind()), err.Error())
		}
	}
	return "the file " + ui.Path(stores.File.Path(account)), nil
}
