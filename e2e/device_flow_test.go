package e2e

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	clientID          = "fake-client-id"
	aliceOAuthToken   = "gloas-alice-oauth-token"
	aliceRefreshToken = "glrt-alice-refresh-token"
	bobOAuthToken     = "gho_bob_oauth_token"
)

// deviceSetup runs setup with no token on stdin, so it logs in with the
// device flow against svc, and returns the workspace folder and result.
func deviceSetup(e *testEnv, svc *fakeService, service string, env []string, extra ...string) (string, result) {
	e.t.Helper()
	dir := e.newWorkspaceDir("client")
	args := append([]string{"setup", "--" + service, "-H", svc.URL, "--client-id", clientID, "--store", "file"}, extra...)
	return dir, e.deskhatWith(runOpts{Dir: dir, Env: env}, args...)
}

// noBrowser is an environment in which deskhat must not open a browser.
var noBrowser = []string{"SSH_CONNECTION=10.0.0.1 50000 10.0.0.2 22"}

type storedSecret struct {
	Token        string    `json:"token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	ClientID     string    `json:"client_id"`
}

func readSecretFile(t *testing.T, path string) storedSecret {
	t.Helper()
	var s storedSecret
	if err := json.Unmarshal([]byte(readFile(t, path)), &s); err != nil {
		t.Fatalf("token file %s: %v", path, err)
	}
	return s
}

func assertNoCLICalls(t *testing.T, e *testEnv) {
	t.Helper()
	for _, c := range e.calls() {
		if c.Name == "gh" || c.Name == "glab" {
			t.Errorf("setup ran %s %q", c.Name, c.Args)
		}
	}
}

func TestGitlabDeviceFlowPendingSlowDownSuccess(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceOAuthToken, alice)
	d := &fakeDevice{ClientID: clientID, UserCode: "ABCD-1234", Steps: []string{"pending", "slow_down", "ok"},
		Token: aliceOAuthToken, RefreshToken: aliceRefreshToken, ExpiresIn: 7200}
	svc.setDevice(d)

	before := time.Now()
	dir, r := deviceSetup(e, svc, "gitlab", noBrowser)
	if r.Code != 0 {
		t.Fatalf("device-flow setup:\n%s", r)
	}
	if svc.pollCount() != 3 {
		t.Errorf("polled %d times, want 3 (pending, slow_down, ok)", svc.pollCount())
	}
	if !strings.Contains(r.Stderr, "ABCD-1234") || !strings.Contains(r.Stderr, svc.URL+"/device") {
		t.Errorf("the code and URL should be on stderr:\n%s", r.Stderr)
	}
	if got := d.Requests[0].Get("scope"); got != "api read_user write_repository" {
		t.Errorf("GitLab scopes = %q", got)
	}

	account := "gitlab:" + svc.hostPort() + ":alice"
	sec := readSecretFile(t, filepath.Join(e.Home, ".local/share/deskhat/tokens", account+".json"))
	if sec.Token != aliceOAuthToken || sec.RefreshToken != aliceRefreshToken || sec.ClientID != clientID {
		t.Errorf("stored secret = %+v", sec)
	}
	if lo, hi := before.Add(7200*time.Second), time.Now().Add(7200*time.Second); sec.ExpiresAt.Before(lo.Add(-time.Second)) || sec.ExpiresAt.After(hi.Add(time.Second)) {
		t.Errorf("expires_at = %s, want about two hours from now", sec.ExpiresAt)
	}
	if got := strings.TrimSpace(e.git(dir, "config", "--file", filepath.Join(dir, ".gitconfig"), "--get", "deskhat.gitlab.account")); got != "alice" {
		t.Errorf("workspace not written: deskhat.gitlab.account = %q", got)
	}
	assertNoCLICalls(t, e)
	assertTokenNeverOnArgv(e, aliceOAuthToken)
	assertTokenNeverOnArgv(e, aliceRefreshToken)
}

func TestGithubDeviceFlow(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(bobOAuthToken, bob)
	d := &fakeDevice{ClientID: clientID, UserCode: "WXYZ-9876", Steps: []string{"pending", "ok"}, Token: bobOAuthToken}
	svc.setDevice(d)

	_, r := deviceSetup(e, svc, "github", nil)
	if r.Code != 0 {
		t.Fatalf("GitHub device-flow setup:\n%s", r)
	}
	if got := d.Requests[0].Get("scope"); got != "repo read:org gist workflow" {
		t.Errorf("GitHub scopes = %q", got)
	}
	sec := readSecretFile(t, filepath.Join(e.Home, ".local/share/deskhat/tokens", "github:"+svc.hostPort()+":bob.json"))
	if sec.Token != bobOAuthToken || sec.RefreshToken != "" || !sec.ExpiresAt.IsZero() {
		t.Errorf("a non-expiring GitHub token should be stored alone: %+v", sec)
	}
	if runtime.GOOS == "darwin" {
		copies := e.callsNamed("pbcopy")
		if len(copies) != 1 || copies[0].Stdin != "WXYZ-9876" {
			t.Errorf("on macOS the GitHub code should be copied with pbcopy: %+v", copies)
		}
		opens := e.callsNamed("open")
		if len(opens) != 1 || opens[0].Args[len(opens[0].Args)-1] != svc.URL+"/device" {
			t.Errorf("GitHub should open the verification URL: %+v", opens)
		}
	}
	assertNoCLICalls(t, e)
}

func TestDeviceFlowExpiredAndDenied(t *testing.T) {
	for _, c := range []struct{ step, want string }{{"expired", "expired"}, {"denied", "denied"}} {
		t.Run(c.step, func(t *testing.T) {
			e := newEnv(t)
			svc := newFakeService(t)
			svc.setDevice(&fakeDevice{ClientID: clientID, UserCode: "EEEE-0000", Steps: []string{"pending", c.step}})
			dir, r := deviceSetup(e, svc, "gitlab", noBrowser)
			if r.Code == 0 || !strings.Contains(r.Stderr, c.want) || !strings.Contains(r.Stderr, "deskhat setup") {
				t.Fatalf("a %s code should fail and say to re-run deskhat setup:\n%s", c.step, r)
			}
			assertNoFile(t, filepath.Join(dir, ".gitconfig"))
		})
	}
}

func TestBrowserOpening(t *testing.T) {
	cases := []struct {
		name     string
		goos     string
		env      []string
		extra    []string
		wantOpen []string // the opener's argv, or nil for no opener call
	}{
		{"ssh on macOS", "darwin", noBrowser, nil, nil},
		{"ssh on Linux", "linux", append([]string{"DISPLAY=:0"}, noBrowser...), nil, nil},
		{"Linux without display", "linux", nil, nil, nil},
		{"macOS", "darwin", nil, nil, []string{"open", "URL"}},
		{"macOS with -b", "darwin", nil, []string{"-b", "Firefox"}, []string{"open", "-a", "Firefox", "URL"}},
		{"Linux with display", "linux", []string{"DISPLAY=:0"}, nil, []string{"xdg-open", "URL"}},
		{"Linux with Wayland", "linux", []string{"WAYLAND_DISPLAY=wayland-0"}, nil, []string{"xdg-open", "URL"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			osStore(t, c.goos)
			e := newEnv(t)
			svc := newFakeService(t)
			svc.addToken(aliceOAuthToken, alice)
			svc.setDevice(&fakeDevice{ClientID: clientID, UserCode: "OPEN-1111", Steps: []string{"ok"}, Token: aliceOAuthToken, ExpiresIn: 7200})
			_, r := deviceSetup(e, svc, "gitlab", c.env, c.extra...)
			if r.Code != 0 {
				t.Fatalf("setup:\n%s", r)
			}
			var opened []call
			for _, call := range e.calls() {
				if call.Name == "open" || call.Name == "xdg-open" {
					opened = append(opened, call)
				}
			}
			if c.wantOpen == nil {
				if len(opened) != 0 {
					t.Fatalf("a browser opener was called: %+v", opened)
				}
				if !strings.Contains(r.Stderr, "OPEN-1111") {
					t.Errorf("with no browser, the code must still be printed:\n%s", r.Stderr)
				}
				return
			}
			// GitLab opens the URL with the code filled in.
			want := append([]string(nil), c.wantOpen...)
			want[len(want)-1] = svc.URL + "/device?user_code=OPEN-1111"
			if len(opened) != 1 || opened[0].Name != want[0] || strings.Join(opened[0].Args, " ") != strings.Join(want[1:], " ") {
				t.Fatalf("opener calls = %+v, want %q", opened, want)
			}
		})
	}
}

func TestSetupWithWorkingTokenSkipsLogin(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceOAuthToken, alice)
	d := &fakeDevice{ClientID: clientID, UserCode: "ONCE-0001", Steps: []string{"ok"}, Token: aliceOAuthToken, ExpiresIn: 7200}
	svc.setDevice(d)
	dir, r := deviceSetup(e, svc, "gitlab", noBrowser)
	if r.Code != 0 {
		t.Fatalf("first setup:\n%s", r)
	}

	r = e.deskhatWith(runOpts{Dir: dir, Env: noBrowser}, "setup", "--gitlab", "-H", svc.URL, "--client-id", clientID)
	if r.Code != 0 {
		t.Fatalf("re-running setup:\n%s", r)
	}
	if len(d.Requests) != 1 {
		t.Errorf("re-running setup with a working token started a new login (%d device-code requests)", len(d.Requests))
	}
	if strings.Contains(r.Stderr, "ONCE-0001") {
		t.Errorf("re-run showed a login code:\n%s", r.Stderr)
	}
}

func TestSetupLogsInAgainWhenStoredTokenFails(t *testing.T) {
	e := newEnv(t)
	w := setupGitlab(t, e) // token on stdin, file store
	svc := w.svc
	svc.addToken(aliceOAuthToken, alice)
	svc.mu.Lock()
	delete(svc.tokens, aliceToken) // the stored token stops working
	svc.mu.Unlock()
	d := &fakeDevice{ClientID: clientID, UserCode: "AGAIN-002", Steps: []string{"ok"}, Token: aliceOAuthToken, ExpiresIn: 7200}
	svc.setDevice(d)

	r := e.deskhatWith(runOpts{Dir: w.Dir, Env: noBrowser}, "setup", "--gitlab", "-H", svc.URL, "--client-id", clientID)
	if r.Code != 0 || len(d.Requests) != 1 {
		t.Fatalf("setup with a failing stored token should log in again:\n%s", r)
	}
	if got := readSecretFile(t, w.tokenFile()); got.Token != aliceOAuthToken {
		t.Errorf("stored token = %q, want the new login's", got.Token)
	}
}

func TestDeviceFlowNeedsClientIDOffDefaultHosts(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	dir := e.newWorkspaceDir("client")
	for _, service := range []string{"gitlab", "github"} {
		r := e.deskhatWith(runOpts{Dir: dir}, "setup", "--"+service, "-H", svc.URL)
		if r.Code == 0 || !strings.Contains(r.Stderr, "--client-id") || !strings.Contains(r.Stderr, "--token-stdin") {
			t.Errorf("%s device flow on a self-hosted host without --client-id:\n%s", service, r)
		}
	}
}
