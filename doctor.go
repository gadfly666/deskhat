package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/remotes"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
	ws "github.com/gadfly666/deskhat/internal/workspace"
)

type doctorOutput struct {
	Version  int           `json:"version"`
	OK       bool          `json:"ok"`
	Problems int           `json:"problems"`
	Checks   []doctorCheck `json:"checks"`
}

// doctorCheck is one finding. Status is ok, info, warn or fail; only fail
// counts as a problem.
type doctorCheck struct {
	Workspace string `json:"workspace"` // empty for checks of the machine
	Account   string `json:"account"`   // empty for checks of the workspace
	Check     string `json:"check"`
	Status    string `json:"status"`
	Message   string `json:"message"`
}

type doctor struct {
	out    doctorOutput
	stores tokenstore.Stores
	stderr io.Writer
}

func (d *doctor) add(workspace, acct, check, status, format string, args ...any) {
	d.out.Checks = append(d.out.Checks, doctorCheck{workspace, acct, check, status, fmt.Sprintf(format, args...)})
	if status == "fail" {
		d.out.Problems++
	}
}

func runDoctor(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	asJSON, code, ok := jsonFlag("doctor", args, stderr)
	if !ok {
		return code
	}
	out, err := runChecks(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "deskhat doctor: %v\n", err)
		return 1
	}
	if asJSON {
		writeJSON(stdout, out)
	} else {
		writeDoctorText(stdout, out)
	}
	if !out.OK {
		return 1
	}
	return 0
}

func runChecks(stderr io.Writer) (doctorOutput, error) {
	d := &doctor{out: doctorOutput{Version: jsonVersion, Checks: []doctorCheck{}}, stderr: stderr}
	all, err := ws.List()
	if err != nil {
		return d.out, err
	}
	if d.stores, err = tokenstore.Open(storeTimeout(stderr)); err != nil {
		return d.out, err
	}
	used := map[string]service.Adapter{} // services some workspace uses, by name
	for _, w := range all {
		accts, err := accountsOf(w.Config)
		if err != nil {
			d.add(w.Dir, "", "config", "fail", "%v", err)
			continue
		}
		d.checkIdentity(w)
		d.checkRemotes(w, accts)
		for _, a := range accts {
			used[a.adapter.Name()] = a.adapter
			d.checkAccount(w, a)
		}
	}
	for _, a := range service.All() {
		if _, ok := used[a.Name()]; ok {
			d.checkShim(a)
		}
	}
	d.out.OK = d.out.Problems == 0
	return d.out, nil
}

func (d *doctor) checkIdentity(w ws.Workspace) {
	cfg := gitconfig.File(w.Config)
	var missing []string
	for _, k := range []string{"user.name", "user.email"} {
		if v, ok, err := cfg.Get(k); err != nil || !ok || strings.TrimSpace(v) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		d.add(w.Dir, "", "identity", "fail", "%s not set in %s; set it with: git config --file %s %s <value>",
			strings.Join(missing, " and "), w.Config, shellQuote(w.Config), missing[0])
		return
	}
	d.add(w.Dir, "", "identity", "ok", "commit identity set")
}

func (d *doctor) checkRemotes(w ws.Workspace, accts []workspaceAccount) {
	repos, err := remotes.Repos(w.Dir)
	if err != nil {
		d.add(w.Dir, "", "remotes", "fail", "cannot look for repos: %v", err)
		return
	}
	var onSSH []string
	for _, a := range accts {
		sw := &remotes.Switcher{Base: a.base}
		for _, repo := range repos {
			changes, err := sw.Pending(repo)
			if err != nil {
				d.add(w.Dir, "", "remotes", "fail", "%s: %v", repo, err)
				continue
			}
			for _, c := range changes {
				rel, _ := filepath.Rel(w.Dir, c.Repo)
				onSSH = append(onSSH, fmt.Sprintf("%s remote %s (%s) %s", rel, c.Remote, c.Key, c.From))
			}
		}
	}
	if len(onSSH) > 0 {
		d.add(w.Dir, "", "remotes", "fail", "still on SSH, so they bypass the account: %s. Re-run deskhat setup in %s to switch them to HTTPS",
			strings.Join(onSSH, "; "), w.Dir)
		return
	}
	d.add(w.Dir, "", "remotes", "ok", "no remote uses SSH for the workspace's hosts")
}

