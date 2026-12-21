// Package gitconfig reads and writes git config files through git itself,
// one key at a time, so keys deskhat doesn't own survive.
package gitconfig

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Config is one git config file.
type Config struct {
	scope []string // git config arguments naming the file
	name  string   // for messages
}

// File is the config file at path.
func File(path string) Config {
	return Config{scope: []string{"--file", path}, name: path}
}

// Global is the user's global git config.
func Global() Config {
	return Config{scope: []string{"--global"}, name: "the global git config"}
}

// Set replaces every value of key with value.
func (c Config) Set(key, value string) error {
	_, err := c.git("--replace-all", key, value)
	return err
}

// Add adds a value to key, keeping the ones already there.
func (c Config) Add(key, value string) error {
	_, err := c.git("--add", key, value)
	return err
}

// UnsetAll removes every value of key. A missing key is not an error.
func (c Config) UnsetAll(key string) error {
	_, err := c.git("--unset-all", key)
	if exitCode(err) == 5 {
		return nil
	}
	return err
}

func (c Config) git(args ...string) (string, error) {
	full := append([]string{"config"}, c.scope...)
	full = append(full, args...)
	cmd := exec.Command("git", full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", &Error{Op: strings.Join(args, " "), Config: c.name, Stderr: strings.TrimSpace(stderr.String()), Err: err}
	}
	return stdout.String(), nil
}

// Error is a failed git config call.
type Error struct {
	Op, Config, Stderr string
	Err                error
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("git config %s in %s: %v", e.Op, e.Config, e.Err)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

func exitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}
