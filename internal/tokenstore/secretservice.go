package tokenstore

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/gadfly666/deskhat/internal/ui"
)

// SecretService keeps tokens in the Linux Secret Service through
// secret-tool, with attributes service=deskhat and account=<account>.
type SecretService struct {
	Timeout time.Duration
}

const busTimeout = "--timeout=3"

func (SecretService) Kind() string { return "secret-service" }

// Check tells an unavailable Secret Service (no secret-tool, no session bus,
// or no org.freedesktop.secrets on it) from a locked one. A locked one with
// no display to prompt on fails here, before any secret-tool call could
// hang or look like "not found".
func (s SecretService) Check() error {
	if _, err := exec.LookPath("secret-tool"); err != nil {
		return because(ErrUnavailable, "the Secret Service is unavailable: secret-tool is not installed (it comes with the libsecret package)")
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		if _, err := os.Stat(fmt.Sprintf("/run/user/%d/bus", os.Getuid())); err != nil {
			return because(ErrUnavailable, "the Secret Service is unavailable: there is no session bus")
		}
	}
	out, err := runTool(s.Timeout, "busctl", []string{"--user", busTimeout, "list", "--no-legend"}, "")
	if err != nil {
		return because(ErrUnavailable, "the Secret Service is unavailable: listing the session bus failed: %v", err)
	}
	if !hasBusName(out, "org.freedesktop.secrets") {
		return because(ErrUnavailable, "the Secret Service is unavailable: nothing provides org.freedesktop.secrets on the session bus")
	}

	out, err = runTool(s.Timeout, "busctl", []string{"--user", busTimeout, "get-property",
		"org.freedesktop.secrets", "/org/freedesktop/secrets/aliases/default",
		"org.freedesktop.Secret.Collection", "Locked"}, "")
	if err != nil {
		return nil // no default collection to ask about; secret-tool will say more
	}
	if strings.TrimSpace(out) == "b true" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return fixable(ErrLocked, "the Secret Service keyring is locked",
			"There is no display to ask for its password. Log in to the desktop session, or unlock it with:\n"+ui.Code("gnome-keyring-daemon --unlock"),
			"the Secret Service keyring is locked and there is no display to ask for its password. Unlock it by logging in to the desktop session, or with: gnome-keyring-daemon --unlock")
	}
	return nil
}

func hasBusName(list, name string) bool {
	for _, line := range strings.Split(list, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == name {
			return true
		}
	}
	return false
}

func attributes(account string) []string {
	return []string{"service", "deskhat", "account", account}
}

func (s SecretService) Get(account string) (Secret, error) {
	if err := checkAccount(account); err != nil {
		return Secret{}, err
	}
	out, err := runTool(s.Timeout, "secret-tool", append([]string{"lookup"}, attributes(account)...), "")
	if exitCodeOf(err) == 1 && out == "" {
		return Secret{}, because(ErrNotFound, "no token stored for %s in the Secret Service", account)
	}
	if err != nil {
		return Secret{}, err
	}
	var sec Secret
	if err := json.Unmarshal([]byte(out), &sec); err != nil || sec.Token == "" {
		return Secret{}, damaged("the Secret Service entry for " + account)
	}
	return sec, nil
}

// Set gives secret-tool the secret on stdin.
func (s SecretService) Set(account string, sec Secret) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	b, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	args := append([]string{"store", "--label", "deskhat " + account}, attributes(account)...)
	_, err = runTool(s.Timeout, "secret-tool", args, string(b))
	return err
}

func (s SecretService) Delete(account string) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	_, err := runTool(s.Timeout, "secret-tool", append([]string{"clear"}, attributes(account)...), "")
	if exitCodeOf(err) == 1 {
		return nil // nothing to clear
	}
	return err
}
