package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The --json shapes, as docs/json-output.md documents them. Decoding is
// strict: an undocumented field fails the test.

type listJSON struct {
	Version    int `json:"version"`
	Workspaces []struct {
		Path     string `json:"path"`
		Accounts []struct {
			Account  string `json:"account"`
			Service  string `json:"service"`
			Host     string `json:"host"`
			URL      string `json:"url"`
			Username string `json:"username"`
			Store    string `json:"store"`
		} `json:"accounts"`
	} `json:"workspaces"`
}

type doctorJSON struct {
	Version  int           `json:"version"`
	OK       bool          `json:"ok"`
	Problems int           `json:"problems"`
	Checks   []doctorCheck `json:"checks"`
}

type doctorCheck struct {
	Workspace string `json:"workspace"`
	Account   string `json:"account"`
	Check     string `json:"check"`
	Status    string `json:"status"`
	Message   string `json:"message"`
}

func decodeStrict(t *testing.T, out string, v any) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("output doesn't match the documented shape: %v\n%s", err, out)
	}
}

func assertNoToken(t *testing.T, r result, tokens ...string) {
	t.Helper()
	for _, tok := range tokens {
		if strings.Contains(r.Stdout+r.Stderr, tok) {
			t.Errorf("output contains a token:\n%s", r)
		}
	}
}

// doctor runs doctor --json with the shims first on PATH, as after a
// finished shim install, plus extra environment.
func (e *testEnv) doctor(extra ...string) (doctorJSON, result) {
	e.t.Helper()
	r := e.deskhatWith(runOpts{Env: append([]string{e.shimPath()}, extra...)}, "doctor", "--json")
	var d doctorJSON
	decodeStrict(e.t, r.Stdout, &d)
	if d.Version != 1 {
		e.t.Errorf("doctor --json version %d, want 1", d.Version)
	}
	if d.OK != (r.Code == 0) {
		e.t.Errorf("ok=%v but exit %d", d.OK, r.Code)
	}
	return d, r
}

// find returns the checks with the given name.
func (d doctorJSON) find(name string) []doctorCheck {
	var out []doctorCheck
	for _, c := range d.Checks {
		if c.Check == name {
			out = append(out, c)
		}
	}
	return out
}

// assertCheck fails unless some check of that name has the status, and
// returns its message.
func assertCheck(t *testing.T, d doctorJSON, name, status string) string {
	t.Helper()
	for _, c := range d.find(name) {
		if c.Status == status {
			return c.Message
		}
	}
	t.Errorf("no %s check with status %s in %+v", name, status, d.Checks)
	return ""
}

func healthyGitlab(t *testing.T, e *testEnv) gitlabWorkspace {
	t.Helper()
	w := setupGitlab(t, e)
	e.installShims()
	return w
}

func TestListShowsEveryWorkspace(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	svc := newFakeService(t)
	ghDir, _ := setupGithub(t, e, svc, bobToken, bob)

	r := e.deskhat("list")
	if r.Code != 0 {
		t.Fatalf("list:\n%s", r)
	}
	for _, want := range []string{w.Dir, ghDir, "gitlab", "github", "alice", "bob", "file", w.svc.hostPort()} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("list doesn't show %q:\n%s", want, r)
		}
	}
	assertNoToken(t, r, aliceToken, bobToken)

	r = e.deskhat("list", "--json")
	if r.Code != 0 {
		t.Fatalf("list --json:\n%s", r)
	}
	var l listJSON
	decodeStrict(t, r.Stdout, &l)
	if l.Version != 1 || len(l.Workspaces) != 2 {
		t.Fatalf("list --json: %+v", l)
	}
	got := map[string]string{}
	for _, ws := range l.Workspaces {
		for _, a := range ws.Accounts {
			got[ws.Path] = a.Account + " " + a.Service + " " + a.Host + " " + a.URL + " " + a.Username + " " + a.Store
		}
	}
	if want := w.Account + " gitlab " + w.svc.hostPort() + " " + w.svc.URL + " alice file"; got[w.Dir] != want {
		t.Errorf("gitlab workspace: %q, want %q", got[w.Dir], want)
	}
	if want := "github:" + svc.hostPort() + ":bob github " + svc.hostPort() + " " + svc.URL + " bob file"; got[ghDir] != want {
		t.Errorf("github workspace: %q, want %q", got[ghDir], want)
	}
	assertNoToken(t, r, aliceToken, bobToken)
}

