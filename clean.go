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
	ws "github.com/gadfly666/deskhat/internal/workspace"
)

func runClean(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	fs.SetOutput(stderr)
	restore := fs.Bool("restore-remotes", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "deskhat clean: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if err := clean(*restore, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "deskhat clean: %v\n", err)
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
		return fmt.Errorf("%s is not in a workspace; run deskhat clean inside the workspace to remove", cwd)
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
	browserLogin := map[string]bool{}
	for _, a := range accts {
		if sec, _, err := stores.Get(a.name.String()); err == nil {
			browserLogin[a.name.String()] = sec.ClientID != ""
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
	fmt.Fprintf(stdout, "Removed the workspace %s.\n", w.Dir)

	// Tokens go last, once the workspace no longer counts as a user.
	rest, err := ws.List()
	if err != nil {
		return err
	}
	var failed []error
	for _, a := range accts {
		acct := a.name.String()
		if users := workspacesUsing(rest, a); len(users) > 0 {
			fmt.Fprintf(stdout, "Kept the token of %s: still used by %s.\n", acct, strings.Join(users, ", "))
			continue
		}
		where, err := deleteToken(stores, acct)
		if err != nil {
			failed = append(failed, fmt.Errorf("could not delete the token of %s: %w", acct, err))
			continue
		}
		if where != "" {
			fmt.Fprintf(stdout, "Deleted the token of %s from %s.\n", acct, tokenstore.Describe(where))
		}
		fmt.Fprintf(stdout, "To revoke deskhat's access as %s on %s, open %s\n",
			a.name.Username, a.base.Host, a.adapter.RevokeURL(a.base, browserLogin[acct]))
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
	var recorded []remotes.Restored
	for _, repo := range repos {
		recs, err := remotes.Recorded(repo)
		if err != nil {
			fmt.Fprintf(stderr, "deskhat: warning: %s: %v\n", repo, err)
			continue
		}
		recorded = append(recorded, recs...)
	}
	if len(recorded) == 0 {
		return nil
	}
	if !restore {
		var asked bool
		restore, asked = askYesNo(fmt.Sprintf("Restore the original URLs of %d remote URL(s) that setup switched to HTTPS? [y/N] ", len(recorded)))
		if !asked {
			fmt.Fprintf(stdout, "%d remote URL(s) stay on the HTTPS URLs setup gave them (run clean with --restore-remotes to restore them). To restore them by hand:\n", len(recorded))
			for _, r := range recorded {
				fmt.Fprintf(stdout, "  git -C %s config remote.%s.%s %s\n", shellQuote(r.Repo), r.Remote, r.Key, shellQuote(r.Original))
			}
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
				fmt.Fprintf(stderr, "deskhat: left %s remote %s (%s) as it is: it changed since setup to %s\n", rel, r.Remote, r.Key, r.Current)
				continue
			}
			fmt.Fprintf(stdout, "Restored %s remote %s (%s) to %s\n", rel, r.Remote, r.Key, r.Original)
		}
		if err != nil {
			fmt.Fprintf(stderr, "deskhat: warning: %s: %v\n", repo, err)
		}
	}
	return nil
}

// askYesNo asks on the terminal; asked is false when there is none.
func askYesNo(question string) (yes, asked bool) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false, false
	}
	defer tty.Close()
	fmt.Fprint(tty, question)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", true
}
