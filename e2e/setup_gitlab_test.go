package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const aliceToken = "glpat-alice-0123456789"

var alice = fakeUser{Username: "alice", Name: "Alice Liddell", Email: "alice@example.com", CommitEmail: "alice@commits.example.com"}

// gitlabWorkspace is a workspace folder set up for alice on a fake GitLab.
type gitlabWorkspace struct {
	e       *testEnv
	svc     *fakeService
	Dir     string // the workspace folder, symlinks resolved
	Account string // gitlab:127.0.0.1:<port>:alice
}

// newWorkspaceDir makes an empty folder under HOME, with symlinks resolved
// (macOS temp folders live under a symlink).
func (e *testEnv) newWorkspaceDir(name string) string {
	e.t.Helper()
	d := filepath.Join(e.Home, "work", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		e.t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(d)
	if err != nil {
		e.t.Fatal(err)
	}
	return real
}

// setupGitlab runs a token-on-stdin, file-store setup for alice and fails
// the test if it doesn't succeed.
func setupGitlab(t *testing.T, e *testEnv) gitlabWorkspace {
	t.Helper()
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	w := gitlabWorkspace{e: e, svc: svc, Dir: e.newWorkspaceDir("client"), Account: "gitlab:" + svc.hostPort() + ":alice"}
	r := e.deskhatWith(runOpts{Dir: w.Dir, Stdin: aliceToken + "\n"}, "setup", "--gitlab", "-H", svc.URL, "--token-stdin", "--store", "file")
	if r.Code != 0 {
		t.Fatalf("setup failed:\n%s", r)
	}
	if strings.Contains(r.Stdout+r.Stderr, aliceToken) {
		t.Fatalf("setup printed the token:\n%s", r)
	}
	return w
}

func (w gitlabWorkspace) tokenFile() string {
	return filepath.Join(w.e.Home, ".local", "share", "deskhat", "tokens", w.Account+".json")
}

// git runs real git with the test environment and fails the test on error.
func (e *testEnv) git(dir string, args ...string) string {
	e.t.Helper()
	r := e.run(runOpts{Dir: dir}, "git", args...)
	if r.Code != 0 {
		e.t.Fatalf("git %s:\n%s", strings.Join(args, " "), r)
	}
	return r.Stdout
}

// credentialFill asks git for a credential for the fake host from dir.
func (w gitlabWorkspace) credentialFill(dir string) result {
	w.e.t.Helper()
	req := "protocol=http\nhost=" + w.svc.hostPort() + "\n\n"
	return w.e.run(runOpts{Dir: dir, Stdin: req, Env: []string{"GIT_TERMINAL_PROMPT=0"}}, "git", "credential", "fill")
}

func TestSetupWritesWorkspaceConfigAndInclude(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	dir := e.newWorkspaceDir("client")
	cfg := filepath.Join(dir, ".gitconfig")
	e.git(dir, "config", "--file", cfg, "core.hooksPath", "/shared/hooks")

	r := e.deskhatWith(runOpts{Dir: dir, Stdin: aliceToken}, "setup", "--gitlab", "-H", svc.URL, "--token-stdin", "--store", "file")
	if r.Code != 0 {
		t.Fatalf("setup:\n%s", r)
	}

	get := func(key string) string {
		return strings.TrimSpace(e.git(dir, "config", "--file", cfg, "--get-all", key))
	}
	account := "gitlab:" + svc.hostPort() + ":alice"
	checks := map[string]string{
		"core.hooksPath":         "/shared/hooks",
		"user.name":              "Alice Liddell",
		"user.email":             "alice@commits.example.com",
		"deskhat.gitlab.url":     svc.URL,
		"deskhat.gitlab.account": "alice",
	}
	for key, want := range checks {
		if got := get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	helpers := e.git(dir, "config", "--file", cfg, "--get-all", "credential."+svc.URL+".helper")
	if helpers != "\n!'"+deskhatBin+"' credential "+account+"\n" {
		t.Errorf("credential helpers should be an empty entry then deskhat's, got %q", helpers)
	}

	include := strings.TrimSpace(e.git(e.Home, "config", "--global", "--get", "includeIf.gitdir:"+dir+"/.path"))
	if include != cfg {
		t.Errorf("global includeIf for %s = %q, want %q", dir, include, cfg)
	}
}

func TestCredentialInsideWorkspaceOnly(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	repo := filepath.Join(w.Dir, "repo")
	e.git(w.Dir, "init", "-q", repo)

	r := w.credentialFill(repo)
	if r.Code != 0 || !strings.Contains(r.Stdout, "username=oauth2\n") || !strings.Contains(r.Stdout, "password="+aliceToken+"\n") {
		t.Fatalf("credential fill inside the workspace:\n%s", r)
	}

	outside := filepath.Join(e.Home, "elsewhere")
	e.git(e.Home, "init", "-q", outside)
	r = w.credentialFill(outside)
	if r.Code == 0 || strings.Contains(r.Stdout, aliceToken) {
		t.Fatalf("credential fill outside any workspace should get nothing:\n%s", r)
	}
}

func TestWorkspaceHelperOverridesGlobalHelper(t *testing.T) {
	e := newEnv(t)
	// The user's own helper is already in the global config, before the
	// include setup adds, so git asks it first unless the workspace clears it.
	e.git(e.Home, "config", "--global", "credential.helper", "!f() { echo username=wrong; echo password=wrong-token; }; f")
	w := setupGitlab(t, e)
	repo := filepath.Join(w.Dir, "repo")
	e.git(w.Dir, "init", "-q", repo)

	r := w.credentialFill(repo)
	if r.Code != 0 || !strings.Contains(r.Stdout, "password="+aliceToken+"\n") || strings.Contains(r.Stdout, "wrong") {
		t.Fatalf("the global helper answered inside the workspace:\n%s", r)
	}
}

func TestCredentialHelperQuitsWhenTokenMissing(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	if err := os.Remove(w.tokenFile()); err != nil {
		t.Fatal(err)
	}

	r := e.deskhatWith(runOpts{Stdin: "protocol=http\nhost=" + w.svc.hostPort() + "\n\n"}, "credential", w.Account, "get")
	if !strings.Contains(r.Stdout, "quit=1") || strings.Contains(r.Stdout, "password=") || r.Stderr == "" {
		t.Fatalf("helper with no token should answer quit=1 and explain:\n%s", r)
	}
	if !strings.Contains(r.Stderr, "deskhat setup") {
		t.Errorf("the explanation should say to run deskhat setup:\n%s", r.Stderr)
	}

	repo := filepath.Join(w.Dir, "repo")
	e.git(w.Dir, "init", "-q", repo)
	if r := w.credentialFill(repo); r.Code == 0 {
		t.Fatalf("git should stop when the helper quits:\n%s", r)
	}
}

func TestTokenNeverOnArgvOrInOutput(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	repo := filepath.Join(w.Dir, "repo")
	e.git(w.Dir, "init", "-q", repo)
	w.credentialFill(repo)

	e.assertNoSecretInArgv(aliceToken)
	b, err := os.ReadFile(filepath.Join(w.Dir, ".gitconfig"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), aliceToken) {
		t.Errorf("the workspace config holds the token")
	}
}

func TestTokenFileModes(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	assertMode(t, w.tokenFile(), 0o600)
	assertMode(t, filepath.Dir(w.tokenFile()), 0o700)
	b, err := os.ReadFile(w.tokenFile())
	if err != nil || !strings.Contains(string(b), aliceToken) {
		t.Fatalf("token file should hold the token: %v", err)
	}
}

func TestLooseTokenFileIsRefused(t *testing.T) {
	cases := []struct {
		name, fix string
		loosen    func(w gitlabWorkspace) string // returns the path it loosened
	}{
		{"file 644", "chmod 600", func(w gitlabWorkspace) string { return chmod(t, w.tokenFile(), 0o644) }},
		{"folder 755", "chmod 700", func(w gitlabWorkspace) string { return chmod(t, filepath.Dir(w.tokenFile()), 0o755) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			w := setupGitlab(t, e)
			path := c.loosen(w)
			r := e.deskhatWith(runOpts{Stdin: "protocol=http\nhost=" + w.svc.hostPort() + "\n\n"}, "credential", w.Account, "get")
			if !strings.Contains(r.Stdout, "quit=1") || strings.Contains(r.Stdout, aliceToken) {
				t.Fatalf("a loose token store should be refused:\n%s", r)
			}
			if !strings.Contains(r.Stderr, c.fix+" '"+path+"'") {
				t.Errorf("stderr should give the fix %q for %s:\n%s", c.fix, path, r.Stderr)
			}
		})
	}
}

func TestSetupInsideRepoIsRefused(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	dir := e.newWorkspaceDir("client")
	repo := filepath.Join(dir, "repo")
	e.git(dir, "init", "-q", repo)

	r := e.deskhatWith(runOpts{Dir: repo, Stdin: aliceToken}, "setup", "--gitlab", "-H", svc.URL, "--token-stdin", "--store", "file")
	if r.Code == 0 || !strings.Contains(r.Stderr, "inside the git repo") {
		t.Fatalf("setup inside a repo should be refused:\n%s", r)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitconfig")); err == nil {
		t.Errorf("a refused setup wrote a workspace config")
	}
}

func TestSetupRejectsBadToken(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	dir := e.newWorkspaceDir("client")
	r := e.deskhatWith(runOpts{Dir: dir, Stdin: "not-a-token"}, "setup", "--gitlab", "-H", svc.URL, "--token-stdin", "--store", "file")
	if r.Code == 0 || !strings.Contains(r.Stderr, "rejected") {
		t.Fatalf("setup with an unknown token should fail:\n%s", r)
	}
	if strings.Contains(r.Stderr, "not-a-token") {
		t.Errorf("the error printed the token:\n%s", r.Stderr)
	}
}

func TestHTTPOnlyForLoopback(t *testing.T) {
	e := newEnv(t)
	dir := e.newWorkspaceDir("client")
	r := e.deskhatWith(runOpts{Dir: dir, Stdin: aliceToken}, "setup", "--gitlab", "-H", "http://example.com", "--token-stdin", "--store", "file")
	if r.Code == 0 || !strings.Contains(r.Stderr, "https://") {
		t.Fatalf("http:// to a non-loopback host should be refused:\n%s", r)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s has mode %o, want %o", path, got, want)
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) string {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}
