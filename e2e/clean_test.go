package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// globalConfig is the test HOME's global git config file.
func (e *testEnv) globalConfig() string {
	return filepath.Join(e.Home, ".gitconfig")
}

// fileConfig reads every key of a git config file as "key=value" lines.
func (e *testEnv) fileConfig(path string) string {
	e.t.Helper()
	r := e.run(runOpts{}, "git", "config", "--file", path, "--list")
	return r.Stdout
}

func (e *testEnv) clean(dir string, args ...string) result {
	e.t.Helper()
	return e.deskhatWith(runOpts{Dir: dir}, append([]string{"clean"}, args...)...)
}

func TestCleanRemovesWorkspaceConfig(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	repo := w.repo()
	wsConfig := filepath.Join(w.Dir, ".gitconfig")
	e.git(w.Dir, "config", "--file", wsConfig, "core.autocrlf", "input")
	e.git(w.Dir, "config", "--file", wsConfig, "alias.st", "status -sb")
	e.git(e.Home, "config", "--global", "alias.co", "checkout")
	if r := w.credentialFill(repo); r.Code != 0 {
		t.Fatalf("credential before clean:\n%s", r)
	}

	r := e.clean(w.Dir)
	if r.Code != 0 {
		t.Fatalf("clean:\n%s", r)
	}

	if r := w.credentialFill(repo); r.Code == 0 || strings.Contains(r.Stdout, "password=") {
		t.Errorf("git still gets a credential after clean:\n%s", r)
	}
	left := e.fileConfig(wsConfig)
	for _, gone := range []string{"deskhat.", "credential.", "url.", "user.name", "user.email"} {
		if strings.Contains(left, gone) {
			t.Errorf("workspace config still has %s after clean:\n%s", gone, left)
		}
	}
	for _, kept := range []string{"core.autocrlf=input", "alias.st=status -sb"} {
		if !strings.Contains(left, kept) {
			t.Errorf("clean removed the user's own %s:\n%s", kept, left)
		}
	}
	global := e.fileConfig(e.globalConfig())
	if strings.Contains(global, w.Dir) {
		t.Errorf("global config still binds the workspace:\n%s", global)
	}
	if !strings.Contains(global, "alias.co=checkout") {
		t.Errorf("clean removed the user's own global key:\n%s", global)
	}
	assertNoFile(t, w.tokenFile())

	// A token from --token-stdin is a personal access token: say where to
	// revoke it.
	if !strings.Contains(r.Stdout, w.svc.URL+"/-/user_settings/personal_access_tokens") {
		t.Errorf("clean doesn't say where to revoke the token:\n%s", r)
	}
	if strings.Contains(r.Stdout+r.Stderr, aliceToken) {
		t.Errorf("clean printed the token:\n%s", r)
	}

	// The workspace is gone: cleaning again says so.
	if r := e.clean(w.Dir); r.Code == 0 || !strings.Contains(r.Stderr, "not in a workspace") {
		t.Errorf("second clean:\n%s", r)
	}
}

func TestCleanDeletesAnEmptyWorkspaceConfig(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	if r := e.clean(w.Dir); r.Code != 0 {
		t.Fatalf("clean:\n%s", r)
	}
	assertNoFile(t, filepath.Join(w.Dir, ".gitconfig"))
}

func TestCleanFromASubfolderAndOutside(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	outside := e.newWorkspaceDir("elsewhere")
	if r := e.clean(outside); r.Code == 0 || !strings.Contains(r.Stderr, "not in a workspace") {
		t.Errorf("clean outside any workspace:\n%s", r)
	}
	if !strings.Contains(e.fileConfig(e.globalConfig()), w.Dir) {
		t.Fatalf("clean outside removed the workspace")
	}
	if r := e.clean(w.repo()); r.Code != 0 {
		t.Fatalf("clean from a repo in the workspace:\n%s", r)
	}
	if strings.Contains(e.fileConfig(e.globalConfig()), w.Dir) {
		t.Errorf("clean from a subfolder left the workspace bound")
	}
}

// remoteWorkspace is a set-up workspace holding a repo whose SSH remotes
// setup switched to HTTPS.
func remoteWorkspace(t *testing.T, e *testEnv) (string, string, *fakeService) {
	t.Helper()
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	ws := e.newWorkspaceDir("client")
	repo := filepath.Join(ws, "a")
	e.remoteRepo(repo, map[string]string{
		"origin": "git@127.0.0.1:g/a.git",
		"web":    "https://example.com/z.git",
	})
	e.git(repo, "config", "remote.origin.pushurl", "ssh://git@127.0.0.1/g/a-push.git")
	if r := e.setupIn(ws, svc, aliceToken); r.Code != 0 {
		t.Fatalf("setup:\n%s", r)
	}
	if got := e.localConfig(repo, "remote.origin.url"); got != svc.URL+"/g/a.git" {
		t.Fatalf("setup didn't switch the remote: %q", got)
	}
	return ws, repo, svc
}

