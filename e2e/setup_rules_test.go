package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const aliceToken2 = "glpat-alice-fresh-9876543210"

// setupIn runs a token-on-stdin, file-store GitLab setup in dir against svc.
func (e *testEnv) setupIn(dir string, svc *fakeService, token string, extra ...string) result {
	e.t.Helper()
	args := append([]string{"setup", "--gitlab", "-H", svc.URL, "--token-stdin", "--store", "file"}, extra...)
	return e.deskhatWith(runOpts{Dir: dir, Stdin: token}, args...)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSetupTwiceGivesTheSameConfig(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	w.svc.addToken(aliceToken2, alice)
	cfg := filepath.Join(w.Dir, ".gitconfig")
	global := filepath.Join(e.Home, ".gitconfig")
	wantCfg, wantGlobal := readFile(t, cfg), readFile(t, global)

	for _, token := range []string{aliceToken, aliceToken2} {
		if r := e.setupIn(w.Dir, w.svc, token); r.Code != 0 {
			t.Fatalf("re-running setup:\n%s", r)
		}
		if got := readFile(t, cfg); got != wantCfg {
			t.Errorf("workspace config changed on re-run:\nbefore:\n%s\nafter:\n%s", wantCfg, got)
		}
		if got := readFile(t, global); got != wantGlobal {
			t.Errorf("global config changed on re-run:\nbefore:\n%s\nafter:\n%s", wantGlobal, got)
		}
	}
	if got := readFile(t, w.tokenFile()); !strings.Contains(got, aliceToken2) || strings.Contains(got, aliceToken) {
		t.Errorf("a fresh token should replace the stored one")
	}
}

func TestTwoWorkspacesShareOneAccount(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	w.svc.addToken(aliceToken2, alice)
	second := e.newWorkspaceDir("other-client")
	if r := e.setupIn(second, w.svc, aliceToken2); r.Code != 0 {
		t.Fatalf("setup of a second workspace for the same account:\n%s", r)
	}

	entries, err := os.ReadDir(filepath.Dir(w.tokenFile()))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(w.tokenFile()) {
		t.Fatalf("want one token store entry %s, got %v", filepath.Base(w.tokenFile()), entries)
	}

	for _, ws := range []string{w.Dir, second} {
		repo := filepath.Join(ws, "repo")
		e.git(ws, "init", "-q", repo)
		r := w.credentialFill(repo)
		if r.Code != 0 || !strings.Contains(r.Stdout, "password="+aliceToken2+"\n") {
			t.Errorf("workspace %s should answer with the account's current token:\n%s", ws, r)
		}
	}
}

func TestNestedWorkspacesAreRefused(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)

	inside := filepath.Join(w.Dir, "team")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	r := e.setupIn(inside, w.svc, aliceToken)
	if r.Code == 0 || !strings.Contains(r.Stderr, "inside the workspace "+w.Dir) {
		t.Errorf("setup inside a workspace should be refused, naming it:\n%s", r)
	}

	around := filepath.Dir(w.Dir)
	r = e.setupIn(around, w.svc, aliceToken)
	if r.Code == 0 || !strings.Contains(r.Stderr, "contains the workspace "+w.Dir) {
		t.Errorf("setup around a workspace should be refused, naming it:\n%s", r)
	}

	for _, dir := range []string{inside, around} {
		if _, err := os.Stat(filepath.Join(dir, ".gitconfig")); err == nil {
			t.Errorf("a refused setup wrote %s/.gitconfig", dir)
		}
	}
	if strings.Count(readFile(t, filepath.Join(e.Home, ".gitconfig")), "includeIf") != 1 {
		t.Errorf("a refused setup added an includeIf entry")
	}
}

func TestUsersOwnIncludesAreNotWorkspaces(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	parent := e.newWorkspaceDir("clients")
	// The user's own conditional include, not made by deskhat.
	own := filepath.Join(e.Home, "own.gitconfig")
	e.git(e.Home, "config", "--file", own, "user.email", "me@example.com")
	e.git(e.Home, "config", "--global", "includeIf.gitdir:"+parent+"/.path", own)

	inside := filepath.Join(parent, "acme")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if r := e.setupIn(inside, svc, aliceToken); r.Code != 0 {
		t.Fatalf("a user's own includeIf is not a workspace and should not block setup:\n%s", r)
	}
}

func TestHTTPAcceptedOnlyForLoopback(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	port := svc.URL[strings.LastIndex(svc.URL, ":")+1:]

	for _, host := range []string{"http://example.com", "http://10.0.0.1:" + port, "http://127.0.0.2:" + port, "ftp://127.0.0.1:" + port} {
		dir := e.newWorkspaceDir("refused")
		r := e.deskhatWith(runOpts{Dir: dir, Stdin: aliceToken}, "setup", "--gitlab", "-H", host, "--token-stdin", "--store", "file")
		if r.Code == 0 || !strings.Contains(r.Stderr, "https://") {
			t.Errorf("-H %s should be refused:\n%s", host, r)
		}
	}
	for i, host := range []string{"http://127.0.0.1:" + port, "http://localhost:" + port} {
		dir := e.newWorkspaceDir("accepted" + string(rune('a'+i)))
		r := e.deskhatWith(runOpts{Dir: dir, Stdin: aliceToken}, "setup", "--gitlab", "-H", host, "--token-stdin", "--store", "file")
		if r.Code != 0 {
			t.Errorf("-H %s should be accepted:\n%s", host, r)
		}
	}
}
