package tokenstore

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gadfly666/deskhat/internal/ui"
)

// Keychain keeps tokens in the macOS login keychain through the security
// tool: generic passwords with service "deskhat" and the account name.
type Keychain struct {
	Timeout time.Duration
}

const keychainService = "deskhat"

func (Keychain) Kind() string { return "keychain" }

// Check: a locked keychain shows up as exit 36 on the call itself.
func (Keychain) Check() error { return nil }

func (k Keychain) Get(account string) (Secret, error) {
	if err := checkAccount(account); err != nil {
		return Secret{}, err
	}
	out, err := runTool(k.Timeout, "security", []string{"find-generic-password", "-s", keychainService, "-a", account, "-w"}, "")
	if err != nil {
		return Secret{}, keychainError(err, account)
	}
	value := strings.TrimRight(out, "\n")
	if !strings.HasPrefix(value, "{") {
		// security prints data it can't show as text in hex.
		if b, err := hex.DecodeString(value); err == nil {
			value = string(b)
		}
	}
	var s Secret
	if err := json.Unmarshal([]byte(value), &s); err != nil || s.Token == "" {
		return Secret{}, damaged("the macOS Keychain entry for " + account)
	}
	return s, nil
}

// Set writes through security's interactive mode, so the secret (hex
// encoded, which needs no quoting) travels on stdin, never in args.
func (k Keychain) Set(account string, s Secret) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	cmd := fmt.Sprintf("add-generic-password -U -s %s -a %s -X %s\n", keychainService, account, hex.EncodeToString(b))
	if _, err := runTool(k.Timeout, "security", []string{"-i"}, cmd); err != nil {
		return keychainError(err, account)
	}
	return nil
}

func (k Keychain) Delete(account string) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	_, err := runTool(k.Timeout, "security", []string{"delete-generic-password", "-s", keychainService, "-a", account}, "")
	if exitCodeOf(err) == 44 {
		return nil
	}
	if err != nil {
		return keychainError(err, account)
	}
	return nil
}

// keychainError turns security's exit codes into plain messages.
func keychainError(err error, account string) error {
	switch exitCodeOf(err) {
	case 36:
		return fixable(ErrLocked, "the macOS keychain is locked",
			"This is usual over SSH. Log in at the screen, or unlock it with:\n"+ui.Code("security unlock-keychain ~/Library/Keychains/login.keychain-db"),
			"the macOS keychain is locked, which is usual over SSH. Unlock it with: security unlock-keychain ~/Library/Keychains/login.keychain-db (or log in at the screen)")
	case 37:
		return fixable(ErrUnavailable, "macOS has no default keychain",
			"Set one with:\n"+ui.Code("security default-keychain -s ~/Library/Keychains/login.keychain-db"),
			"macOS has no default keychain. Set one with: security default-keychain -s ~/Library/Keychains/login.keychain-db")
	case 44:
		return because(ErrNotFound, "no token stored for %s in the macOS Keychain", account)
	}
	return err
}
