package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shimDir is where shim install puts the shims: deskhat's data folder.
func (e *testEnv) shimDir() string {
	return filepath.Join(e.Home, ".local", "share", "deskhat", "shims")
}

// shimPath is the test PATH with the shim folder first.
func (e *testEnv) shimPath() string {
	return "PATH=" + e.shimDir() + string(os.PathListSeparator) + fakeBinDir + string(os.PathListSeparator) + gitBinDir
}

// installShims runs shim install without touching any shell profile.
func (e *testEnv) installShims() result {
	e.t.Helper()
	r := e.deskhatWith(runOpts{Env: []string{"PROFILE=/dev/null"}}, "shim", "install")
	if r.Code != 0 {
		e.t.Fatalf("shim install:\n%s", r)
	}
	return r
}

// shim runs the named shim from dir, with the shim folder first on PATH.
func (e *testEnv) shim(dir, cli string, args ...string) result {
	e.t.Helper()
	return e.runProgram(runOpts{Dir: dir, Env: []string{e.shimPath()}}, filepath.Join(e.shimDir(), cli), args...)
}

// lastCall is the last logged call of the named fake, failing the test when
// there is none.
func (e *testEnv) lastCall(name string) call {
	e.t.Helper()
	cs := e.callsNamed(name)
	if len(cs) == 0 {
		e.t.Fatalf("%s was never run; calls: %+v", name, e.calls())
	}
	return cs[len(cs)-1]
}

func assertEnv(t *testing.T, c call, key, want string) {
	t.Helper()
	got, ok := c.env(key)
	if !ok || got != want {
		t.Errorf("%s saw %s=%q (set: %v), want %q", c.Name, key, got, ok, want)
	}
}

func assertNoEnv(t *testing.T, c call, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if v, ok := c.env(key); ok {
			t.Errorf("%s saw %s=%q, want it unset", c.Name, key, v)
		}
	}
}

var tokenVars = []string{"GITLAB_TOKEN", "GH_TOKEN", "GH_ENTERPRISE_TOKEN", "GLAB_IS_OAUTH2", "GITLAB_HOST", "GH_HOST"}

func TestGlabShimInsideAndOutsideWorkspace(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e) // personal access token
	e.installShims()

	sub := filepath.Join(w.Dir, "group", "not-a-repo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{w.Dir, sub, w.repo()} {
		r := e.shim(dir, "glab", "mr", "list", "--assignee=@me")
		if r.Code != 0 {
			t.Fatalf("glab shim in %s:\n%s", dir, r)
		}
		c := e.lastCall("glab")
		if strings.Join(c.Args, " ") != "mr list --assignee=@me" {
			t.Errorf("glab got args %q", c.Args)
		}
		assertEnv(t, c, "GITLAB_TOKEN", aliceToken)
		// Not gitlab.com: glab is pointed at the workspace's host, so a
		// command outside a repo can't send the token to gitlab.com.
		assertEnv(t, c, "GITLAB_HOST", w.svc.URL)
		// A personal access token: glab must not send it as OAuth.
		assertNoEnv(t, c, "GLAB_IS_OAUTH2", "GH_TOKEN", "GH_ENTERPRISE_TOKEN")
	}

	outside := e.newWorkspaceDir("elsewhere")
	if r := e.shim(outside, "glab", "version"); r.Code != 0 {
		t.Fatalf("glab shim outside:\n%s", r)
	}
	assertNoEnv(t, e.lastCall("glab"), tokenVars...)
	assertTokenNeverOnArgv(e, aliceToken)
}

