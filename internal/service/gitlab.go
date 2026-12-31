package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/ui"
)

type gitlab struct{}

func (gitlab) Name() string        { return "gitlab" }
func (gitlab) DefaultHost() string { return "gitlab.com" }

// CredentialUsername: GitLab accepts any username with a token; oauth2 is
// its documented convention.
func (gitlab) CredentialUsername() string { return "oauth2" }

func (gitlab) TokenEnv(account.Base) string { return "GITLAB_TOKEN" }

// CLI: glab sends GITLAB_TOKEN as a personal access token unless
// GLAB_IS_OAUTH2 is set, which glab honours from 1.111.
func (gitlab) CLI() CLI {
	return CLI{Name: "glab", OAuthEnv: "GLAB_IS_OAUTH2", MinOAuthVersion: "1.111.0"}
}

func (gitlab) RevokeURL(base account.Base, browserLogin bool) string {
	if browserLogin {
		return base.URL() + "/-/user_settings/applications"
	}
	return base.URL() + "/-/user_settings/personal_access_tokens"
}

func (g gitlab) HostEnv(base account.Base) (string, string) {
	if base.Host == g.DefaultHost() {
		return "", ""
	}
	return "GITLAB_HOST", base.URL()
}

// BuiltinClientID is glab's own OAuth app, from gitlab-org/cli
// internal/glinstance/host.go. It is public and has no secret.
func (g gitlab) BuiltinClientID(base account.Base) string {
	if base.Host == g.DefaultHost() {
		return "41d48f9422ebd655dd9cf2947d6979681dfaddc6d0c56f7628f6ada59559af1e"
	}
	return ""
}

func (gitlab) DeviceFlow(base account.Base) DeviceFlow {
	const scope = "api read_user write_repository"
	return DeviceFlow{
		CodeURL:         base.URL() + "/oauth/authorize_device",
		TokenURL:        base.URL() + "/oauth/token",
		Scope:           scope,
		OpenCompleteURI: true,
		RegisterApp: []string{
			"Add an application at:\n" + ui.Code(base.URL()+"/-/user_settings/applications"),
			"Untick " + ui.Bold("Confidential") + ", and tick these scopes:\n" + ui.Bold(strings.ReplaceAll(scope, " ", ", ")),
			"Use any redirect URI, such as http://localhost",
		},
		ClientIDName: "Application ID",
	}
}

func (gitlab) WhoAmI(ctx context.Context, base account.Base, token string) (User, error) {
	var u struct {
		Username    string `json:"username"`
		Name        string `json:"name"`
		Email       string `json:"email"`
		CommitEmail string `json:"commit_email"`
		PublicEmail string `json:"public_email"`
	}
	if err := getJSON(ctx, base.URL()+"/api/v4/user", token, &u); err != nil {
		return User{}, err
	}
	if u.Username == "" {
		return User{}, fmt.Errorf("%s did not say which user the token belongs to", base.Host)
	}
	email := u.CommitEmail
	for _, e := range []string{u.Email, u.PublicEmail} {
		if email == "" {
			email = e
		}
	}
	name := u.Name
	if name == "" {
		name = u.Username
	}
	return User{Username: u.Username, Name: name, Email: email}, nil
}