func TestListShowsOSStore(t *testing.T) {
	for _, c := range []struct{ kind, goos string }{{"keychain", "darwin"}, {"secret-service", "linux"}} {
		t.Run(c.kind, func(t *testing.T) {
			osStore(t, c.goos)
			e := newEnv(t)
			w, r := setupOS(t, e, newFakeService(t))
			if r.Code != 0 {
				t.Fatalf("setup:\n%s", r)
			}
			r = e.deskhatWith(runOpts{Env: storeEnv()}, "list", "--json")
			var l listJSON
			decodeStrict(t, r.Stdout, &l)
			if len(l.Workspaces) != 1 || l.Workspaces[0].Accounts[0].Store != c.kind {
				t.Errorf("list --json for %s: %s", w.Account, r.Stdout)
			}
		})
	}
}

func TestListWithNoWorkspaces(t *testing.T) {
	e := newEnv(t)
	r := e.deskhat("list", "--json")
	var l listJSON
	decodeStrict(t, r.Stdout, &l)
	if r.Code != 0 || l.Version != 1 || l.Workspaces == nil || len(l.Workspaces) != 0 {
		t.Errorf("list --json with no workspaces: want version 1 and []:\n%s", r)
	}
}

func TestDoctorHealthyWorkspace(t *testing.T) {
	e := newEnv(t)
	healthyGitlab(t, e)
	d, r := e.doctor()
	if r.Code != 0 || !d.OK || d.Problems != 0 {
		t.Fatalf("doctor on a healthy workspace:\n%s", r)
	}
	for _, name := range []string{"token", "login", "username", "identity", "remotes", "shim"} {
		assertCheck(t, d, name, "ok")
	}
	// A file-stored account is a warning with the move command, not a
	// failure.
	msg := assertCheck(t, d, "store", "warn")
	if !strings.Contains(msg, "deskhat setup --store os") || !strings.Contains(msg, ".local/share/deskhat/tokens") {
		t.Errorf("the file-store warning lacks the path or move command: %q", msg)
	}
	assertNoToken(t, r, aliceToken)

	// The text form says the same and exits the same.
	tr := e.deskhatWith(runOpts{Env: []string{e.shimPath()}}, "doctor")
	if tr.Code != 0 || !strings.Contains(tr.Stdout, "deskhat setup --store os") {
		t.Errorf("doctor text output:\n%s", tr)
	}
	assertNoToken(t, tr, aliceToken)
}

func TestDoctorFailures(t *testing.T) {
	cases := []struct {
		name   string
		check  string
		want   string // in the message
		break_ func(t *testing.T, e *testEnv, w gitlabWorkspace) []string
	}{
		{"token missing", "token", "deskhat setup", func(t *testing.T, e *testEnv, w gitlabWorkspace) []string {
			os.Remove(w.tokenFile())
			return nil
		}},
		{"token rejected", "login", "rejected", func(t *testing.T, e *testEnv, w gitlabWorkspace) []string {
			w.svc.removeToken(aliceToken)
			return nil
		}},
		{"account renamed", "username", "alice-renamed", func(t *testing.T, e *testEnv, w gitlabWorkspace) []string {
			w.svc.addToken(aliceToken, fakeUser{Username: "alice-renamed", Name: alice.Name, Email: alice.Email, CommitEmail: alice.CommitEmail})
			return nil
		}},
		{"identity unset", "identity", "user.email", func(t *testing.T, e *testEnv, w gitlabWorkspace) []string {
			e.git(w.Dir, "config", "--file", filepath.Join(w.Dir, ".gitconfig"), "--unset", "user.email")
			return nil
		}},
		{"remote on ssh", "remotes", "git@127.0.0.1:g/late.git", func(t *testing.T, e *testEnv, w gitlabWorkspace) []string {
			e.remoteRepo(filepath.Join(w.Dir, "late"), map[string]string{"origin": "git@127.0.0.1:g/late.git"})
			return nil
		}},
		{"shims not first", "shim", "PATH", func(t *testing.T, e *testEnv, w gitlabWorkspace) []string {
			return []string{"PATH=" + fakeBinDir + string(os.PathListSeparator) + e.shimDir() + string(os.PathListSeparator) + gitBinDir}
		}},
		{"shim missing", "shim", "deskhat shim install", func(t *testing.T, e *testEnv, w gitlabWorkspace) []string {
			os.Remove(filepath.Join(e.shimDir(), "glab"))
			return nil
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			w := healthyGitlab(t, e)
			env := c.break_(t, e, w)
			d, r := e.doctor(env...)
			if r.Code == 0 || d.OK || d.Problems == 0 {
				t.Fatalf("doctor should fail:\n%s", r)
			}
			if msg := assertCheck(t, d, c.check, "fail"); !strings.Contains(msg, c.want) {
				t.Errorf("%s message %q doesn't mention %q", c.check, msg, c.want)
			}
			for _, f := range d.find(c.check) {
				if f.Workspace == "" && f.Check != "shim" {
					t.Errorf("a workspace check doesn't name its workspace: %+v", f)
				}
			}
			assertNoToken(t, r, aliceToken)
		})
	}
}

