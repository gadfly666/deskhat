package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeUser is an account on the fake service.
type fakeUser struct {
	ID          int
	Username    string
	Name        string
	Email       string // GitLab's email
	CommitEmail string // GitLab's commit_email
}

// fakeService is a loopback HTTP server standing in for a service host. It
// answers GitLab's who-am-I (/api/v4/user) for the tokens it knows, and
// serves bare git repos over smart HTTP (git http-backend behind CGI) to
// clients sending the git token as their Basic-auth password. Later tickets
// add the device-flow, token and GitHub endpoints.
type fakeService struct {
	*httptest.Server
	t        *testing.T
	gitRoot  string // folder holding the bare repos
	mu       sync.Mutex
	tokens   map[string]fakeUser
	gitToken string   // the only token the git server accepts
	requests []string // "METHOD /path" of every request, in order
	device   *fakeDevice
	polls    int // device-flow token requests so far
	refresh  fakeRefresh
}

// fakeRefresh is the refresh-token grant's state. Refresh tokens are single
// use: a reused or unknown one gets invalid_grant, so a renewal race shows.
type fakeRefresh struct {
	ClientID string
	User     fakeUser
	Live     map[string]bool // refresh tokens that may still be used
	Mode     string          // "" answers; "500" fails with HTTP 500
	Attempts int             // refresh-token grant requests
	Issued   int             // tokens issued by refresh
}

// fakeDevice scripts one device-flow login. Each poll of the token endpoint
// takes the next step: "pending", "slow_down", "expired", "denied" or "ok".
// "ok" issues Token (which addToken must know) with RefreshToken and
// ExpiresIn.
type fakeDevice struct {
	ClientID     string
	UserCode     string
	Steps        []string
	Token        string
	RefreshToken string
	ExpiresIn    int
	// Requests holds the form of every device-code request.
	Requests []url.Values
}

func newFakeService(t *testing.T) *fakeService {
	t.Helper()
	s := &fakeService{t: t, gitRoot: t.TempDir(), tokens: map[string]fakeUser{}}
	gitHome := t.TempDir()
	backend := &cgi.Handler{
		Path: filepath.Join(gitExecPath(t), "git-http-backend"),
		Env: []string{
			"GIT_PROJECT_ROOT=" + s.gitRoot,
			"GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1",
			"HOME=" + gitHome,
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/user", s.gitlabUser)
	mux.HandleFunc("GET /api/v3/user", s.githubUser)
	mux.HandleFunc("POST /oauth/authorize_device", s.deviceCode)    // GitLab
	mux.HandleFunc("POST /login/device/code", s.deviceCode)         // GitHub
	mux.HandleFunc("POST /oauth/token", s.deviceToken)              // GitLab
	mux.HandleFunc("POST /login/oauth/access_token", s.deviceToken) // GitHub
	mux.Handle("/", s.requireGitToken(backend))
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// requireGitToken lets a git request through only with the git token as the
// Basic-auth password, and asks for credentials otherwise.
func (s *fakeService) requireGitToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, password, ok := r.BasicAuth()
		s.mu.Lock()
		want := s.gitToken
		s.mu.Unlock()
		if !ok || want == "" || password != want {
			w.Header().Set("WWW-Authenticate", `Basic realm="fake git"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// setGitToken sets the one token the git server accepts.
func (s *fakeService) setGitToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gitToken = token
}

// addRepo creates a bare repo at <path>.git (e.g. "group/repo") holding one
// commit with a README, and returns the repo's HTTP clone URL.
func (s *fakeService) addRepo(path string) string {
	s.t.Helper()
	bare := filepath.Join(s.gitRoot, path+".git")
	src := filepath.Join(s.t.TempDir(), "src")
	gitHome := s.t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "--bare", bare},
		{"init", "-q", "-b", "main", src},
		{"-C", src, "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", src, "push", "-q", bare, "main"},
		{"-C", bare, "symbolic-ref", "HEAD", "refs/heads/main"},
	} {
		cmd := exec.Command(filepath.Join(gitBinDir, "git"), args...)
		cmd.Env = []string{
			"HOME=" + gitHome, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			s.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	return s.URL + "/" + path + ".git"
}

var (
	gitExecPathOnce sync.Once
	gitExecPathDir  string
)

// gitExecPath is real git's helper folder, which holds git-http-backend.
func gitExecPath(t *testing.T) string {
	t.Helper()
	gitExecPathOnce.Do(func() {
		cmd := exec.Command(filepath.Join(gitBinDir, "git"), "--exec-path")
		cmd.Env = []string{"HOME=" + os.TempDir()}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git --exec-path: %v", err)
		}
		gitExecPathDir = strings.TrimSpace(string(out))
	})
	if gitExecPathDir == "" {
		t.Fatal("git --exec-path gave nothing")
	}
	return gitExecPathDir
}

// addToken makes token valid for user.
func (s *fakeService) addToken(token string, u fakeUser) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[token] = u
}

// removeToken makes the host reject a token, as after a revoke.
func (s *fakeService) removeToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, token)
}

// requestLog returns "METHOD /path" for every request so far.
func (s *fakeService) requestLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// hostPort is the server's host as git and deskhat name it: 127.0.0.1:<port>.
func (s *fakeService) hostPort() string {
	return strings.TrimPrefix(s.URL, "http://")
}

func (s *fakeService) bearer(r *http.Request) (fakeUser, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		token = r.Header.Get("PRIVATE-TOKEN")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.tokens[token]
	return u, ok && token != ""
}

func (s *fakeService) gitlabUser(w http.ResponseWriter, r *http.Request) {
	u, ok := s.bearer(r)
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"401 Unauthorized"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"id":           1,
		"username":     u.Username,
		"name":         u.Name,
		"email":        u.Email,
		"commit_email": u.CommitEmail,
	})
}

// githubUser answers GitHub's GET /user. A user with no public email gets
// "email": null, as GitHub sends it.
func (s *fakeService) githubUser(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		token, ok = strings.CutPrefix(r.Header.Get("Authorization"), "token ")
	}
	s.mu.Lock()
	u, known := s.tokens[token]
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if !ok || !known {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"Bad credentials"}`))
		return
	}
	var email any
	if u.Email != "" {
		email = u.Email
	}
	json.NewEncoder(w).Encode(map[string]any{
		"id":    u.ID,
		"login": u.Username,
		"name":  u.Name,
		"email": email,
	})
}

// setDevice scripts the next device-flow login.
func (s *fakeService) setDevice(d *fakeDevice) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.device = d
	s.polls = 0
}

