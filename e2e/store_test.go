package e2e

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// osStore names the native OS token store under test, and skips the test on
// other systems: each backend's tests run on its own OS.
func osStore(t *testing.T, goos string) {
	t.Helper()
	if runtime.GOOS != goos {
		t.Skipf("the %s token store is tested on %s", goos, goos)
	}
}

// storeEnv is the extra environment a store test runs deskhat with. On Linux
// it names a session bus, so the Secret Service counts as reachable.
func storeEnv() []string {
	if runtime.GOOS == "linux" {
		return []string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/fake/bus"}
	}
	return nil
}

// setupOS runs a token-on-stdin GitLab setup for alice with extra setup
// arguments (such as --store os) and returns the workspace and result.
func setupOS(t *testing.T, e *testEnv, svc *fakeService, extra ...string) (gitlabWorkspace, result) {
	t.Helper()
	svc.addToken(aliceToken, alice)
	w := gitlabWorkspace{e: e, svc: svc, Dir: e.newWorkspaceDir("client"), Account: "gitlab:" + svc.hostPort() + ":alice"}
	args := append([]string{"setup", "--gitlab", "-H", svc.URL, "--token-stdin"}, extra...)
	r := e.deskhatWith(runOpts{Dir: w.Dir, Stdin: aliceToken, Env: storeEnv()}, args...)
	return w, r
}

func (w gitlabWorkspace) credentialGet() result {
	w.e.t.Helper()
	return w.e.deskhatWith(runOpts{Stdin: "protocol=http\nhost=" + w.svc.hostPort() + "\n\n", Env: storeEnv()}, "credential", w.Account, "get")
}

func keychainKey(account string) string {
	return "keychain service=deskhat account=" + account
}

func secretServiceKey(account string) string {
	return "secret-service account=" + account + " service=deskhat"
}

// osKey is the fake's key for an account in the native OS store.
func osKey(account string) string {
	if runtime.GOOS == "linux" {
		return secretServiceKey(account)
	}
	return keychainKey(account)
}

func assertNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		t.Errorf("%s exists, want none", path)
	}
}

// assertTokenNeverOnArgv checks the token, raw or hex-encoded, on every
// logged command line.
func assertTokenNeverOnArgv(e *testEnv, token string) {
	e.t.Helper()
	e.assertNoSecretInArgv(token)
	e.assertNoSecretInArgv(hex.EncodeToString([]byte(token)))
}

func TestOSStoreRoundTrip(t *testing.T) {
	for _, c := range []struct{ name, goos string }{{"keychain", "darwin"}, {"secret-service", "linux"}} {
		t.Run(c.name, func(t *testing.T) {
			osStore(t, c.goos)
			e := newEnv(t)
			svc := newFakeService(t)
			w, r := setupOS(t, e, svc) // no --store: the OS store is the default
			if r.Code != 0 {
				t.Fatalf("setup:\n%s", r)
			}
			if !strings.Contains(e.fakeSecrets()[osKey(w.Account)], aliceToken) {
				t.Fatalf("the OS store has no entry for %s: %v", w.Account, e.fakeSecrets())
			}
			assertNoFile(t, w.tokenFile())

			r = w.credentialGet()
			if r.Code != 0 || !strings.Contains(r.Stdout, "password="+aliceToken+"\n") {
				t.Fatalf("credential get from the OS store:\n%s", r)
			}

			// Moving the account to a file deletes the OS entry.
			r = e.deskhatWith(runOpts{Dir: w.Dir, Env: storeEnv()}, "setup", "--gitlab", "-H", svc.URL, "--store", "file")
			if r.Code != 0 {
				t.Fatalf("setup --store file:\n%s", r)
			}
			if _, ok := e.fakeSecrets()[osKey(w.Account)]; ok {
				t.Errorf("the OS entry is still there after moving to a file")
			}
			if !strings.Contains(readFile(t, w.tokenFile()), aliceToken) {
				t.Errorf("the token file does not hold the token")
			}
			assertTokenNeverOnArgv(e, aliceToken)
		})
	}
}

func TestStoreOSMovesFileAccountWithoutLogin(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e) // file store
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no OS token store on " + runtime.GOOS)
	}

	// No token on stdin: the stored token moves, with no new login.
	r := e.deskhatWith(runOpts{Dir: w.Dir, Env: storeEnv()}, "setup", "--gitlab", "-H", w.svc.URL, "--store", "os")
	if r.Code != 0 {
		t.Fatalf("setup --store os on a file account:\n%s", r)
	}
	assertNoFile(t, w.tokenFile())
	if !strings.Contains(e.fakeSecrets()[osKey(w.Account)], aliceToken) {
		t.Fatalf("no OS entry after the move: %v", e.fakeSecrets())
	}
	if r := w.credentialGet(); !strings.Contains(r.Stdout, "password="+aliceToken+"\n") {
		t.Fatalf("credential get after the move:\n%s", r)
	}
	assertTokenNeverOnArgv(e, aliceToken)
}

