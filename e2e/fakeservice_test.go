package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeUser is an account on the fake service.
type fakeUser struct {
	Username    string
	Name        string
	Email       string // GitLab's email
	CommitEmail string // GitLab's commit_email
}

// fakeService is a loopback HTTP server standing in for a service host. It
// answers GitLab's who-am-I (/api/v4/user) for the tokens it knows. Later
// tickets add the device-flow, token and GitHub endpoints.
type fakeService struct {
	*httptest.Server
	mu     sync.Mutex
	tokens map[string]fakeUser
}

func newFakeService(t *testing.T) *fakeService {
	t.Helper()
	s := &fakeService{tokens: map[string]fakeUser{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/user", s.gitlabUser)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// addToken makes token valid for user.
func (s *fakeService) addToken(token string, u fakeUser) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[token] = u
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
