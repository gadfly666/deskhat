// Package tokenstore keeps each account's secrets. Every backend stores one
// entry per account holding one Secret, so a renewal replaces the token,
// refresh token and expiry in one write.
package tokenstore

import (
	"errors"
	"strings"
	"time"
)

// Secret is the value stored for one account.
type Secret struct {
	Token        string    `json:"token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitzero"`
	ClientID     string    `json:"client_id,omitempty"` // OAuth client the token was issued to
}

// Store gets, sets and deletes the secret of an account, named
// <service>:<host>:<username>.
type Store interface {
	Get(account string) (Secret, error)
	Set(account string, s Secret) error
	Delete(account string) error
}

// ErrNotFound means the store holds no entry for the account.
var ErrNotFound = errors.New("no token stored")

// shellQuote quotes s for a POSIX shell, for fix-it commands in messages.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