func TestDoctorOldGlabForOAuthAccount(t *testing.T) {
	e := newEnv(t)
	renewalWorkspace(t, e, time.Now().Add(2*time.Hour))
	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.100.0\n"}}})
	e.installShims()
	d, r := e.doctor()
	if r.Code == 0 {
		t.Fatalf("doctor should fail for an old glab:\n%s", r)
	}
	if msg := assertCheck(t, d, "cli", "fail"); !strings.Contains(msg, "1.100.0") || !strings.Contains(msg, "1.111") {
		t.Errorf("cli message: %q", msg)
	}
	assertNoToken(t, r, expiringToken)

	e.writeScenario(scenario{"glab": {{ArgsPrefix: []string{"version"}, Stdout: "glab version 1.140.0\n"}}})
	os.RemoveAll(filepath.Join(e.Home, ".local", "state", "deskhat", "cli-versions.json"))
	d, r = e.doctor()
	if msg := assertCheck(t, d, "cli", "ok"); r.Code != 0 || !strings.Contains(msg, "1.140.0") {
		t.Errorf("doctor with glab 1.140.0 (%q):\n%s", msg, r)
	}
}

func TestDoctorMissingCLIIsInformation(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e)
	_ = w
	onlyGh := t.TempDir()
	if err := os.Symlink(filepath.Join(fakeBinDir, "gh"), filepath.Join(onlyGh, "gh")); err != nil {
		t.Fatal(err)
	}
	path := "PATH=" + e.shimDir() + string(os.PathListSeparator) + onlyGh + string(os.PathListSeparator) + gitBinDir
	if r := e.deskhatWith(runOpts{Env: []string{path, "PROFILE=/dev/null"}}, "shim", "install"); r.Code != 0 {
		t.Fatalf("shim install:\n%s", r)
	}
	d, r := e.doctor(path)
	if r.Code != 0 || !d.OK {
		t.Fatalf("a missing glab should not fail doctor:\n%s", r)
	}
	if msg := assertCheck(t, d, "cli", "info"); !strings.Contains(msg, "glab") {
		t.Errorf("cli info doesn't name glab: %q", msg)
	}
}

func TestDoctorStoreUnreachable(t *testing.T) {
	e := newEnv(t)
	w, r := setupOS(t, e, newFakeService(t))
	if r.Code != 0 {
		t.Fatalf("setup:\n%s", r)
	}
	e.installShims()
	var env []string
	switch runtime.GOOS {
	case "darwin":
		env = storeEnv()
		e.writeScenario(scenario{"security": {{ArgsPrefix: []string{"find-generic-password"}, Stderr: "security: locked\n", Exit: 36}}})
	case "linux":
		env = storeEnv() // a session bus, but the store is locked and there's no display
		e.writeScenario(scenario{"busctl": {{ArgsPrefix: []string{"--user", "--timeout=3", "get-property"}, Stdout: "b true\n"}}})
	default:
		t.Skip("no OS token store on " + runtime.GOOS)
	}
	d, r := e.doctor(env...)
	if r.Code == 0 {
		t.Fatalf("doctor should fail with an unreachable store:\n%s", r)
	}
	assertCheck(t, d, "store", "fail")
	assertNoToken(t, r, aliceToken)
	_ = w
}

func TestDoctorWithNoWorkspaces(t *testing.T) {
	e := newEnv(t)
	d, r := e.doctor()
	if r.Code != 0 || !d.OK || d.Checks == nil {
		t.Errorf("doctor with no workspaces:\n%s", r)
	}
}

func TestJSONShapesAreDocumented(t *testing.T) {
	doc := readFile(t, filepath.Join(moduleRoot, "docs", "json-output.md"))
	for _, field := range []string{`"version"`, `"workspaces"`, `"path"`, `"accounts"`, `"account"`, `"service"`, `"host"`, `"url"`, `"username"`, `"store"`,
		`"ok"`, `"problems"`, `"checks"`, `"workspace"`, `"check"`, `"status"`, `"message"`} {
		if !strings.Contains(doc, field) {
			t.Errorf("docs/json-output.md doesn't document %s", field)
		}
	}
}
