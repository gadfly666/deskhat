package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/oauth"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
	"github.com/gadfly666/deskhat/internal/ui"
)

const (
	// renewBefore: a token with less time left than this is renewed first.
	renewBefore = 10 * time.Minute
	// lockWait bounds how long one renewal waits for another.
	lockWait = 60 * time.Second
)

func needsRenewal(s tokenstore.Secret) bool {
	return s.RefreshToken != "" && !s.ExpiresAt.IsZero() && time.Until(s.ExpiresAt) < renewBefore
}

// freshSecret reads the account's secret, renewing it first when it is close
// to expiry. Refresh tokens are single use, so renewal happens under an
// exclusive lock per account, and re-reads the store once it holds it:
// another process may have renewed already.
func freshSecret(stores tokenstore.Stores, adapter service.Adapter, base account.Base, acct string, stderr io.Writer) (tokenstore.Secret, error) {
	sec, _, err := stores.Get(acct)
	if err != nil || !needsRenewal(sec) {
		return sec, err
	}

	unlock, err := lockAccount(acct)
	if err != nil {
		return useOrFail(sec, fmt.Errorf("could not renew the token of %s: %w", acct, err), stderr)
	}
	defer unlock()

	sec, where, err := stores.Get(acct)
	if err != nil || !needsRenewal(sec) {
		return sec, err
	}
	if err := stores.Writable(where); err != nil {
		return useOrFail(sec, fmt.Errorf("could not renew the token of %s: %w", acct, err), stderr)
	}
	if sec.ClientID == "" {
		return useOrFail(sec, fmt.Errorf("could not renew the token of %s: no OAuth client is recorded for it", acct), stderr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tok, err := oauth.Refresh(ctx, adapter.DeviceFlow(base).TokenURL, sec.ClientID, sec.RefreshToken)
	if errors.Is(err, oauth.ErrInvalidGrant) {
		// Re-read once: a renewal outside the lock (such as a setup) may
		// have replaced the refresh token.
		if again, _, err := stores.Get(acct); err == nil && again.RefreshToken != sec.RefreshToken && !needsRenewal(again) {
			return again, nil
		}
		return tokenstore.Secret{}, &ui.Problem{
			Head: "the login of " + acct + " expired or was revoked",
			Body: "To log in again, run " + ui.Code("deskhat setup") + " in the workspace.",
			Text: "the login of " + acct + " expired or was revoked; run deskhat setup in the workspace to log in again",
		}
	}
	if err != nil {
		return useOrFail(sec, fmt.Errorf("could not renew the token of %s: %w", acct, err), stderr)
	}

	renewed := tokenstore.Secret{Token: tok.AccessToken, RefreshToken: tok.RefreshToken, ClientID: sec.ClientID}
	if renewed.RefreshToken == "" {
		renewed.RefreshToken = sec.RefreshToken
	}
	if tok.ExpiresIn > 0 {
		renewed.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UTC().Truncate(time.Second)
	}
	if err := stores.Put(where, acct, renewed); err != nil {
		// The old refresh token is spent; the new token still works now.
		head, body := ui.Explain(err)
		ui.New(stderr).Warn("deskhat could not save the renewed token of "+acct,
			ui.Lines(head, body, "It works for now. When it expires, run "+ui.Code("deskhat setup")+" in the workspace."))
	}
	return renewed, nil
}

// useOrFail falls back to the current token while it is still valid.
func useOrFail(sec tokenstore.Secret, err error, stderr io.Writer) (tokenstore.Secret, error) {
	if left := time.Until(sec.ExpiresAt); left > 0 {
		head, body := ui.Explain(err)
		ui.New(stderr).Warn("deskhat "+head, ui.Lines(body, "Using the current token, which expires in "+left.Round(time.Second).String()+"."))
		return sec, nil
	}
	return tokenstore.Secret{}, err
}

// lockAccount takes the account's renewal lock, waiting at most lockWait.
func lockAccount(acct string) (func(), error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "deskhat", "locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, acct+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("locking %s: %w", f.Name(), err)
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("another deskhat has been renewing it for over %s", lockWait)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// stateDir is $XDG_STATE_HOME, default ~/.local/state, on every OS.
func stateDir() (string, error) {
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state"), nil
}