func TestGhShimSetsEnterpriseTokenOffGithubCom(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	dir, _ := setupGithub(t, e, svc, bobToken, bob)
	e.installShims()

	if r := e.shim(dir, "gh", "pr", "status"); r.Code != 0 {
		t.Fatalf("gh shim:\n%s", r)
	}
	c := e.lastCall("gh")
	// The fake host isn't github.com, so gh reads GH_ENTERPRISE_TOKEN.
	assertEnv(t, c, "GH_ENTERPRISE_TOKEN", bobToken)
	assertEnv(t, c, "GH_HOST", svc.hostPort())
	assertNoEnv(t, c, "GH_TOKEN", "GITLAB_TOKEN", "GLAB_IS_OAUTH2")

	// A GH_HOST the user set is left alone.
	r := e.runProgram(runOpts{Dir: dir, Env: []string{e.shimPath(), "GH_HOST=example.test"}}, filepath.Join(e.shimDir(), "gh"), "pr", "status")
	if r.Code != 0 {
		t.Fatalf("gh shim:\n%s", r)
	}
	assertEnv(t, e.lastCall("gh"), "GH_HOST", "example.test")

	// The glab shim in a GitHub-only workspace passes nothing.
	if r := e.shim(dir, "glab", "version"); r.Code != 0 {
		t.Fatalf("glab shim:\n%s", r)
	}
	assertNoEnv(t, e.lastCall("glab"), tokenVars...)
}

func TestGlabShimForOAuthAccount(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(2*time.Hour)) // browser login
	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.140.0 (2026-11-02)\n"}}})
	e.installShims()

	if r := e.shim(w.Dir, "glab", "api", "user"); r.Code != 0 {
		t.Fatalf("glab shim:\n%s", r)
	}
	c := e.lastCall("glab")
	assertEnv(t, c, "GITLAB_TOKEN", expiringToken)
	assertEnv(t, c, "GLAB_IS_OAUTH2", "true")
}

func TestShimRenewsNearExpiry(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(5*time.Minute))
	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.140.0\n"}}})
	e.installShims()

	if r := e.shim(w.Dir, "glab", "api", "user"); r.Code != 0 {
		t.Fatalf("glab shim:\n%s", r)
	}
	assertEnv(t, e.lastCall("glab"), "GITLAB_TOKEN", "renewed-token-1")
	if _, issued := w.svc.refreshCounts(); issued != 1 {
		t.Errorf("renewals: %d, want 1", issued)
	}
}

func TestOldGlabIsRefusedForOAuthAccountAndVersionIsCached(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(2*time.Hour))
	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.100.0 (2025-03-01)\n"}}})
	e.installShims()
	before := len(e.callsNamed("glab"))

	for i := range 2 {
		r := e.shim(w.Dir, "glab", "api", "user")
		if r.Code == 0 {
			t.Fatalf("run %d: old glab with an OAuth account should be refused:\n%s", i, r)
		}
		for _, want := range []string{"1.100.0", "1.111", "upgrade"} {
			if !strings.Contains(r.Stderr, want) {
				t.Errorf("run %d: refusal doesn't mention %q:\n%s", i, want, r)
			}
		}
	}
	for _, c := range e.callsNamed("glab")[before:] {
		if len(c.Args) == 0 || c.Args[0] != "version" {
			t.Errorf("glab ran with %q despite the refusal", c.Args)
		}
	}
	// shim install already asked glab for its version: the cache answers
	// both shim runs.
	if n := len(e.callsNamed("glab")) - before; n != 0 {
		t.Errorf("glab version ran %d more times after shim install, want 0 (cached)", n)
	}

	// A personal-access-token workspace works with the same old glab.
	pat := setupGitlab(t, e)
	if r := e.shim(pat.Dir, "glab", "api", "user"); r.Code != 0 {
		t.Fatalf("old glab with a PAT account:\n%s", r)
	}
}

