// Package gitconfig reads and writes git config files through git itself,
// one key at a time, so keys deskhat doesn't own survive.
package gitconfig

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"slices"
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

// Get returns the last value of key, and whether it is set.
func (c Config) Get(key string) (string, bool, error) {
	out, err := c.git("--get", key)
	if exitCode(err) == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strings.TrimSuffix(out, "\n"), true, nil
}

// GetAll returns every value of key, in file order; none when it is unset.
func (c Config) GetAll(key string) ([]string, error) {
	out, err := c.git("--null", "--get-all", key)
	if exitCode(err) == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return splitNull(out), nil
}

// SetAll makes key hold exactly values, in order. It writes nothing when
// they are already there, so the file stays byte-identical on a re-run.
func (c Config) SetAll(key string, values []string) error {
	have, err := c.GetAll(key)
	if err != nil {
		return err
	}
	if slices.Equal(have, values) {
		return nil
	}
	if err := c.UnsetAll(key); err != nil {
		return err
	}
	for _, v := range values {
		if err := c.Add(key, v); err != nil {
			return err
		}
	}
	return nil
}

// Entry is one key and value.
type Entry struct{ Key, Value string }

// GetRegexp returns every entry whose key matches pattern (git lowercases
// section and key names, but keeps subsections as written).
func (c Config) GetRegexp(pattern string) ([]Entry, error) {
	out, err := c.git("--null", "--get-regexp", pattern)
	if exitCode(err) == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, item := range splitNull(out) {
		k, v, _ := strings.Cut(item, "\n")
		entries = append(entries, Entry{Key: k, Value: v})
	}
	return entries, nil
}

func splitNull(out string) []string {
	items := strings.Split(out, "\x00")
	return items[:len(items)-1] // output ends with a NUL
}

// RemoveValues removes the values of key that drop matches, keeping the
// others in order. It writes nothing when no value matches.
func (c Config) RemoveValues(key string, drop func(string) bool) error {
	have, err := c.GetAll(key)
	if err != nil {
		return err
	}
	var keep []string
	for _, v := range have {
		if !drop(v) {
			keep = append(keep, v)
		}
	}
	if len(keep) == len(have) {
		return nil
	}
	if err := c.UnsetAll(key); err != nil {
		return err
	}
	for _, v := range keep {
		if err := c.Add(key, v); err != nil {
			return err
		}
	}
	return nil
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