func (d *doctor) checkAccount(w ws.Workspace, a workspaceAccount) {
	acct := a.name.String()
	rerun := fmt.Sprintf("deskhat setup --%s -H %s", a.adapter.Name(), a.base.URL())
	inFile := d.stores.InFile(acct)

	// The store first: an unreachable one says nothing about the token.
	switch {
	case inFile:
		d.add(w.Dir, acct, "store", "warn", "the token is in a file, %s; move it to the OS secret store with: cd %s && %s --store os",
			d.stores.File.Path(acct), shellQuote(w.Dir), strings.Replace(rerun, "deskhat setup", "deskhat setup --store os", 1))
	case d.stores.OS == nil:
		d.add(w.Dir, acct, "store", "fail", "no token file, and %v", d.stores.NoOS)
		return
	default:
		if err := d.stores.OS.Check(); err != nil {
			if errors.Is(err, tokenstore.ErrUnavailable) {
				// No OS store here, as for setup: a token would be in a file.
				d.add(w.Dir, acct, "token", "fail", "no token stored: there is no token file, and %v. Run deskhat setup in %s to log in again", err, w.Dir)
				return
			}
			d.add(w.Dir, acct, "store", "fail", "%v", err)
			return
		}
	}

	sec, where, err := d.stores.Get(acct)
	switch {
	case errors.Is(err, tokenstore.ErrLocked), errors.Is(err, tokenstore.ErrTimeout):
		d.add(w.Dir, acct, "store", "fail", "%v", err)
		return
	case errors.Is(err, tokenstore.ErrNotFound):
		d.add(w.Dir, acct, "token", "fail", "no token stored; run deskhat setup in %s to log in again", w.Dir)
		return
	case err != nil:
		d.add(w.Dir, acct, "token", "fail", "%v", err)
		return
	}
	if !inFile {
		d.add(w.Dir, acct, "store", "ok", "token in the %s", tokenstore.Describe(where))
	}
	if needsRenewal(sec) {
		if sec, err = freshSecret(d.stores, a.adapter, a.base, acct, d.stderr); err != nil {
			d.add(w.Dir, acct, "token", "fail", "%v", err)
			return
		}
	}
	d.add(w.Dir, acct, "token", "ok", "token stored")

	user, err := whoAmI(a.adapter, a.base, sec.Token)
	switch {
	case errors.Is(err, service.ErrTokenRejected):
		d.add(w.Dir, acct, "login", "fail", "%s rejected the token; run deskhat setup in %s to log in again", a.base.Host, w.Dir)
		return
	case err != nil:
		d.add(w.Dir, acct, "login", "fail", "cannot check the token with %s: %v", a.base.Host, err)
		return
	}
	d.add(w.Dir, acct, "login", "ok", "%s accepts the token", a.base.Host)
	if user.Username != a.name.Username {
		d.add(w.Dir, acct, "username", "fail", "the account is now called %s on %s; run deskhat setup in %s to use the new name",
			user.Username, a.base.Host, w.Dir)
	} else {
		d.add(w.Dir, acct, "username", "ok", "the token belongs to %s", user.Username)
	}
	d.checkCLI(w, a, sec)
}

func (d *doctor) checkCLI(w ws.Workspace, a workspaceAccount, sec tokenstore.Secret) {
	acct := a.name.String()
	cli := a.adapter.CLI()
	dir, err := shimDir()
	if err != nil {
		d.add(w.Dir, acct, "cli", "fail", "%v", err)
		return
	}
	real, err := findRealCLI(cli.Name, dir)
	if errors.Is(err, errNoCLI) {
		d.add(w.Dir, acct, "cli", "info", "%s is not installed; git works without it", cli.Name)
		return
	}
	if err != nil {
		d.add(w.Dir, acct, "cli", "fail", "%v", err)
		return
	}
	if cli.MinOAuthVersion == "" {
		d.add(w.Dir, acct, "cli", "ok", "%s at %s", cli.Name, real)
		return
	}
	v, err := cliVersion(real)
	if err != nil {
		d.add(w.Dir, acct, "cli", "warn", "%v", err)
		return
	}
	if sec.ClientID != "" && compareVersions(v, cli.MinOAuthVersion) < 0 {
		d.add(w.Dir, acct, "cli", "fail", "%s %s at %s is too old for this browser-login account: it needs %s %s or later. Upgrade with: %s",
			cli.Name, v, real, cli.Name, strings.TrimSuffix(cli.MinOAuthVersion, ".0"), upgradeCommand(cli.Name, real))
		return
	}
	d.add(w.Dir, acct, "cli", "ok", "%s %s at %s", cli.Name, v, real)
}

// checkShim checks that the CLI, when installed, runs through its shim.
func (d *doctor) checkShim(a service.Adapter) {
	cli := a.CLI().Name
	dir, err := shimDir()
	if err != nil {
		d.add("", "", "shim", "fail", "%v", err)
		return
	}
	if _, err := findRealCLI(cli, dir); err != nil {
		return // not installed: the cli check says so
	}
	shim := filepath.Join(dir, cli)
	self, _ := os.Executable()
	if !sameFile(shim, self) {
		d.add("", "", "shim", "fail", "no %s shim in %s; run: deskhat shim install", cli, dir)
		return
	}
	found, err := exec.LookPath(cli)
	if err != nil || !sameFile(filepath.Dir(found), dir) {
		d.add("", "", "shim", "fail", "%s runs %s, not deskhat's shim: put %s first on PATH (deskhat shim install adds it to your shell profile; then open a new shell)",
			cli, found, dir)
		return
	}
	d.add("", "", "shim", "ok", "%s runs through deskhat's shim", cli)
}

func sameFile(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

func writeDoctorText(w io.Writer, out doctorOutput) {
	last := "\x00"
	for _, c := range out.Checks {
		if c.Workspace != last {
			last = c.Workspace
			if c.Workspace == "" {
				fmt.Fprintln(w, "This machine")
			} else {
				fmt.Fprintln(w, c.Workspace)
			}
		}
		who := ""
		if c.Account != "" {
			who = " [" + c.Account + "]"
		}
		fmt.Fprintf(w, "  %-4s  %s%s: %s\n", strings.ToUpper(c.Status), c.Check, who, c.Message)
	}
	switch {
	case len(out.Checks) == 0:
		fmt.Fprintln(w, "No workspaces to check. Run deskhat setup in a folder to make one.")
	case out.OK:
		fmt.Fprintln(w, "No problems found.")
	default:
		fmt.Fprintf(w, "%d problem(s) found.\n", out.Problems)
	}
}