func TestGlabVersionCacheFollowsTheBinary(t *testing.T) {
	e := newEnv(t)
	w := renewalWorkspace(t, e, time.Now().Add(2*time.Hour))
	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.140.0\n"}}})

	// A glab of our own, so the test can replace it without disturbing others.
	bin := t.TempDir()
	glab := filepath.Join(bin, "glab")
	script := "#!/bin/sh\nexec '" + filepath.Join(fakeBinDir, "glab") + "' \"$@\"\n"
	if err := os.WriteFile(glab, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := "PATH=" + e.shimDir() + string(os.PathListSeparator) + bin + string(os.PathListSeparator) + gitBinDir
	run := func() result {
		return e.runProgram(runOpts{Dir: w.Dir, Env: []string{path}}, filepath.Join(e.shimDir(), "glab"), "api", "user")
	}
	if r := e.deskhatWith(runOpts{Env: []string{path, "PROFILE=/dev/null"}}, "shim", "install"); r.Code != 0 {
		t.Fatalf("shim install:\n%s", r)
	}
	versions := func() int {
		n := 0
		for _, c := range e.callsNamed("glab") {
			if len(c.Args) > 0 && c.Args[0] == "version" {
				n++
			}
		}
		return n
	}
	start := versions()
	if r := run(); r.Code != 0 {
		t.Fatalf("glab shim:\n%s", r)
	}
	if n := versions() - start; n != 0 {
		t.Errorf("glab version ran %d times with a warm cache", n)
	}

	// glab is replaced in place, at the same path (an upgrade): the new
	// modification time makes the shim ask again, once.
	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.100.0\n"}}})
	if err := os.WriteFile(glab, []byte(script+"# upgraded\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(glab, later, later); err != nil {
		t.Fatal(err)
	}
	if r := run(); r.Code == 0 || !strings.Contains(r.Stderr, "1.100.0") {
		t.Fatalf("after replacing glab, want a refusal naming 1.100.0:\n%s", r)
	}
	if n := versions() - start; n != 1 {
		t.Errorf("glab version ran %d times after the binary changed, want 1", n)
	}
}

func TestShimNeverRunsItself(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	e.installShims()

	// A second link to deskhat named glab, earlier on PATH than the real
	// glab, as after copying the shims elsewhere.
	other := t.TempDir()
	if err := os.Symlink(filepath.Join(e.shimDir(), "glab"), filepath.Join(other, "glab")); err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	path := "PATH=" + e.shimDir() + sep + other + sep + e.shimDir() + sep + fakeBinDir + sep + gitBinDir
	r := e.runProgram(runOpts{Dir: w.Dir, Env: []string{path}}, filepath.Join(e.shimDir(), "glab"), "api", "user")
	if r.Code != 0 {
		t.Fatalf("glab shim:\n%s", r)
	}
	assertEnv(t, e.lastCall("glab"), "GITLAB_TOKEN", aliceToken)

	// With no real glab anywhere, the shim says so instead of looping.
	path = "PATH=" + e.shimDir() + sep + other + sep + gitBinDir
	r = e.runProgram(runOpts{Dir: w.Dir, Env: []string{path}}, filepath.Join(e.shimDir(), "glab"), "api", "user")
	if r.Code == 0 || !strings.Contains(r.Stderr, "glab") || !strings.Contains(r.Stderr, "not") {
		t.Fatalf("with no real glab, want a clear failure:\n%s", r)
	}
}

func TestShimInstallCreatesShimsOnlyForInstalledCLIs(t *testing.T) {
	e := newEnv(t)
	onlyGh := t.TempDir()
	if err := os.Symlink(filepath.Join(fakeBinDir, "gh"), filepath.Join(onlyGh, "gh")); err != nil {
		t.Fatal(err)
	}
	path := "PATH=" + onlyGh + string(os.PathListSeparator) + gitBinDir
	r := e.deskhatWith(runOpts{Env: []string{path, "PROFILE=/dev/null"}}, "shim", "install")
	if r.Code != 0 {
		t.Fatalf("shim install:\n%s", r)
	}
	if _, err := os.Lstat(filepath.Join(e.shimDir(), "gh")); err != nil {
		t.Errorf("no gh shim: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(e.shimDir(), "glab")); err == nil {
		t.Errorf("glab shim created though glab isn't installed")
	}
	if !strings.Contains(r.Stdout+r.Stderr, "glab") {
		t.Errorf("shim install doesn't mention the missing glab:\n%s", r)
	}

	// Installing glab and re-running adds its shim.
	r = e.deskhatWith(runOpts{Env: []string{"PROFILE=/dev/null"}}, "shim", "install")
	if _, err := os.Lstat(filepath.Join(e.shimDir(), "glab")); err != nil || r.Code != 0 {
		t.Errorf("re-run didn't add the glab shim (%v):\n%s", err, r)
	}
}

func TestShimInstallReportsGlabVersion(t *testing.T) {
	e := newEnv(t)
	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.140.0 (2026-11-02)\n"}}})
	r := e.installShims()
	if !strings.Contains(r.Stdout, "1.140.0") {
		t.Errorf("shim install doesn't report glab's version:\n%s", r)
	}
}

func TestShimInstallEditsProfileOnce(t *testing.T) {
	e := newEnv(t)
	zshrc := filepath.Join(e.Home, ".zshrc")
	mine := "# my own settings\nalias ll='ls -l'\n"
	if err := os.WriteFile(zshrc, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"SHELL=/bin/zsh"}
	r := e.deskhatWith(runOpts{Env: env}, "shim", "install")
	if r.Code != 0 {
		t.Fatalf("shim install:\n%s", r)
	}
	if !strings.Contains(r.Stdout, zshrc) {
		t.Errorf("shim install doesn't name the profile it changed:\n%s", r)
	}
	first := readFile(t, zshrc)
	if !strings.HasPrefix(first, mine) {
		t.Errorf("the user's own lines changed:\n%s", first)
	}
	if !strings.Contains(first, ".local/share/deskhat/shims") {
		t.Errorf("the profile block doesn't name the shim folder:\n%s", first)
	}
	if _, err := os.Stat(filepath.Join(e.Home, ".bashrc")); err == nil {
		t.Errorf("a zsh user got a .bashrc")
	}

	// The block works: a login shell reading it has the shims first.
	sh := "/bin/sh"
	got := e.runProgram(runOpts{Env: []string{"PATH=/usr/bin:/bin"}}, sh, "-c", ". "+shellQuoteTest(zshrc)+" && printf %s \"$PATH\"")
	if !strings.HasPrefix(got.Stdout, e.shimDir()+":") || !strings.Contains(got.Stdout, filepath.Join(e.Home, ".local", "bin")) {
		t.Errorf("after sourcing the block PATH is %q", got.Stdout)
	}

	r = e.deskhatWith(runOpts{Env: env}, "shim", "install")
	if r.Code != 0 {
		t.Fatalf("second shim install:\n%s", r)
	}
	if second := readFile(t, zshrc); second != first {
		t.Errorf("re-running changed the profile:\nfirst:\n%s\nsecond:\n%s", first, second)
	}

	// PROFILE=/dev/null leaves every profile alone.
	e2 := newEnv(t)
	r = e2.deskhatWith(runOpts{Env: []string{"SHELL=/bin/bash", "PROFILE=/dev/null"}}, "shim", "install")
	if r.Code != 0 {
		t.Fatalf("shim install:\n%s", r)
	}
	for _, name := range []string{".bashrc", ".zshrc", ".profile", ".bash_profile"} {
		if _, err := os.Stat(filepath.Join(e2.Home, name)); err == nil {
			t.Errorf("PROFILE=/dev/null still wrote %s", name)
		}
	}
}

func TestShimInstallUsesBashrcForBash(t *testing.T) {
	e := newEnv(t)
	r := e.deskhatWith(runOpts{Env: []string{"SHELL=/bin/bash"}}, "shim", "install")
	bashrc := filepath.Join(e.Home, ".bashrc")
	if r.Code != 0 || !strings.Contains(readFile(t, bashrc), "deskhat") {
		t.Fatalf("no block in .bashrc:\n%s", r)
	}
}

func TestShimInstallWarnsWhenShimsAreNotFirst(t *testing.T) {
	e := newEnv(t)
	r := e.installShims() // the test PATH doesn't start with the shim folder
	if !strings.Contains(r.Stderr, "not first on PATH") {
		t.Errorf("no warning about PATH order:\n%s", r)
	}
	r = e.deskhatWith(runOpts{Env: []string{e.shimPath(), "PROFILE=/dev/null"}}, "shim", "install")
	if strings.Contains(r.Stderr, "not first on PATH") {
		t.Errorf("warned though the shims are first:\n%s", r)
	}
}

func shellQuoteTest(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
