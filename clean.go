package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/remotes"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
	"github.com/gadfly666/deskhat/internal/ui"
	ws "github.com/gadfly666/deskhat/internal/workspace"
)

func runClean(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	restore := fs.Bool("restore-remotes", false, "")
	if err := fs.Parse(args); err != nil {
		return usageError(stderr, "clean", err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, "clean", fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
	}
	if err := clean(*restore, stdout, stderr); err != nil {
		ui.New(stderr).Fail(err)
		return 1
	}
	return 0
}

// workspaceAccount is one account a workspace config names.
type workspaceAccount struct {
	adapter service.Adapter
	base    account.Base
	name    account.Name
}

// accountsOf reads the accounts a workspace config names, one per service.
func accountsOf(config string) ([]workspaceAccount, error) {
	cfg := gitconfig.File(config)
	var out []workspaceAccount
	for _, a := range service.All() {
		url, ok1, err := cfg.Get("deskhat." + a.Name() + ".url")
		if err != nil {
			return nil, err
		}
		user, ok2, err := cfg.Get("deskhat." + a.Name() + ".account")
		if err != nil {
			return nil, err
		}
		if !ok1 || !ok2 || user == "" {
			continue
		}
		base, err := account.ParseBase(url)
		if err != nil {
			return nil, fmt.Errorf("%s: deskhat.%s.url: %w", config, a.Name(), err)
		}
		out = append(out, workspaceAccount{a, base, account.Name{Service: a.Name(), Host: base.Host, Username: user}})
	}
	return out, nil
}

func clean(restore bool, stdout, stderr io.Writer) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = r
	}
	all, err := ws.List()
	if err != nil {
		return err
	}
	w, ok := ws.Containing(cwd, all)
	if !ok {
		return &ui.Problem{Head: ui.Path(cwd) + " is not in a workspace",
			Body: "Run " + ui.Code("deskhat clean") + " inside the workspace to remove. To see them all, run " + ui.Code("deskhat list") + "."}
	}
	accts, err := accountsOf(w.Config)
	if err != nil {
		return err
	}
	stores, err := tokenstore.Open(storeTimeout(stderr))
	if err != nil {
		return err
	}
	// Read before anything is removed: whether each token came from a
	// browser login decides which page revokes it.
	clientID := map[string]string{} // "" for a personal access token
	for _, a := range accts {
		if sec, _, err := stores.Get(a.name.String()); err == nil {
			clientID[a.name.String()] = sec.ClientID
		}
	}

	if err := cleanRemotes(w.Dir, accts, restore, stdout, stderr); err != nil {
		return err
	}
	if err := cleanWorkspaceConfig(w.Config, accts); err != nil {
		return err
	}
	if err := gitconfig.Global().UnsetAll(ws.IncludeKey(w.Dir)); err != nil {
		return err
	}
	out := ui.New(stdout)
	out.Done("removed the workspace "+ui.Path(w.Dir), "")

	// Tokens go last, once the workspace no longer counts as a user.
	rest, err := ws.List()
	if err != nil {
		return err
	}
	var failed []error
	for _, a := range accts {
		acct := a.name.String()
		if users := workspacesUsing(rest, a); len(users) > 0 {
			for i, u := range users {
				users[i] = "- " + ui.Path(u)
			}
			out.Info("kept the token of "+acct, "Still used by:\n"+strings.Join(users, "\n"))
			continue
		}
		where, err := deleteToken(stores, acct)
		if err != nil {
			failed = append(failed, fmt.Errorf("could not delete the token of %s: %w", acct, err))
			continue
		}
		if where != "" {
			place := tokenstore.Describe(where)
			if where == "file" {
				place = "a file"
			}
			out.Done("deleted the token of "+acct, "It was in "+place+".")
		}
		id := clientID[acct]
		revoke := ui.Code(a.adapter.RevokeURL(a.base, id != ""))
		if id != "" && id == a.adapter.BuiltinClientID(a.base) {
			cli := a.adapter.CLI().Name
			revoke += "\n" + fmt.Sprintf("deskhat logged in through %s's app, so revoking it also logs out %s.", cli, cli)
		}
		out.Info(fmt.Sprintf("to revoke deskhat's access as %s on %s, open:", a.name.Username, a.base.Host), revoke)
	}
	return errors.Join(failed...)
}

// workspacesUsing lists the workspaces whose config names the account.
func workspacesUsing(all []ws.Workspace, a workspaceAccount) []string {
	var dirs []string
	for _, w := range all {
		others, err := accountsOf(w.Config)
		if err != nil {
			continue
		}
		for _, o := range others {
			if o.name == a.name && o.base == a.base {
				dirs = append(dirs, w.Dir)
			}
		}
	}
	return dirs
}

