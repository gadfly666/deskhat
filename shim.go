package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/ui"
	ws "github.com/gadfly666/deskhat/internal/workspace"
)

// A shim is a link named after a service CLI (gh, glab) pointing to deskhat,
// in deskhat's shim folder. Run through it, deskhat finds the account of the
// workspace around the current folder, puts its token in the CLI's
// environment, and runs the real CLI in its place.

// runShim runs the real CLI for adapter with args. It returns only when it
// can't run the CLI.
func runShim(adapter service.Adapter, args []string, stderr io.Writer) int {
	ui.DontAskTerminal() // the CLI, or a pager after it, may be using it
	cli := adapter.CLI()
	fail := func(err error) int {
		ui.New(stderr).Fail(ui.Under("deskhat could not run "+cli.Name, err))
		return 1
	}
	dir, err := shimDir()
	if err != nil {
		return fail(err)
	}
	real, err := findRealCLI(cli.Name, dir)
	if err != nil {
		return fail(err)
	}
	env, err := shimEnv(adapter, real, stderr)
	if err != nil {
		return fail(err)
	}
	argv := append([]string{cli.Name}, args...)
	if err := syscall.Exec(real, argv, env); err != nil {
		return fail(fmt.Errorf("cannot run %s: %w", real, err))
	}
	return 0 // not reached
}

// shimEnv is the environment for the real CLI: the caller's own, plus the
// workspace account's token when the current folder is in a workspace that
// has an account on this service.
func shimEnv(adapter service.Adapter, real string, stderr io.Writer) ([]string, error) {
	env := os.Environ()
	base, user, ok, err := currentAccount(adapter.Name())
	if err != nil || !ok {
		return env, err
	}
	name := account.Name{Service: adapter.Name(), Host: base.Host, Username: user}
	secret, err := loadSecret(name, adapter, base, stderr)
	if err != nil {
		return nil, err
	}

	cli := adapter.CLI()
	set := map[string]string{adapter.TokenEnv(base): secret.Token}
	var unset []string
	if cli.OAuthEnv != "" {
		if oauth := secret.ClientID != ""; oauth {
			set[cli.OAuthEnv] = "true"
		} else {
			unset = append(unset, cli.OAuthEnv) // a personal access token
		}
	}
	if k, v := adapter.HostEnv(base); k != "" && os.Getenv(k) == "" {
		set[k] = v
	}
	if cli.MinOAuthVersion != "" && set[cli.OAuthEnv] == "true" {
		if err := checkCLIVersion(cli, real, name, stderr); err != nil {
			return nil, err
		}
	}

	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if _, replaced := set[k]; !replaced && !contains(unset, k) {
			out = append(out, kv)
		}
	}
	for k, v := range set {
		out = append(out, k+"="+v)
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// currentAccount is the base URL and username the workspace around the
// current folder names for a service; ok is false outside any workspace, or
// in one with no account on that service.
func currentAccount(svc string) (base account.Base, user string, ok bool, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return base, "", false, err
	}
	if real, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = real
	}
	all, err := ws.List()
	if err != nil {
		return base, "", false, fmt.Errorf("cannot read the workspaces from the global git config: %w", err)
	}
	if w, in := ws.Containing(cwd, all); in {
		cfg := gitconfig.File(w.Config)
		url, ok1, err := cfg.Get("deskhat." + svc + ".url")
		if err != nil {
			return base, "", false, err
		}
		user, ok2, err := cfg.Get("deskhat." + svc + ".account")
		if err != nil {
			return base, "", false, err
		}
		if !ok1 || !ok2 || user == "" {
			return base, "", false, nil
		}
		base, err := account.ParseBase(url)
		if err != nil {
			return base, "", false, fmt.Errorf("%s: deskhat.%s.url: %w", w.Config, svc, err)
		}
		return base, user, true, nil
	}
	return base, "", false, nil
}

// shimDir is deskhat's shim folder: $XDG_DATA_HOME/deskhat/shims, default
// ~/.local/share/deskhat/shims.
func shimDir() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "deskhat", "shims"), nil
}