func (s *fakeService) pollCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.polls
}

func (s *fakeService) deviceCode(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	s.mu.Lock()
	d := s.device
	if d != nil {
		d.Requests = append(d.Requests, r.PostForm)
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if d == nil || r.PostForm.Get("client_id") != d.ClientID {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	verify := s.URL + "/device"
	json.NewEncoder(w).Encode(map[string]any{
		"device_code":               "dev-" + d.UserCode,
		"user_code":                 d.UserCode,
		"verification_uri":          verify,
		"verification_uri_complete": verify + "?user_code=" + d.UserCode,
		"expires_in":                300,
		"interval":                  0, // poll at once: keeps the tests fast
	})
}

// deviceToken answers the device-code grant as GitLab does: errors with
// status 400. (GitHub sends them with 200; deskhat reads the body either way.)
// allowRefresh makes refreshToken usable once, for user, by clientID.
func (s *fakeService) allowRefresh(clientID, refreshToken string, u fakeUser) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh.ClientID, s.refresh.User = clientID, u
	if s.refresh.Live == nil {
		s.refresh.Live = map[string]bool{}
	}
	s.refresh.Live[refreshToken] = true
}

// revokeRefresh makes every refresh token fail with invalid_grant.
func (s *fakeService) revokeRefresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh.Live = map[string]bool{}
}

func (s *fakeService) setRefreshMode(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh.Mode = mode
}

func (s *fakeService) refreshCounts() (attempts, issued int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refresh.Attempts, s.refresh.Issued
}

func (s *fakeService) refreshGrant(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh.Attempts++
	w.Header().Set("Content-Type", "application/json")
	if s.refresh.Mode == "500" {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"message":"500 Internal Server Error"}`))
		return
	}
	if r.PostForm.Get("client_id") != s.refresh.ClientID || r.PostForm.Get("client_secret") != "" {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	old := r.PostForm.Get("refresh_token")
	if !s.refresh.Live[old] {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant","error_description":"The provided authorization grant is invalid, expired, revoked, or was issued to another client."}`))
		return
	}
	delete(s.refresh.Live, old)
	s.refresh.Issued++
	n := s.refresh.Issued
	token, refresh := fmt.Sprintf("renewed-token-%d", n), fmt.Sprintf("renewed-refresh-%d", n)
	s.tokens[token] = s.refresh.User
	s.refresh.Live[refresh] = true
	json.NewEncoder(w).Encode(map[string]any{
		"access_token": token, "refresh_token": refresh, "token_type": "Bearer", "expires_in": 7200,
	})
}

func (s *fakeService) deviceToken(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	if r.PostForm.Get("grant_type") == "refresh_token" {
		s.refreshGrant(w, r)
		return
	}
	s.mu.Lock()
	d := s.device
	step := "unexpected"
	if d != nil && r.PostForm.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" &&
		r.PostForm.Get("client_id") == d.ClientID && r.PostForm.Get("device_code") == "dev-"+d.UserCode {
		if s.polls < len(d.Steps) {
			step = d.Steps[s.polls]
		}
		s.polls++
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	fail := func(code string, extra map[string]any) {
		body := map[string]any{"error": code}
		for k, v := range extra {
			body[k] = v
		}
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(body)
	}
	switch step {
	case "pending":
		fail("authorization_pending", nil)
	case "slow_down":
		fail("slow_down", map[string]any{"interval": 1})
	case "expired":
		fail("expired_token", nil)
	case "denied":
		fail("access_denied", nil)
	case "ok":
		body := map[string]any{"access_token": d.Token, "token_type": "Bearer", "scope": r.PostForm.Get("scope")}
		if d.RefreshToken != "" {
			body["refresh_token"] = d.RefreshToken
		}
		if d.ExpiresIn > 0 {
			body["expires_in"] = d.ExpiresIn
		}
		json.NewEncoder(w).Encode(body)
	default:
		fail("invalid_grant", nil)
	}
}
