package service

import (
	"context"
	"fmt"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/ui"
)

type github struct{}

func (github) Name() string        { return "github" }
func (github) DefaultHost() string { return "github.com" }

// CredentialUsername: GitHub accepts any username with a token;
// x-access-token is the conventional one.
func (github) CredentialUsername() string { return "x-access-token" }

// TokenEnv: gh reads GH_TOKEN for github.com and GH_ENTERPRISE_TOKEN for
// every other host.
func (github) TokenEnv(base account.Base) string {
	if base.Host == "github.com" {
		return "GH_TOKEN"
	}
	return "GH_ENTERPRISE_TOKEN"
}

func (github) CLI() CLI { return CLI{Name: "gh"} }

// RevokeURL: OAuth apps are under settings/applications; classic and
// fine-grained tokens are both reached from settings/tokens.
func (github) RevokeURL(base account.Base, browserLogin bool) string {
	if browserLogin {
		return base.URL() + "/settings/applications"
	}
	return base.URL() + "/settings/tokens"
}

func (g github) HostEnv(base account.Base) (string, string) {
	if base.Host == g.DefaultHost() {
		return "", ""
	}
	return "GH_HOST", base.Host
}

// BuiltinClientID is gh's own OAuth app, from cli/cli
// internal/authflow/flow.go. It is public, and the device flow needs no secret.
func (g github) BuiltinClientID(base account.Base) string {
	if base.Host == g.DefaultHost() {
		return "178c6fc778ccc68e1d6a"
	}
	return ""
}

// DeviceFlow: no offline_access, so github.com tokens don't expire.
func (github) DeviceFlow(base account.Base) DeviceFlow {
	return DeviceFlow{
		CodeURL:  base.URL() + "/login/device/code",
		TokenURL: base.URL() + "/login/oauth/access_token",
		Scope:    "repo read:org gist workflow",
		CopyCode: true,
		RegisterApp: []string{
			"Register an OAuth app at:\n" + ui.Code(base.URL()+"/settings/applications/new"),
			"Use any homepage and callback URLs, such as http://localhost",
			"Tick " + ui.Bold("Enable Device Flow"),
		},
		ClientIDName: "Client ID",
	}
}

// apiURL is https://api.github.com for github.com and <base>/api/v3 for
// GitHub Enterprise hosts.
func apiURL(base account.Base) string {
	if base.Host == "github.com" {
		return "https://api.github.com"
	}
	return base.URL() + "/api/v3"
}

func (github) WhoAmI(ctx context.Context, base account.Base, token string) (User, error) {
	var u struct {
		ID    int64   `json:"id"`
		Login string  `json:"login"`
		Name  *string `json:"name"`
		Email *string `json:"email"` // null when the user keeps it private
	}
	if err := getJSON(ctx, apiURL(base)+"/user", token, &u); err != nil {
		return User{}, err
	}
	if u.Login == "" || u.ID == 0 {
		return User{}, fmt.Errorf("%s did not say which user the token belongs to", base.Host)
	}
	user := User{
		Username:      u.Login,
		Name:          u.Login,
		FallbackEmail: fmt.Sprintf("%d+%s@users.noreply.%s", u.ID, u.Login, base.SSHHost()),
	}
	if u.Name != nil && *u.Name != "" {
		user.Name = *u.Name
	}
	if u.Email != nil {
		user.Email = *u.Email
	}
	return user, nil
}
