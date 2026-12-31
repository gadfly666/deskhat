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
	"github.com/gadfly666/deskhat/internal/ui"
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

	// The same for people, as a headline and details; Message when empty.
	head, body string
}

// show sets what people see in place of the one-line message.
func (c *doctorCheck) show(head, body string) { c.head, c.body = head, body }

type doctor struct {
	out    doctorOutput
	stores tokenstore.Stores
	stderr io.Writer
}

func (d *doctor) add(workspace, acct, check, status, format string, args ...any) *doctorCheck {
	d.out.Checks = append(d.out.Checks, doctorCheck{Workspace: workspace, Account: acct, Check: check, Status: status, Message: fmt.Sprintf(format, args...)})
	if status == "fail" {
		d.out.Problems++
	}
	return &d.out.Checks[len(d.out.Checks)-1]
}

// addErr records an error, with its fix on lines of its own if it has one.
func (d *doctor) addErr(workspace, acct, check, status string, err error) {
	d.add(workspace, acct, check, status, "%v", err).show(ui.Explain(err))
}

// inWorkspace is a command to run in a workspace, as one line to paste.
func inWorkspace(dir, cmd string) string {
	return ui.Code("cd " + shellQuote(dir) + " && " + cmd)
}

func runDoctor(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	asJSON, code, ok := jsonFlag("doctor", args, stderr)
	if !ok {
		return code
	}
	out, err := runChecks(stderr)
	if err != nil {
		ui.New(stderr).Fail(err)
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
			d.addErr(w.Dir, "", "config", "fail", err)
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
			strings.Join(missing, " and "), w.Config, shellQuote(w.Config), missing[0]).
			show(strings.Join(missing, " and ")+" not set in the workspace config",
				"Set it with:\n"+ui.Code(fmt.Sprintf("git config --file %s %s <value>", shellQuote(w.Config), missing[0])))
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
			strings.Join(onSSH, "; "), w.Dir).
			show("some remotes still use SSH, so they bypass the account",
				"- "+strings.Join(onSSH, "\n- ")+"\nTo switch them to HTTPS, set the workspace up again:\n"+inWorkspace(w.Dir, rerun(accts[0])))
		return
	}
	d.add(w.Dir, "", "remotes", "ok", "no remote uses SSH for the workspace's hosts")
}

// rerun is the setup command that logs an account in again.
func rerun(a workspaceAccount) string {
	return fmt.Sprintf("deskhat setup --%s -H %s", a.adapter.Name(), a.base.URL())
}

