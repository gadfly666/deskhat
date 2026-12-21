package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

const bobToken = "ghp_bob0123456789abcdef"

var bob = fakeUser{ID: 4242, Username: "bob", Name: "Bob Builder", Email: "bob@example.com"}

// setupGithub runs a token-on-stdin, file-store GitHub setup for user in a
// new workspace and returns the workspace folder.
func setupGithub(t *testing.T, e *testEnv, svc *fakeService, token string, u fakeUser) (string, result) {
	t.Helper()
	svc.addToken(token, u)
	dir := e.newWorkspaceDir("personal")
	r := e.deskhatWith(runOpts{Dir: dir, Stdin: token}, "setup", "--github", "-H", svc.URL, "--token-stdin", "--store", "file")
	if r.Code != 0 {
		t.Fatalf("github setup:\n%s", r)
	}
	if strings.Contains(r.Stdout+r.Stderr, token) {
		t.Fatalf("setup printed the token:\n%s", r)
	}
	return dir, r
}

func TestGithubSetupAndCredential(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	dir, _ := setupGithub(t, e, svc, bobToken, bob)
	account := "github:" + svc.hostPort() + ":bob"
	cfg := filepath.Join(dir, ".gitconfig")

	for key, want := range map[string]string{
		"user.name":              "Bob Builder",
		"user.email":             "bob@example.com",
		"deskhat.github.url":     svc.URL,
		"deskhat.github.account": "bob",
	} {
		if got := strings.TrimSpace(e.git(dir, "config", "--file", cfg, "--get", key)); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	helpers := e.git(dir, "config", "--file", cfg, "--get-all", "credential."+svc.URL+".helper")
	if helpers != "\n!'"+deskhatBin+"' credential "+account+"\n" {
		t.Errorf("credential helpers = %q", helpers)
	}

	repo := filepath.Join(dir, "repo")
	e.git(dir, "init", "-q", repo)
	r := e.run(runOpts{Dir: repo, Stdin: "protocol=http\nhost=" + svc.hostPort() + "\n\n", Env: []string{"GIT_TERMINAL_PROMPT=0"}}, "git", "credential", "fill")
	if r.Code != 0 || !strings.Contains(r.Stdout, "username=x-access-token\n") || !strings.Contains(r.Stdout, "password="+bobToken+"\n") {
		t.Fatalf("credential fill in the GitHub workspace:\n%s", r)
	}

	svc.setGitToken(bobToken)
	url := svc.addRepo("bob/project")
	if r := e.clone(dir, url, "project"); r.Code != 0 {
		t.Fatalf("clone into the GitHub workspace:\n%s", r)
	}
	e.assertNoSecretInArgv(bobToken)
}

func TestGithubMissingEmailUsesNoreply(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	private := bob
	private.Email = ""
	dir, r := setupGithub(t, e, svc, bobToken, private)

	want := "4242+bob@users.noreply.127.0.0.1"
	got := strings.TrimSpace(e.git(dir, "config", "--file", filepath.Join(dir, ".gitconfig"), "--get", "user.email"))
	if got != want {
		t.Errorf("user.email = %q, want the noreply address %q", got, want)
	}
	if !strings.Contains(r.Stdout+r.Stderr, want) || !strings.Contains(r.Stdout+r.Stderr, "noreply") {
		t.Errorf("setup should say it used the noreply address:\n%s", r)
	}
}

func TestGithubPathUsesOnlyGithubAdapter(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	dir, r := setupGithub(t, e, svc, bobToken, bob)

	if strings.Contains(strings.ToLower(r.Stdout+r.Stderr), "gitlab") {
		t.Errorf("GitHub setup output mentions GitLab:\n%s", r)
	}
	if cfg := readFile(t, filepath.Join(dir, ".gitconfig")); strings.Contains(cfg, "gitlab") || strings.Contains(cfg, "oauth2") {
		t.Errorf("GitHub workspace config holds GitLab settings:\n%s", cfg)
	}
	for _, req := range svc.requestLog() {
		if !strings.HasPrefix(req, "GET /api/v3/") {
			t.Errorf("GitHub setup called %s; want only the GitHub API under /api/v3", req)
		}
	}
	if n := len(svc.requestLog()); n == 0 {
		t.Errorf("GitHub setup made no API calls")
	}
}

func TestGithubRejectedToken(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	dir := e.newWorkspaceDir("personal")
	r := e.deskhatWith(runOpts{Dir: dir, Stdin: "ghp_unknown"}, "setup", "--github", "-H", svc.URL, "--token-stdin", "--store", "file")
	if r.Code == 0 || !strings.Contains(r.Stderr, "rejected") || strings.Contains(strings.ToLower(r.Stderr), "gitlab") {
		t.Fatalf("an unknown GitHub token should be rejected without GitLab advice:\n%s", r)
	}
}
