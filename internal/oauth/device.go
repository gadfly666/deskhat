// Package oauth runs OAuth 2.0 grants against a service host with
// deskhat's own (public, secret-less) client: the device authorization
// grant (RFC 8628) for login.
package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Errors that end a device-flow login.
var (
	ErrExpired = errors.New("the login code expired")
	ErrDenied  = errors.New("the login was denied")
)

var httpClient = &http.Client{Timeout: 30 * time.Second}

// DeviceCode is the answer to a device authorization request.
type DeviceCode struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                *int   `json:"interval"` // nil: the RFC's default of 5 s
}

// Token is what the token endpoint issues.
type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// tokenAnswer is a token endpoint answer: a token or an error code.
type tokenAnswer struct {
	Token
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	Interval         int    `json:"interval"` // with slow_down, a new interval
}

// RequestCode asks the host for a device code.
func RequestCode(ctx context.Context, codeURL, clientID, scope string) (DeviceCode, error) {
	var dc DeviceCode
	status, err := postForm(ctx, codeURL, url.Values{"client_id": {clientID}, "scope": {scope}}, &dc)
	if err != nil {
		return dc, err
	}
	if status != http.StatusOK || dc.DeviceCode == "" || dc.UserCode == "" || dc.VerificationURI == "" {
		return dc, fmt.Errorf("%s did not give a login code (HTTP %d); check the client ID", codeURL, status)
	}
	return dc, nil
}

// Poll asks the token endpoint until the user approves, denies, or the code
// expires, waiting the interval the host asks for. tick, when not nil, is
// called before each wait with the time left.
func Poll(ctx context.Context, tokenURL, clientID string, dc DeviceCode, tick func(left time.Duration)) (Token, error) {
	interval := 5 * time.Second
	if dc.Interval != nil {
		interval = time.Duration(*dc.Interval) * time.Second
	}
	expiresIn := dc.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 300
	}
	deadline := time.Now().Add(time.Duration(expiresIn) * time.Second)
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {dc.DeviceCode},
		"client_id":   {clientID},
	}
	for {
		var a tokenAnswer
		status, err := postForm(ctx, tokenURL, form, &a)
		if err != nil {
			return Token{}, err
		}
		switch a.Error {
		case "":
			if status != http.StatusOK || a.AccessToken == "" {
				return Token{}, fmt.Errorf("%s gave no token (HTTP %d)", tokenURL, status)
			}
			return a.Token, nil
		case "authorization_pending":
		case "slow_down":
			if a.Interval > 0 && time.Duration(a.Interval)*time.Second > interval {
				interval = time.Duration(a.Interval) * time.Second
			} else {
				interval += 5 * time.Second
			}
		case "expired_token":
			return Token{}, ErrExpired
		case "access_denied":
			return Token{}, ErrDenied
		default:
			msg := a.Error
			if a.ErrorDescription != "" {
				msg += ": " + a.ErrorDescription
			}
			return Token{}, fmt.Errorf("login failed: %s", msg)
		}

		left := time.Until(deadline)
		if left <= interval {
			return Token{}, ErrExpired
		}
		if tick != nil {
			tick(left)
		}
		select {
		case <-ctx.Done():
			return Token{}, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// postForm posts a form and decodes the JSON answer whatever the status:
// OAuth errors come as JSON with 400 (GitLab) or 200 (GitHub).
func postForm(ctx context.Context, endpoint string, form url.Values, v any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return resp.StatusCode, fmt.Errorf("POST %s: HTTP %d with no JSON answer", endpoint, resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// ErrInvalidGrant means the refresh token was refused: the login expired,
// was revoked, or the token was already used.
var ErrInvalidGrant = errors.New("invalid_grant")

// Refresh trades a refresh token for a new token set, as deskhat's public
// client (no client secret). Only ErrInvalidGrant means the login is gone;
// any other error (network, 5xx, invalid_client) says nothing about it.
func Refresh(ctx context.Context, tokenURL, clientID, refreshToken string) (Token, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	}
	var a tokenAnswer
	status, err := postForm(ctx, tokenURL, form, &a)
	if err != nil {
		return Token{}, err
	}
	switch {
	case a.Error == "invalid_grant":
		return Token{}, ErrInvalidGrant
	case a.Error != "":
		return Token{}, fmt.Errorf("%s refused the renewal: %s", tokenURL, a.Error)
	case status != http.StatusOK || a.AccessToken == "":
		return Token{}, fmt.Errorf("%s answered HTTP %d", tokenURL, status)
	}
	return a.Token, nil
}