func TestCleanRestoresRemotesWhenAsked(t *testing.T) {
	e := newEnv(t)
	ws, repo, _ := remoteWorkspace(t, e)
	r := e.clean(ws, "--restore-remotes")
	if r.Code != 0 {
		t.Fatalf("clean --restore-remotes:\n%s", r)
	}
	for key, want := range map[string]string{
		"remote.origin.url":     "git@127.0.0.1:g/a.git",
		"remote.origin.pushurl": "ssh://git@127.0.0.1/g/a-push.git",
		"remote.web.url":        "https://example.com/z.git",
	} {
		if got := e.localConfig(repo, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	local := e.run(runOpts{Dir: repo}, "git", "config", "--local", "--list").Stdout
	if strings.Contains(strings.ToLower(local), "deskhatoriginal") {
		t.Errorf("the records of the original URLs are still there:\n%s", local)
	}
	if !strings.Contains(r.Stdout, "git@127.0.0.1:g/a.git") {
		t.Errorf("clean doesn't report the restored remote:\n%s", r)
	}
}

func TestCleanWithoutTerminalLeavesRemotesOnHTTPS(t *testing.T) {
	e := newEnv(t)
	ws, repo, svc := remoteWorkspace(t, e)
	r := e.clean(ws)
	if r.Code != 0 {
		t.Fatalf("clean:\n%s", r)
	}
	if got := e.localConfig(repo, "remote.origin.url"); got != svc.URL+"/g/a.git" {
		t.Errorf("clean without --restore-remotes changed the remote to %q", got)
	}
	if !strings.Contains(r.Stdout+r.Stderr, "--restore-remotes") {
		t.Errorf("clean doesn't mention --restore-remotes:\n%s", r)
	}
}

func TestCleanLeavesARemoteTheUserChanged(t *testing.T) {
	e := newEnv(t)
	ws, repo, _ := remoteWorkspace(t, e)
	e.git(repo, "remote", "set-url", "origin", "https://mirror.example/g/a.git")
	r := e.clean(ws, "--restore-remotes")
	if r.Code != 0 {
		t.Fatalf("clean:\n%s", r)
	}
	if got := e.localConfig(repo, "remote.origin.url"); got != "https://mirror.example/g/a.git" {
		t.Errorf("clean overwrote a remote changed since setup: %q", got)
	}
	if !strings.Contains(r.Stdout+r.Stderr, "mirror.example") {
		t.Errorf("clean doesn't say it left the changed remote alone:\n%s", r)
	}
}

func TestCleanKeepsASharedAccountsToken(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	second := e.newWorkspaceDir("client-two")
	if r := e.setupIn(second, w.svc, aliceToken); r.Code != 0 {
		t.Fatalf("second setup:\n%s", r)
	}

	r := e.clean(w.Dir)
	if r.Code != 0 {
		t.Fatalf("clean:\n%s", r)
	}
	if _, err := os.Stat(w.tokenFile()); err != nil {
		t.Fatalf("clean deleted a token another workspace uses: %v", err)
	}
	if !strings.Contains(r.Stdout, second) {
		t.Errorf("clean doesn't say which workspace still uses the account:\n%s", r)
	}
	other := gitlabWorkspace{e: e, svc: w.svc, Dir: second, Account: w.Account}
	if r := other.credentialFill(other.repo()); r.Code != 0 || !strings.Contains(r.Stdout, "password="+aliceToken) {
		t.Fatalf("the other workspace lost its credential:\n%s", r)
	}

	if r := e.clean(second); r.Code != 0 {
		t.Fatalf("clean of the last workspace:\n%s", r)
	}
	assertNoFile(t, w.tokenFile())
}

func TestCleanDeletesOSStoreEntry(t *testing.T) {
	for _, c := range []struct{ name, goos string }{{"keychain", "darwin"}, {"secret-service", "linux"}} {
		t.Run(c.name, func(t *testing.T) {
			osStore(t, c.goos)
			e := newEnv(t)
			svc := newFakeService(t)
			w, r := setupOS(t, e, svc)
			if r.Code != 0 {
				t.Fatalf("setup:\n%s", r)
			}
			r = e.deskhatWith(runOpts{Dir: w.Dir, Env: storeEnv()}, "clean")
			if r.Code != 0 {
				t.Fatalf("clean:\n%s", r)
			}
			if _, ok := e.fakeSecrets()[osKey(w.Account)]; ok {
				t.Errorf("the OS store entry survived clean")
			}
			assertTokenNeverOnArgv(e, aliceToken)
		})
	}
}

func TestCleanSaysWhereToRevokeABrowserLogin(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(2*time.Hour))
	r := e.clean(w.Dir)
	if r.Code != 0 {
		t.Fatalf("clean:\n%s", r)
	}
	if !strings.Contains(r.Stdout, w.svc.URL+"/-/user_settings/applications") {
		t.Errorf("clean doesn't point to the authorized applications page:\n%s", r)
	}
}

func TestCleanGithubRevokePage(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	dir, _ := setupGithub(t, e, svc, bobToken, bob)
	r := e.clean(dir)
	if r.Code != 0 {
		t.Fatalf("clean:\n%s", r)
	}
	if !strings.Contains(r.Stdout, svc.URL+"/settings/tokens") {
		t.Errorf("clean doesn't point to GitHub's token settings:\n%s", r)
	}
}
