// Package remotes switches the SSH remotes of the repos in a workspace to
// HTTPS, and records each original URL so it can be restored.
package remotes

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gadfly666/deskhat/internal/account"
)

// Change is one remote URL switched to HTTPS.
type Change struct {
	Repo, Remote, Key string // Key is "url" or "pushurl"
	From, To          string
}

// OriginalKey is where a remote's original URL is recorded, in the repo's
// own config: remote.<name>.deskhatOriginalUrl (or ...Pushurl).
func OriginalKey(remote, key string) string {
	if key == "pushurl" {
		return "remote." + remote + ".deskhatOriginalPushurl"
	}
	return "remote." + remote + ".deskhatOriginalUrl"
}

// Repos returns the git repos under dir. It doesn't descend into a repo it
// found, or follow symlinks.
func Repos(dir string) ([]string, error) {
	var repos []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil // unreadable folder: skip it
		}
		if !d.IsDir() || path == dir {
			return nil
		}
		if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
			repos = append(repos, path)
			return filepath.SkipDir
		}
		return nil
	})
	return repos, err
}

// Switcher rewrites remotes for one workspace host.
type Switcher struct {
	Base     account.Base
	resolved map[string]string // ssh host → hostname, from ssh -G
}

// Switch rewrites the SSH remotes of repo that point at the workspace host
// (directly or through an SSH host alias) to its HTTPS URL. It reads stored
// URLs from the repo's own config, so git's URL rewriting doesn't hide them.
func (s *Switcher) Switch(repo string) ([]Change, error) {
	out, err := git(repo, "config", "--local", "--null", "--get-regexp", `^remote\..*\.(url|pushurl)$`)
	if err != nil {
		if exitCode(err) == 1 {
			return nil, nil // no remotes
		}
		return nil, err
	}
	var changes []Change
	for _, item := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		fullKey, value, _ := strings.Cut(item, "\n")
		rest := strings.TrimPrefix(fullKey, "remote.")
		dot := strings.LastIndex(rest, ".")
		remote, key := rest[:dot], rest[dot+1:]
		to, ok := s.httpsURL(value)
		if !ok {
			continue
		}
		// Record the original before switching, and never overwrite an
		// earlier record.
		origKey := OriginalKey(remote, key)
		if _, err := git(repo, "config", "--local", "--get", origKey); exitCode(err) == 1 {
			if _, err := git(repo, "config", "--local", origKey, value); err != nil {
				return changes, err
			}
		}
		if _, err := git(repo, "config", "--local", "--replace-all", "remote."+remote+"."+key, to, "^"+regexpQuote(value)+"$"); err != nil {
			return changes, err
		}
		changes = append(changes, Change{Repo: repo, Remote: remote, Key: key, From: value, To: to})
	}
	return changes, nil
}

// httpsURL maps an SSH URL for the workspace host to its HTTPS URL.
func (s *Switcher) httpsURL(raw string) (string, bool) {
	host, path, ok := parseSSH(raw)
	if !ok || !s.isWorkspaceHost(host) {
		return "", false
	}
	return s.Base.URL() + "/" + strings.TrimPrefix(path, "/"), true
}

// parseSSH splits ssh://[user@]host[:port]/path and scp-like
// [user@]host:path URLs.
func parseSSH(raw string) (host, path string, ok bool) {
	if strings.HasPrefix(raw, "ssh://") || strings.HasPrefix(raw, "git+ssh://") || strings.HasPrefix(raw, "ssh+git://") {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return "", "", false
		}
		return u.Hostname(), u.Path, true
	}
	if strings.Contains(raw, "://") {
		return "", "", false
	}
	// scp-like: a colon before any slash.
	colon := strings.Index(raw, ":")
	if colon <= 0 || strings.Contains(raw[:colon], "/") {
		return "", "", false
	}
	host = raw[:colon]
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	host = strings.Trim(host, "[]")
	return host, raw[colon+1:], host != ""
}

func (s *Switcher) isWorkspaceHost(host string) bool {
	want := strings.Trim(s.Base.SSHHost(), "[]")
	if strings.EqualFold(host, want) {
		return true
	}
	return strings.EqualFold(s.resolve(host), want)
}

// resolve asks the SSH client which hostname a host (or alias) means.
func (s *Switcher) resolve(host string) string {
	if s.resolved == nil {
		s.resolved = map[string]string{}
	}
	if h, ok := s.resolved[host]; ok {
		return h
	}
	hostname := ""
	if !strings.HasPrefix(host, "-") { // never let a host read as an option
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ssh", "-G", host)
		cmd.WaitDelay = time.Second
		if out, err := cmd.Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if f := strings.Fields(line); len(f) == 2 && f[0] == "hostname" {
					hostname = f[1]
				}
			}
		}
	}
	s.resolved[host] = hostname
	return hostname
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", &gitError{args: args, stderr: strings.TrimSpace(stderr.String()), err: err}
	}
	return stdout.String(), nil
}

type gitError struct {
	args   []string
	stderr string
	err    error
}

func (e *gitError) Error() string {
	return fmt.Sprintf("git %s: %v %s", strings.Join(e.args, " "), e.err, e.stderr)
}
func (e *gitError) Unwrap() error { return e.err }

func exitCode(err error) int {
	if ge, ok := err.(*gitError); ok {
		if ee, ok := ge.err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
	}
	return -1
}

// regexpQuote escapes a value for git config's value-pattern argument.
func regexpQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.+*?()|[]{}^$`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
