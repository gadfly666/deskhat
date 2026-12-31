package e2e

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// rememberedClientID is the client ID the global git config holds for a
// host's base URL, or "" when it holds none.
func (e *testEnv) rememberedClientID(baseURL string) string {
	e.t.Helper()
	r := e.run(runOpts{}, "git", "config", "--global", "--get", "deskhat."+baseURL+".clientId")
	return strings.TrimSpace(r.Stdout)
}

func TestClientIDIsRememberedPerHost(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceOAuthToken, alice)
	svc.setDevice(&fakeDevice{ClientID: clientID, UserCode: "FRST-0001", Steps: []string{"ok"}, Token: aliceOAuthToken, ExpiresIn: 7200})
	if _, r := deviceSetup(e, svc, "gitlab", noBrowser); r.Code != 0 {
		t.Fatalf("first setup:\n%s", r)
	}
	if got := e.rememberedClientID(svc.URL); got != clientID {
		t.Fatalf("remembered client ID for %s = %q, want %q", svc.URL, got, clientID)
	}

	// A second workspace on the same host needs no --client-id.
	svc.setDevice(&fakeDevice{ClientID: clientID, UserCode: "SCND-0002", Steps: []string{"ok"}, Token: aliceOAuthToken, ExpiresIn: 7200})
	dir := e.newWorkspaceDir("second")
	r := e.deskhatWith(runOpts{Dir: dir, Env: noBrowser}, "setup", "--gitlab", "-H", svc.URL, "--store", "file")
	if r.Code != 0 || !strings.Contains(r.Stderr, "SCND-0002") {
		t.Fatalf("second workspace should log in with the remembered client ID:\n%s", r)
	}
}

func TestNewClientIDReplacesTheRememberedOne(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.addToken(aliceOAuthToken, alice)
	e.git(e.Home, "config", "--global", "deskhat."+svc.URL+".clientId", "old-client-id")
	svc.setDevice(&fakeDevice{ClientID: clientID, UserCode: "NEWW-0001", Steps: []string{"ok"}, Token: aliceOAuthToken, ExpiresIn: 7200})
	if _, r := deviceSetup(e, svc, "gitlab", noBrowser); r.Code != 0 {
		t.Fatalf("setup with a new --client-id:\n%s", r)
	}
	if got := e.rememberedClientID(svc.URL); got != clientID {
		t.Errorf("remembered client ID = %q, want the new %q", got, clientID)
	}
}

func TestFailedLoginRemembersNoClientID(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	svc.setDevice(&fakeDevice{ClientID: clientID, UserCode: "DENY-0001", Steps: []string{"denied"}})
	if _, r := deviceSetup(e, svc, "gitlab", noBrowser); r.Code == 0 {
		t.Fatalf("a denied login should fail:\n%s", r)
	}
	if got := e.rememberedClientID(svc.URL); got != "" {
		t.Errorf("a denied login remembered client ID %q", got)
	}
}

// The default hosts log in with the client ID built into deskhat. A proxy
// that refuses every connection stands in for them: it shows that setup went
// ahead to the login, without reaching the real hosts.
func TestDefaultHostsNeedNoClientID(t *testing.T) {
	for service, host := range map[string]string{"gitlab": "gitlab.com", "github": "github.com"} {
		t.Run(host, func(t *testing.T) {
			var mu sync.Mutex
			var connects []string
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				connects = append(connects, r.Method+" "+r.Host)
				w.WriteHeader(http.StatusBadGateway)
			}))
			defer proxy.Close()

			e := newEnv(t)
			dir := e.newWorkspaceDir("client")
			r := e.deskhatWith(runOpts{Dir: dir, Env: []string{"HTTPS_PROXY=" + proxy.URL}}, "setup", "--"+service)
			if r.Code == 0 || strings.Contains(r.Stderr, "needs your own OAuth app") {
				t.Errorf("setup should get as far as the login request:\n%s", r)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(connects) != 1 || connects[0] != "CONNECT "+host+":443" {
				t.Errorf("setup connected to %q, want %s once", connects, host)
			}
			if id := e.rememberedClientID("https://" + host); id != "" {
				t.Errorf("the built-in client ID was saved: %q", id)
			}
		})
	}
}

func TestNoClientIDExplainsHowToRegisterAnApp(t *testing.T) {
	e := newEnv(t)
	svc := newFakeService(t)
	cases := []struct{ service, host, page string }{
		{"gitlab", svc.URL, svc.URL + "/-/user_settings/applications"},
		{"github", svc.URL, svc.URL + "/settings/applications/new"},
		{"gitlab", "gitlab.example.com", "https://gitlab.example.com/-/user_settings/applications"},
		{"github", "github.example.com", "https://github.example.com/settings/applications/new"},
	}
	for _, c := range cases {
		dir := e.newWorkspaceDir(c.service + "-" + strings.NewReplacer(":", "-", "/", "-").Replace(c.host))
		r := e.deskhatWith(runOpts{Dir: dir}, "setup", "--"+c.service, "-H", c.host)
		for _, want := range []string{c.page, "--client-id", "--token-stdin"} {
			if r.Code == 0 || !strings.Contains(r.Stderr, want) {
				t.Errorf("%s on %s without a client ID should fail and mention %q:\n%s", c.service, c.host, want, r)
			}
		}
	}
	if reqs := svc.requestLog(); len(reqs) != 0 {
		t.Errorf("setup without a client ID made requests: %q", reqs)
	}
}
