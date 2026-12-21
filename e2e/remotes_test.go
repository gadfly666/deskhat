package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// remoteRepo makes a repo at dir with the given remotes (name → stored URL).
func (e *testEnv) remoteRepo(dir string, remotes map[string]string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		e.t.Fatal(err)
	}
	e.git(e.Home, "init", "-q", dir)
	for name, url := range remotes {
		e.git(dir, "remote", "add", name, url)
	}
}

// localConfig reads one key from a repo's own config file only.
func (e *testEnv) localConfig(repo, key string) string {
	e.t.Helper()
	r := e.run(runOpts{Dir: repo}, "git", "config", "--local", "--get", key)
	return strings.TrimSpace(r.Stdout)
}

func TestSetupSwitchesSSHRemotesToHTTPS(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	ws := e.newWorkspaceDir("client")
	https := svc.URL // the workspace host's HTTPS base, here the loopback fake
	e.writeScenario(scenario{"ssh": {
		{ArgsPrefix: []string{"-G", "gitlab-work"}, Stdout: "user git\nhostname 127.0.0.1\nport 22\n"},
		{ArgsPrefix: []string{"-G", "github.com"}, Stdout: "user git\nhostname github.com\nport 22\n"},
	}})

	a := filepath.Join(ws, "a")
	e.remoteRepo(a, map[string]string{
		"origin":   "git@127.0.0.1:g/a.git",
		"upstream": "ssh://git@127.0.0.1/g/up.git",
		"alias":    "git@gitlab-work:g/aliased.git",
		"other":    "git@github.com:x/y.git",
		"web":      "https://example.com/z.git",
		"mine":     https + "/g/already.git",
	})
	e.git(a, "config", "remote.origin.pushurl", "git@127.0.0.1:g/a-push.git")
	nested := filepath.Join(ws, "group", "sub", "c")
	e.remoteRepo(nested, map[string]string{"origin": "git@127.0.0.1:group/sub/c.git"})

	r := e.setupIn(ws, svc, aliceToken)
	if r.Code != 0 {
		t.Fatalf("setup:\n%s", r)
	}

	rewritten := []struct{ repo, key, want, original string }{
		{a, "remote.origin.url", https + "/g/a.git", "git@127.0.0.1:g/a.git"},
		{a, "remote.origin.pushurl", https + "/g/a-push.git", "git@127.0.0.1:g/a-push.git"},
		{a, "remote.upstream.url", https + "/g/up.git", "ssh://git@127.0.0.1/g/up.git"},
		{a, "remote.alias.url", https + "/g/aliased.git", "git@gitlab-work:g/aliased.git"},
		{nested, "remote.origin.url", https + "/group/sub/c.git", "git@127.0.0.1:group/sub/c.git"},
	}
	for _, c := range rewritten {
		if got := e.localConfig(c.repo, c.key); got != c.want {
			t.Errorf("%s %s = %q, want %q", filepath.Base(c.repo), c.key, got, c.want)
		}
		origKey := strings.TrimSuffix(strings.TrimSuffix(c.key, ".url"), ".pushurl")
		if strings.HasSuffix(c.key, ".pushurl") {
			origKey += ".deskhatOriginalPushurl"
		} else {
			origKey += ".deskhatOriginalUrl"
		}
		if got := e.localConfig(c.repo, origKey); got != c.original {
			t.Errorf("%s %s = %q, want the original %q", filepath.Base(c.repo), origKey, got, c.original)
		}
	}

	untouched := map[string]string{
		"remote.other.url": "git@github.com:x/y.git",
		"remote.web.url":   "https://example.com/z.git",
		"remote.mine.url":  https + "/g/already.git",
	}
	for key, want := range untouched {
		if got := e.localConfig(a, key); got != want {
			t.Errorf("%s = %q, want it untouched %q", key, got, want)
		}
		orig := strings.TrimSuffix(key, ".url") + ".deskhatOriginalUrl"
		if got := e.localConfig(a, orig); got != "" {
			t.Errorf("%s recorded for an untouched remote: %q", orig, got)
		}
	}

	for _, c := range e.callsNamed("ssh") {
		if len(c.Args) != 2 || c.Args[0] != "-G" {
			t.Errorf("setup ran ssh %q; only ssh -G <host> is allowed", c.Args)
		}
	}

	// Re-running setup changes nothing further.
	before := map[string]string{a: readFile(t, filepath.Join(a, ".git", "config")), nested: readFile(t, filepath.Join(nested, ".git", "config"))}
	if r := e.setupIn(ws, svc, aliceToken); r.Code != 0 {
		t.Fatalf("re-running setup:\n%s", r)
	}
	for repo, want := range before {
		if got := readFile(t, filepath.Join(repo, ".git", "config")); got != want {
			t.Errorf("re-running setup changed %s:\nbefore:\n%s\nafter:\n%s", repo, want, got)
		}
	}
}

func TestRemoteRewriteFetchesOverHTTPS(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceToken, alice)
	svc.setGitToken(aliceToken)
	svc.addRepo("g/a")
	ws := e.newWorkspaceDir("client")
	a := filepath.Join(ws, "a")
	e.remoteRepo(a, map[string]string{"origin": "git@127.0.0.1:g/a.git"})

	if r := e.setupIn(ws, svc, aliceToken); r.Code != 0 {
		t.Fatalf("setup:\n%s", r)
	}
	if r := e.run(runOpts{Dir: a}, "git", "fetch", "-q", "origin"); r.Code != 0 {
		t.Fatalf("fetch over the rewritten remote:\n%s", r)
	}
}
