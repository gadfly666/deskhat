// Package tokenstore keeps each account's secrets. Every backend stores one
// entry per account holding one Secret, so a renewal replaces the token,
// refresh token and expiry in one write.
package tokenstore

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/gadfly666/deskhat/internal/ui"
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

// Errors a store reports. Each comes wrapped in a message that says what
// to do about it.
var (
	// ErrNotFound means the store holds no entry for the account.
	ErrNotFound = errors.New("no token stored")
	// ErrUnavailable means there is no OS secret store to use (Linux).
	ErrUnavailable = errors.New("the OS secret store is unavailable")
	// ErrLocked means the OS secret store exists but is locked.
	ErrLocked = errors.New("the OS secret store is locked")
	// ErrTimeout means a store tool did not answer in time and was killed.
	ErrTimeout = errors.New("the token store did not answer in time")
)

// reasonError is one of the errors above with a message for the user.
type reasonError struct {
	err error
	msg string
}

func (e *reasonError) Error() string { return e.msg }
func (e *reasonError) Unwrap() error { return e.err }

// fixable is because with the way to fix it on lines of its own. text is the
// whole message in one line.
func fixable(err error, head, body, text string) error {
	return &ui.Problem{Err: err, Head: head, Body: body, Text: text}
}

// damaged says an entry can't be read, and that setup replaces it.
func damaged(what string) error {
	return fixable(nil, what+" is damaged", "Run "+ui.Code("deskhat setup")+" again to replace it.",
		what+" is damaged; run deskhat setup again")
}

func because(err error, format string, args ...any) error {
	return &reasonError{err: err, msg: fmt.Sprintf(format, args...)}
}

// OSStore is the operating system's secret store.
type OSStore interface {
	Store
	// Kind is "keychain" or "secret-service".
	Kind() string
	// Check reports whether the store can be used now: nil, or an error
	// wrapping ErrUnavailable or ErrLocked.
	Check() error
}

// NewOS returns the secret store of this operating system. Each call to its
// tools is killed after timeout.
func NewOS(timeout time.Duration) (OSStore, error) {
	switch runtime.GOOS {
	case "darwin":
		return Keychain{Timeout: timeout}, nil
	case "linux":
		return SecretService{Timeout: timeout}, nil
	}
	return nil, because(ErrUnavailable, "deskhat has no OS secret store on %s", runtime.GOOS)
}

// Describe names where a kind of store keeps tokens, for messages.
func Describe(kind string) string {
	switch kind {
	case "keychain":
		return "the macOS Keychain"
	case "secret-service":
		return "the Secret Service"
	}
	return kind
}

// validAccount guards account names passed to the store tools, which read
// them as plain words.
var validAccount = regexp.MustCompile(`^[A-Za-z0-9._@+\-\[\]:]+$`)

func checkAccount(account string) error {
	if !validAccount.MatchString(account) {
		return fmt.Errorf("account name %q has characters deskhat can't store", account)
	}
	return nil
}

// shellQuote quotes s for a POSIX shell, for fix-it commands in messages.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
