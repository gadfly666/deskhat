package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// clone runs git clone from dir with no help from the environment: no
// terminal (the harness detaches it) and no GIT_TERMINAL_PROMPT override,
// so a credential prompt would fail the clone rather than hang.
func (e *testEnv) clone(dir, url, target string) result {
	e.t.Helper()
	return e.run(runOpts{Dir: dir}, "git", "clone", "-q", url, target)
}

func assertCloned(t *testing.T, e *testEnv, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf("no repo at %s: %v", dir, err)
	}
	if got := strings.TrimSpace(e.git(dir, "rev-parse", "--abbrev-ref", "HEAD")); got != "main" {
		t.Errorf("cloned HEAD is %q, want main", got)
	}
}

func TestCloneHTTPSURLIntoWorkspace(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	w.svc.setGitToken(aliceToken)
	url := w.svc.addRepo("group/repo")

	r := e.clone(w.Dir, url, "repo")
	if r.Code != 0 {
		t.Fatalf("clone into the workspace:\n%s", r)
	}
	assertCloned(t, e, filepath.Join(w.Dir, "repo"))
	if strings.Contains(r.Stdout+r.Stderr, aliceToken) {
		t.Errorf("clone output shows the token:\n%s", r)
	}
	e.assertNoSecretInArgv(aliceToken)
}

func TestCloneSSHURLIntoWorkspaceGoesOverHTTP(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	w.svc.setGitToken(aliceToken)
	w.svc.addRepo("group/repo")

	for i, url := range []string{"git@127.0.0.1:group/repo.git", "ssh://git@127.0.0.1/group/repo.git"} {
		target := filepath.Join(w.Dir, "repo"+string(rune('a'+i)))
		r := e.clone(w.Dir, url, target)
		if r.Code != 0 {
			t.Fatalf("clone %s into the workspace:\n%s", url, r)
		}
		assertCloned(t, e, target)
	}
	for _, c := range e.calls() {
		if c.Name == "ssh" {
			t.Errorf("git ran ssh %q; SSH URLs should go over HTTP(S)", c.Args)
		}
	}
}

func TestCloneOutsideWorkspaceFailsWithoutPrompt(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	w.svc.setGitToken(aliceToken)
	url := w.svc.addRepo("group/repo")
	outside := filepath.Join(e.Home, "elsewhere")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	r := e.clone(outside, url, "repo")
	// Nothing answers for the host, and with no terminal git can't ask.
	if r.Code == 0 || !strings.Contains(r.Stderr, "could not read Username") {
		t.Fatalf("clone outside any workspace should fail for lack of a credential:\n%s", r)
	}
	if strings.Contains(r.Stdout+r.Stderr, aliceToken) {
		t.Errorf("output shows the token:\n%s", r)
	}
	if _, err := os.Stat(filepath.Join(outside, "repo", ".git")); err == nil {
		t.Errorf("a failed clone left a repo behind")
	}
}

func TestCloneWithWrongTokenFailsCleanly(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	w.svc.setGitToken("glpat-someone-else")
	url := w.svc.addRepo("group/repo")

	r := e.clone(w.Dir, url, "repo")
	if r.Code == 0 || !strings.Contains(r.Stderr, "Authentication failed") {
		t.Fatalf("clone with a token the server refuses should fail with an auth error:\n%s", r)
	}
	if strings.Contains(r.Stdout+r.Stderr, aliceToken) {
		t.Errorf("output shows the token:\n%s", r)
	}
	// git tells the helper to erase the refused token; the store keeps it.
	if _, err := os.Stat(w.tokenFile()); err != nil {
		t.Errorf("the stored token is gone after a refused clone: %v", err)
	}
}