// errNoCLI means the CLI isn't installed anywhere on PATH but the shims.
var errNoCLI = errors.New("not installed")

// findRealCLI is the first executable named cli on PATH that isn't deskhat:
// it skips the shim folder and anything that resolves to deskhat itself, so
// a shim never runs itself.
func findRealCLI(cli, shims string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	if r, err := filepath.EvalSymlinks(shims); err == nil {
		shims = r
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue // a relative entry would depend on the current folder
		}
		if r, err := filepath.EvalSymlinks(dir); err == nil && r == shims {
			continue
		}
		p := filepath.Join(dir, cli)
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil && r == self {
			continue
		}
		return p, nil
	}
	return "", fmt.Errorf("%s is %w: no %s on PATH besides deskhat's shim", cli, errNoCLI, cli)
}

// checkCLIVersion refuses a CLI too old for the account's browser-login
// token, with the version found and how to upgrade.
func checkCLIVersion(cli service.CLI, real string, acct account.Name, stderr io.Writer) error {
	v, err := cliVersion(real)
	if err != nil {
		ui.New(stderr).Warn("deskhat is running "+cli.Name+" without knowing its version", err.Error())
		return nil
	}
	if compareVersions(v, cli.MinOAuthVersion) >= 0 {
		return nil
	}
	return &ui.Problem{
		Head: fmt.Sprintf("%s %s is too old for %s", cli.Name, v, acct),
		Body: fmt.Sprintf("Accounts that logged in through the browser need %s %s or later.\nUpgrade with:\n%s",
			cli.Name, strings.TrimSuffix(cli.MinOAuthVersion, ".0"), ui.Code(upgradeCommand(cli.Name, real))),
	}
}

func upgradeCommand(cli, real string) string {
	if r, err := filepath.EvalSymlinks(real); err == nil {
		real = r
	}
	switch {
	case strings.Contains(real, "/Cellar/"), strings.Contains(real, "linuxbrew"), runtime.GOOS == "darwin":
		return "brew upgrade " + cli
	default:
		return "sudo dnf upgrade " + cli
	}
}

var versionRE = regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)\b`)

// cliVersion is the version the CLI reports, cached per resolved binary path
// and modification time in deskhat's state folder, so a shim run usually
// costs one stat.
func cliVersion(found string) (string, error) {
	real := found // the cache key; the CLI still runs as found, under its own name
	if r, err := filepath.EvalSymlinks(found); err == nil {
		real = r
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	stamp := fi.ModTime().UnixNano()
	cachePath := ""
	cache := map[string]versionEntry{}
	if state, err := stateDir(); err == nil {
		cachePath = filepath.Join(state, "deskhat", "cli-versions.json")
		if b, err := os.ReadFile(cachePath); err == nil {
			_ = json.Unmarshal(b, &cache) // a broken cache is rebuilt
		}
	}
	if e, ok := cache[real]; ok && e.ModTime == stamp && e.Version != "" {
		return e.Version, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, found, "version").Output()
	if err != nil {
		return "", fmt.Errorf("cannot ask %s for its version: %w", found, err)
	}
	m := versionRE.FindString(string(out))
	if m == "" {
		return "", fmt.Errorf("cannot read a version in the output of %s version", found)
	}
	if cachePath != "" {
		cache[real] = versionEntry{ModTime: stamp, Version: m}
		writeCache(cachePath, cache)
	}
	return m, nil
}

type versionEntry struct {
	ModTime int64  `json:"mtime_ns"`
	Version string `json:"version"`
}

// writeCache saves the version cache; failing to is harmless.
func writeCache(path string, cache map[string]versionEntry) {
	b, err := json.Marshal(cache)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cli-versions-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		os.Remove(tmp.Name())
	}
}

// compareVersions compares dotted numeric versions.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(pa), len(pb)) {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// isNotExist is fs.ErrNotExist through any wrapping.
func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
