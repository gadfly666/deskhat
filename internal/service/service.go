// Package service holds one adapter per supported service: everything
// specific to GitLab or GitHub sits behind the Adapter interface, so the
// core logic is shared.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gadfly666/deskhat/internal/account"
)

// User is who a token belongs to, as the service's API reports it.
type User struct {
	Username string
	Name     string // display name, for user.name
	Email    string // commit email, for user.email; may be empty
	// FallbackEmail is an address commits can use when Email is empty,
	// such as GitHub's noreply address; empty when the service has none.
	FallbackEmail string
}

// Adapter describes one service.
type Adapter interface {
	// Name is the service's name in account names and config keys.
	Name() string
	// DefaultHost is the host used when setup gets no -H.
	DefaultHost() string
	// CredentialUsername is the username git sends alongside the token.
	CredentialUsername() string
	// WhoAmI asks the host's API who the token belongs to.
	WhoAmI(ctx context.Context, base account.Base, token string) (User, error)
	// TokenEnv is the environment variable the service's CLI reads its
	// token from, for a host.
	TokenEnv(base account.Base) string
	// DeviceFlow describes the service's OAuth device-flow login on a host.
	DeviceFlow(base account.Base) DeviceFlow
}

// DeviceFlow is how a service runs the OAuth device flow on one host.
type DeviceFlow struct {
	CodeURL  string // device authorization endpoint
	TokenURL string // token endpoint
	Scope    string
	// BuiltinClientID is deskhat's own OAuth app on the service's default
	// host; empty on other hosts, or until the app is registered.
	BuiltinClientID string
	// OpenCompleteURI opens verification_uri_complete, which has the code
	// filled in, instead of verification_uri.
	OpenCompleteURI bool
	// CopyCode copies the code to the clipboard (macOS), for services
	// whose page asks for it.
	CopyCode bool
}

// ErrTokenRejected means the host refused the token.
var ErrTokenRejected = errors.New("the token was rejected")

var adapters = map[string]Adapter{
	"gitlab": gitlab{},
	"github": github{},
}

// Lookup returns the adapter for a service name.
func Lookup(name string) (Adapter, bool) {
	a, ok := adapters[name]
	return a, ok
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

// getJSON sends an authenticated GET and decodes a JSON answer into v.
func getJSON(ctx context.Context, url, token string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrTokenRejected
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("GET %s: bad JSON answer: %w", url, err)
	}
	return nil
}