func (d *doctor) checkAccount(w ws.Workspace, a workspaceAccount) {
	acct := a.name.String()
	again := "Log in again with:\n" + inWorkspace(w.Dir, rerun(a))
	inFile := d.stores.InFile(acct)

	// The store first: an unreachable one says nothing about the token.
	switch {
	case inFile:
		d.add(w.Dir, acct, "store", "warn", "the token is in a file, %s; move it to the OS secret store with: cd %s && %s --store os",
			d.stores.File.Path(acct), shellQuote(w.Dir), strings.Replace(rerun(a), "deskhat setup", "deskhat setup --store os", 1)).
			show("the token is in a file, not in the OS secret store",
				ui.Path(d.stores.File.Path(acct))+"\nMove it with:\n"+inWorkspace(w.Dir, strings.Replace(rerun(a), "deskhat setup", "deskhat setup --store os", 1)))
	case d.stores.OS == nil:
		d.add(w.Dir, acct, "store", "fail", "no token file, and %v", d.stores.NoOS)
		return
	default:
		if err := d.stores.OS.Check(); err != nil {
			if errors.Is(err, tokenstore.ErrUnavailable) {
				// No OS store here, as for setup: a token would be in a file.
				d.add(w.Dir, acct, "token", "fail", "no token stored: there is no token file, and %v. Run deskhat setup in %s to log in again", err, w.Dir).
					show("no token stored", err.Error()+"\n"+again)
				return
			}
			d.addErr(w.Dir, acct, "store", "fail", err)
			return
		}
	}

	sec, where, err := d.stores.Get(acct)
	switch {
	case errors.Is(err, tokenstore.ErrLocked), errors.Is(err, tokenstore.ErrTimeout):
		d.addErr(w.Dir, acct, "store", "fail", err)
		return
	case errors.Is(err, tokenstore.ErrNotFound):
		d.add(w.Dir, acct, "token", "fail", "no token stored; run deskhat setup in %s to log in again", w.Dir).
			show("no token stored", again)
		return
	case err != nil:
		d.addErr(w.Dir, acct, "token", "fail", err)
		return
	}
	if !inFile {
		d.add(w.Dir, acct, "store", "ok", "token in the %s", tokenstore.Describe(where))
	}
	if needsRenewal(sec) {
		if sec, err = freshSecret(d.stores, a.adapter, a.base, acct, d.stderr); err != nil {
			d.addErr(w.Dir, acct, "token", "fail", err)
			return
		}
	}
	d.add(w.Dir, acct, "token", "ok", "token stored")

	user, err := whoAmI(a.adapter, a.base, sec.Token)
	switch {
	case errors.Is(err, service.ErrTokenRejected):
		d.add(w.Dir, acct, "login", "fail", "%s rejected the token; run deskhat setup in %s to log in again", a.base.Host, w.Dir).
			show(a.base.Host+" rejected the token", again)
		return
	case err != nil:
		d.add(w.Dir, acct, "login", "fail", "cannot check the token with %s: %v", a.base.Host, err)
		return
	}
	d.add(w.Dir, acct, "login", "ok", "%s accepts the token", a.base.Host)
	if user.Username != a.name.Username {
		d.add(w.Dir, acct, "username", "fail", "the account is now called %s on %s; run deskhat setup in %s to use the new name",
			user.Username, a.base.Host, w.Dir).
			show(fmt.Sprintf("the account is now called %s on %s", user.Username, a.base.Host), "Use the new name with:\n"+inWorkspace(w.Dir, rerun(a)))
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
		d.addErr(w.Dir, acct, "cli", "fail", err)
		return
	}
	real, err := findRealCLI(cli.Name, dir)
	if errors.Is(err, errNoCLI) {
		d.add(w.Dir, acct, "cli", "info", "%s is not installed; git works without it", cli.Name)
		return
	}
	if err != nil {
		d.addErr(w.Dir, acct, "cli", "fail", err)
		return
	}
	if cli.MinOAuthVersion == "" {
		d.add(w.Dir, acct, "cli", "ok", "%s at %s", cli.Name, real)
		return
	}
	v, err := cliVersion(real)
	if err != nil {
		d.addErr(w.Dir, acct, "cli", "warn", err)
		return
	}
	if sec.ClientID != "" && compareVersions(v, cli.MinOAuthVersion) < 0 {
		d.add(w.Dir, acct, "cli", "fail", "%s %s at %s is too old for this browser-login account: it needs %s %s or later. Upgrade with: %s",
			cli.Name, v, real, cli.Name, strings.TrimSuffix(cli.MinOAuthVersion, ".0"), upgradeCommand(cli.Name, real)).
			show(fmt.Sprintf("%s %s is too old for this browser login", cli.Name, v),
				fmt.Sprintf("It needs %s or later. Upgrade with:\n%s", strings.TrimSuffix(cli.MinOAuthVersion, ".0"), ui.Code(upgradeCommand(cli.Name, real))))
		return
	}
	d.add(w.Dir, acct, "cli", "ok", "%s %s at %s", cli.Name, v, real)
}

// checkShim checks that the CLI, when installed, runs through its shim.
func (d *doctor) checkShim(a service.Adapter) {
	cli := a.CLI().Name
	dir, err := shimDir()
	if err != nil {
		d.addErr("", "", "shim", "fail", err)
		return
	}
	if _, err := findRealCLI(cli, dir); err != nil {
		return // not installed: the cli check says so
	}
	shim := filepath.Join(dir, cli)
	self, _ := os.Executable()
	if !sameFile(shim, self) {
		d.add("", "", "shim", "fail", "no %s shim in %s; run: deskhat shim install", cli, dir).
			show("no shim for "+cli, "Create it with:\n"+ui.Code("deskhat shim install"))
		return
	}
	found, err := exec.LookPath(cli)
	if err != nil || !sameFile(filepath.Dir(found), dir) {
		d.add("", "", "shim", "fail", "%s runs %s, not deskhat's shim: put %s first on PATH (deskhat shim install adds it to your shell profile; then open a new shell)",
			cli, found, dir).
			show(cli+" runs without deskhat, because the shims are not first on PATH",
				"It runs "+ui.Path(found)+"\nAdd the shims to your shell profile, then open a new shell:\n"+ui.Code("deskhat shim install"))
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
	if len(out.Checks) == 0 {
		noWorkspaces(w)
		return
	}
	p := ui.New(w)
	workspace, acct, band := "\x00", "", 0
	for _, c := range out.Checks {
		if c.Workspace != workspace {
			if workspace != "\x00" {
				p.Text("")
			}
			workspace, acct = c.Workspace, ""
			if c.Workspace == "" {
				p.Text(ui.Bold("This machine"))
			} else {
				p.Text(ui.Band(band, c.Workspace))
				band++
			}
		}
		if c.Account != acct {
			acct = c.Account
			p.Text("  " + ui.Muted(acct))
		}
		head := c.head
		if head == "" {
			head = c.Message
		}
		p.Item(c.Status, head, c.body)
	}
	p.Text("")
	if out.OK {
		p.Done("no problems found", "")
		return
	}
	p.Fail(errors.New(count(out.Problems, "problem") + " found"))
}
