package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	expiringToken   = "gloas-expiring-token"
	expiringRefresh = "glrt-first-refresh"
)

// renewalWorkspace is a GitLab workspace whose file-stored token (from a
// device-flow login) expires at the given time, with a refresh token the
// fake accepts once.
func renewalWorkspace(t *testing.T, e *testEnv, expiresAt time.Time) gitlabWorkspace {
	t.Helper()
	svc := newFakeService(t)
	svc.addToken(expiringToken, alice)
	svc.setDevice(&fakeDevice{ClientID: clientID, UserCode: "RNEW-0001", Steps: []string{"ok"},
		Token: expiringToken, RefreshToken: expiringRefresh, ExpiresIn: 7200})
	dir, r := deviceSetup(e, svc, "gitlab", noBrowser)
	if r.Code != 0 {
		t.Fatalf("setup:\n%s", r)
	}
	svc.allowRefresh(clientID, expiringRefresh, alice)
	w := gitlabWorkspace{e: e, svc: svc, Dir: dir, Account: "gitlab:" + svc.hostPort() + ":alice"}
	setExpiry(t, w.tokenFile(), expiresAt)
	return w
}

// setExpiry rewrites the stored expiry: expiry is driven by the store, so no
// clock override is needed.
func setExpiry(t *testing.T, path string, at time.Time) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	m["expires_at"] = at.UTC().Format(time.RFC3339)
	b, _ := json.Marshal(m)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (w gitlabWorkspace) repo() string {
	w.e.t.Helper()
	repo := filepath.Join(w.Dir, "repo")
	if _, err := os.Stat(repo); err != nil {
		w.e.git(w.Dir, "init", "-q", repo)
	}
	return repo
}

func password(stdout string) string {
	for _, line := range strings.Split(stdout, "\n") {
		if p, ok := strings.CutPrefix(line, "password="); ok {
			return p
		}
	}
	return ""
}

func TestRenewsNearExpiry(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(5*time.Minute))
	repo := w.repo()

	r := w.credentialFill(repo)
	if r.Code != 0 || password(r.Stdout) != "renewed-token-1" {
		t.Fatalf("a token with 5 minutes left should be renewed:\n%s", r)
	}
	sec := readSecretFile(t, w.tokenFile())
	if sec.Token != "renewed-token-1" || sec.RefreshToken != "renewed-refresh-1" || sec.ClientID != clientID {
		t.Errorf("stored after renewal: %+v", sec)
	}
	if left := time.Until(sec.ExpiresAt); left < 115*time.Minute || left > 121*time.Minute {
		t.Errorf("new expiry is %s away, want about two hours", left)
	}

	r = w.credentialFill(repo)
	if password(r.Stdout) != "renewed-token-1" {
		t.Fatalf("the next request should use the renewed token:\n%s", r)
	}
	if attempts, _ := w.svc.refreshCounts(); attempts != 1 {
		t.Errorf("refreshed %d times, want 1", attempts)
	}
	assertTokenNeverOnArgv(e, "renewed-token-1")
	assertTokenNeverOnArgv(e, expiringRefresh)
}

func TestNoRenewalWithTimeLeft(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(30*time.Minute))
	if r := w.credentialFill(w.repo()); password(r.Stdout) != expiringToken {
		t.Fatalf("a token with 30 minutes left should be used as is:\n%s", r)
	}
	if attempts, _ := w.svc.refreshCounts(); attempts != 0 {
		t.Errorf("refreshed %d times, want 0", attempts)
	}
}

func TestParallelRequestsRenewOnce(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(2*time.Minute))
	repo := w.repo()

	const n = 10
	results := make([]result, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = w.credentialFill(repo)
		}()
	}
	wg.Wait()

	for i, r := range results {
		if r.Code != 0 || password(r.Stdout) != "renewed-token-1" {
			t.Errorf("request %d did not get the renewed token:\n%s", i, r)
		}
	}
	if attempts, issued := w.svc.refreshCounts(); attempts != 1 || issued != 1 {
		t.Errorf("%d refresh requests, %d tokens issued; want exactly one renewal", attempts, issued)
	}
}

func TestRevokedGrant(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(5*time.Minute))
	w.svc.revokeRefresh()

	r := e.deskhatWith(runOpts{Stdin: "protocol=http\nhost=" + w.svc.hostPort() + "\n\n"}, "credential", w.Account, "get")
	if !strings.Contains(r.Stdout, "quit=1") || strings.Contains(r.Stdout, "password=") {
		t.Fatalf("a revoked grant should answer quit=1:\n%s", r)
	}
	if !strings.Contains(r.Stderr, "expired or was revoked") || !strings.Contains(r.Stderr, "deskhat setup") {
		t.Errorf("stderr should say the login expired or was revoked and to run deskhat setup:\n%s", r.Stderr)
	}
}

func TestServerErrorDuringRenewal(t *testing.T) {
	t.Run("unexpired token is used with a warning", func(t *testing.T) {
		e := newEnv(t)
		w := renewalWorkspace(t, e, time.Now().Add(5*time.Minute))
		w.svc.setRefreshMode("500")
		r := e.deskhatWith(runOpts{Stdin: "protocol=http\nhost=" + w.svc.hostPort() + "\n\n"}, "credential", w.Account, "get")
		if password(r.Stdout) != expiringToken {
			t.Fatalf("with 5 minutes left, a failed renewal should still give the current token:\n%s", r)
		}
		if !strings.Contains(r.Stderr, "could not renew") {
			t.Errorf("stderr should warn that renewal failed:\n%s", r.Stderr)
		}
	})
	t.Run("expired token fails", func(t *testing.T) {
		e := newEnv(t)
		w := renewalWorkspace(t, e, time.Now().Add(-time.Minute))
		w.svc.setRefreshMode("500")
		r := e.deskhatWith(runOpts{Stdin: "protocol=http\nhost=" + w.svc.hostPort() + "\n\n"}, "credential", w.Account, "get")
		if !strings.Contains(r.Stdout, "quit=1") || strings.Contains(r.Stdout, "password=") {
			t.Fatalf("an expired token whose renewal fails should answer quit=1:\n%s", r)
		}
		if !strings.Contains(r.Stderr, "500") {
			t.Errorf("stderr should give the reason:\n%s", r.Stderr)
		}
	})
}