// deleteToken removes the account's token from wherever it lives, and says
// where that was; "" when there was none.
func deleteToken(stores tokenstore.Stores, acct string) (string, error) {
	if stores.InFile(acct) {
		return "file", stores.File.Delete(acct)
	}
	if stores.OS == nil {
		return "", nil
	}
	if err := stores.OS.Check(); err != nil {
		if errors.Is(err, tokenstore.ErrUnavailable) {
			return "", nil
		}
		return "", err
	}
	if _, err := stores.OS.Get(acct); errors.Is(err, tokenstore.ErrNotFound) {
		return "", nil
	}
	return stores.OS.Kind(), stores.OS.Delete(acct)
}

// cleanWorkspaceConfig removes what setup wrote to the workspace config,
// leaving the user's own keys, and deletes the file once nothing is left.
func cleanWorkspaceConfig(path string, accts []workspaceAccount) error {
	cfg := gitconfig.File(path)
	for _, a := range accts {
		helper := " credential " + a.name.String()
		if err := cfg.RemoveValues("credential."+a.base.URL()+".helper", func(v string) bool {
			return v == "" || strings.HasSuffix(v, helper)
		}); err != nil {
			return err
		}
		rewrites := []string{"git@" + a.base.SSHHost() + ":", "ssh://git@" + a.base.SSHHost() + "/"}
		if err := cfg.RemoveValues("url."+a.base.URL()+"/.insteadOf", func(v string) bool {
			return slices.Contains(rewrites, v)
		}); err != nil {
			return err
		}
	}
	owned, err := cfg.GetRegexp(`^deskhat\.`)
	if err != nil {
		return err
	}
	keys := []string{"user.name", "user.email"}
	for _, e := range owned {
		keys = append(keys, e.Key)
	}
	for _, k := range keys {
		if err := cfg.UnsetAll(k); err != nil {
			return err
		}
	}
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) == "" {
		return os.Remove(path)
	}
	return nil
}

// cleanRemotes restores the remotes setup switched to HTTPS, when asked to
// on the command line or at a terminal prompt.
func cleanRemotes(dir string, accts []workspaceAccount, restore bool, stdout, stderr io.Writer) error {
	repos, err := remotes.Repos(dir)
	if err != nil {
		return err
	}
	out, warn := ui.New(stdout), ui.New(stderr)
	var recorded []remotes.Restored
	for _, repo := range repos {
		recs, err := remotes.Recorded(repo)
		if err != nil {
			warn.Warn("could not read the remotes of "+ui.Path(repo), err.Error())
			continue
		}
		recorded = append(recorded, recs...)
	}
	if len(recorded) == 0 {
		return nil
	}
	if !restore {
		var asked bool
		restore, asked = askYesNo(fmt.Sprintf("Setup switched %s to HTTPS. Restore the original? [y/N]", count(len(recorded), "remote URL")))
		if !asked {
			var cmds strings.Builder
			for _, r := range recorded {
				cmds.WriteString("\n" + ui.Code(fmt.Sprintf("git -C %s config remote.%s.%s %s", shellQuote(r.Repo), r.Remote, r.Key, shellQuote(r.Original))))
			}
			out.Info(count(len(recorded), "remote URL")+" left on HTTPS",
				"Next time, "+ui.Code("deskhat clean --restore-remotes")+" restores the originals. To restore them by hand:"+cmds.String())
			return nil
		}
		if !restore {
			return nil
		}
	}

	var switchers []*remotes.Switcher
	for _, a := range accts {
		switchers = append(switchers, &remotes.Switcher{Base: a.base})
	}
	for _, repo := range repos {
		done, err := remotes.Restore(repo, switchers...)
		for _, r := range done {
			rel, _ := filepath.Rel(dir, r.Repo)
			if r.Current != "" {
				warn.Warn(fmt.Sprintf("left the %s of %s in %s as it is", remoteKey(r.Key), r.Remote, ui.Path(rel)),
					"It changed since setup, to "+ui.Path(r.Current))
				continue
			}
			out.Done(fmt.Sprintf("restored the %s of %s in %s", remoteKey(r.Key), r.Remote, ui.Path(rel)), ui.Path(r.Original))
		}
		if err != nil {
			warn.Warn("could not restore the remotes of "+ui.Path(repo), err.Error())
		}
	}
	return nil
}

// remoteKey names a remote's git config key.
func remoteKey(key string) string {
	if strings.EqualFold(key, "pushurl") {
		return "push URL"
	}
	return "URL"
}

// count is a number with its noun, in the plural when needed.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// askYesNo asks on the terminal; asked is false when there is none.
func askYesNo(question string) (yes, asked bool) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false, false
	}
	defer tty.Close()
	ui.New(tty).Ask(question)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", true
}
