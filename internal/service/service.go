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
	"slices"
	"strings"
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
	// BuiltinClientID is the public client ID that the service's CLI has
	// built in for its default host, which deskhat logs in with too; empty
	// for every other host, which needs the user's own OAuth app.
	BuiltinClientID(base account.Base) string
	// CLI describes the service's command-line tool, for its shim.
	CLI() CLI
	// HostEnv is the variable and value that point the CLI at a host other
	// than the default one, so a command run outside a repo can't send the
	// token to the default host; empty for the default host.
	HostEnv(base account.Base) (key, value string)
	// RevokeURL is the page where the user revokes deskhat's access: the
	// authorized applications for a browser login, else the access tokens.
	RevokeURL(base account.Base, browserLogin bool) string
}

// CLI is a service's command-line tool.
type CLI struct {
	Name string // the command, such as glab
	// OAuthEnv is set to "true" for tokens from a browser login, so the CLI
	// sends them as OAuth tokens; empty when the CLI needs no such flag.
	OAuthEnv string
	// MinOAuthVersion is the oldest CLI release that works with tokens from
	// a browser login; empty for any.
	MinOAuthVersion string
}

// DeviceFlow is how a service runs the OAuth device flow on one host.
type DeviceFlow struct {
	CodeURL  string // device authorization endpoint
	TokenURL string // token endpoint
	Scope    string
	// RegisterApp is the steps to register the user's own OAuth app on the
	// host, whose client ID deskhat then logs in with.
	RegisterApp []string
	// ClientIDName is what the host's pages call the client ID.
	ClientIDName string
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

// ByCLI returns the adapter whose command-line tool is named cli.
func ByCLI(cli string) (Adapter, bool) {
	for _, a := range adapters {
		if a.CLI().Name == cli {
			return a, true
		}
	}
	return nil, false
}

// All returns every adapter, ordered by CLI name.
func All() []Adapter {
	out := make([]Adapter, 0, len(adapters))
	for _, a := range adapters {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Adapter) int { return strings.Compare(a.CLI().Name, b.CLI().Name) })
	return out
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