func TestKeychainErrorsBecomeMessages(t *testing.T) {
	osStore(t, "darwin")
	cases := []struct {
		code int
		want string
	}{
		{36, "keychain is locked"},
		{37, "no default keychain"},
		{44, "deskhat setup"},
	}
	for _, c := range cases {
		t.Run(strings.Fields(c.want)[0], func(t *testing.T) {
			e := newEnv(t)
			svc := newFakeService(t)
			w, r := setupOS(t, e, svc)
			if r.Code != 0 {
				t.Fatalf("setup:\n%s", r)
			}
			e.writeScenario(scenario{"security": {{ArgsPrefix: []string{"find-generic-password"}, Stderr: "security: error\n", Exit: c.code}}})
			r = w.credentialGet()
			if !strings.Contains(r.Stdout, "quit=1") || strings.Contains(r.Stdout, "password=") {
				t.Fatalf("exit %d should make the helper answer quit=1:\n%s", c.code, r)
			}
			if !strings.Contains(strings.ToLower(r.Stderr), c.want) {
				t.Errorf("exit %d: stderr should say %q:\n%s", c.code, c.want, r.Stderr)
			}
		})
	}
}

func TestKeychainLockedAtSetupFailsWithoutFile(t *testing.T) {
	osStore(t, "darwin")
	e := newEnv(t)
	e.writeScenario(scenario{"security": {{ArgsPrefix: []string{"-i"}, Stderr: "security: SecKeychainItemCreateFromContent: User interaction is not allowed.\n", Exit: 36}}})
	w, r := setupOS(t, e, newFakeService(t))
	if r.Code == 0 || !strings.Contains(strings.ToLower(r.Stderr), "keychain is locked") {
		t.Fatalf("setup with a locked keychain should fail:\n%s", r)
	}
	assertNoFile(t, w.tokenFile())
	assertNoFile(t, filepath.Join(w.Dir, ".gitconfig"))
}

func TestStoreTimeoutKillsHangingTool(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no OS token store on " + runtime.GOOS)
	}
	e := newEnv(t)
	svc := newFakeService(t)
	w, r := setupOS(t, e, svc)
	if r.Code != 0 {
		t.Fatalf("setup:\n%s", r)
	}
	e.git(e.Home, "config", "--global", "deskhat.storeTimeout", "1s")
	tool, prefix := "security", []string{"find-generic-password"}
	if runtime.GOOS == "linux" {
		tool, prefix = "secret-tool", []string{"lookup"}
	}
	e.writeScenario(scenario{tool: {{ArgsPrefix: prefix, SleepMS: 20000}}})

	start := time.Now()
	r = w.credentialGet()
	if took := time.Since(start); took > 8*time.Second {
		t.Fatalf("credential get took %s; the hanging %s should be killed after 1s", took, tool)
	}
	if !strings.Contains(r.Stdout, "quit=1") || !strings.Contains(r.Stderr, "1s") {
		t.Fatalf("a timed-out store should answer quit=1 and say so:\n%s", r)
	}
}

// Linux: the Secret Service is unavailable, or locked.

func TestSecretServiceUnavailableFallsBackToFile(t *testing.T) {
	osStore(t, "linux")
	e := newEnv(t)
	e.writeScenario(scenario{"busctl": {{ArgsPrefix: []string{"--user", "--timeout=3", "list"}, Stdout: "org.freedesktop.DBus - - - - - -\n"}}})
	w, r := setupOS(t, e, newFakeService(t))
	if r.Code != 0 {
		t.Fatalf("setup with no Secret Service should fall back to a file:\n%s", r)
	}
	if !strings.Contains(readFile(t, w.tokenFile()), aliceToken) {
		t.Fatalf("no token file after the fallback")
	}
	if !strings.Contains(r.Stderr, "Secret Service") || !strings.Contains(r.Stderr, w.tokenFile()) {
		t.Errorf("the fallback should warn and name the file:\n%s", r.Stderr)
	}
	if r := w.credentialGet(); !strings.Contains(r.Stdout, "password="+aliceToken+"\n") {
		t.Fatalf("credential get from the fallback file:\n%s", r)
	}
}

func TestSecretServiceLockedWithoutDisplay(t *testing.T) {
	osStore(t, "linux")
	locked := scenario{"busctl": {{ArgsPrefix: []string{"--user", "--timeout=3", "get-property"}, Stdout: "b true\n"}}}

	t.Run("setup fails, no file", func(t *testing.T) {
		e := newEnv(t)
		e.writeScenario(locked)
		w, r := setupOS(t, e, newFakeService(t))
		if r.Code == 0 || !strings.Contains(strings.ToLower(r.Stderr), "locked") {
			t.Fatalf("setup with a locked Secret Service should fail:\n%s", r)
		}
		assertNoFile(t, w.tokenFile())
	})

	t.Run("lookup fails fast", func(t *testing.T) {
		e := newEnv(t)
		svc := newFakeService(t)
		w, r := setupOS(t, e, svc)
		if r.Code != 0 {
			t.Fatalf("setup:\n%s", r)
		}
		e.writeScenario(locked)
		before := len(e.callsNamed("secret-tool"))
		r = w.credentialGet()
		if !strings.Contains(r.Stdout, "quit=1") || !strings.Contains(strings.ToLower(r.Stderr), "unlock") {
			t.Fatalf("a locked store with no display should fail with an unlock hint:\n%s", r)
		}
		if after := len(e.callsNamed("secret-tool")); after != before {
			t.Errorf("secret-tool was called %d times on a locked store with no display", after-before)
		}
	})
}
