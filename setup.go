package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/remotes"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
	ws "github.com/gadfly666/deskhat/internal/workspace"
)

type setupOptions struct {
	gitlab, github bool
	host           string
	tokenStdin     bool
	clientID       string
	store          string
	browser        string
}

func runSetup(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deskhat setup", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o setupOptions
	fs.BoolVar(&o.gitlab, "gitlab", false, "")
	fs.BoolVar(&o.github, "github", false, "")
	fs.StringVar(&o.host, "H", "", "")
	fs.BoolVar(&o.tokenStdin, "token-stdin", false, "")
	fs.StringVar(&o.clientID, "client-id", "", "")
	fs.StringVar(&o.store, "store", "", "") // "" keeps the current place, else the OS store
	fs.StringVar(&o.browser, "b", "", "")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "deskhat setup: %v\nRun 'deskhat setup --help' for the options.\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "deskhat setup: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if err := setup(o, stdin, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "deskhat setup: %v\n", err)
		return 1
	}
	return 0
}

func setup(o setupOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	var svcName string
	switch {
	case o.gitlab && o.github:
		return errors.New("choose one of --gitlab and --github")
	case o.gitlab:
		svcName = "gitlab"
	case o.github:
		svcName = "github"
	default:
		return errors.New("choose a service with --gitlab or --github")
	}
	adapter, _ := service.Lookup(svcName)

	host := o.host
	if host == "" {
		host = adapter.DefaultHost()
	}
	base, err := account.ParseBase(host)
	if err != nil {
		return err
	}

	switch o.store {
	case "", "os", "file":
	default:
		return fmt.Errorf("--store must be os or file, not %q", o.store)
	}

	workspace, err := workspaceFolder()
	if err != nil {
		return err
	}
	existing, err := ws.List()
	if err != nil {
		return fmt.Errorf("reading existing workspaces: %w", err)
	}
	if err := ws.CheckNesting(workspace, existing); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding deskhat's own path: %w", err)
	}

	stores, err := tokenstore.Open(storeTimeout(stderr))
	if err != nil {
		return err
	}

	secret, user, err := login(o, adapter, base, workspace, stores, stdin, stderr)
	if err != nil {
		return err
	}
	if user.Email == "" {
		if user.FallbackEmail == "" {
			return fmt.Errorf("%s did not give an email for %s, so commits can't be attributed", base.Host, user.Username)
		}
		user.Email = chooseEmail(base, user, stderr)
	}
	name := account.Name{Service: svcName, Host: base.Host, Username: user.Username}

	where, err := storeToken(stores, o.store, name.String(), secret, stderr)
	if err != nil {
		return err
	}

	cfgPath := filepath.Join(workspace, ws.ConfigName)
	if err := writeWorkspaceConfig(gitconfig.File(cfgPath), self, base, name, user); err != nil {
		return err
	}
	if err := gitconfig.Global().Set(ws.IncludeKey(workspace), cfgPath); err != nil {
		return err
	}

	switchRemotes(workspace, base, stdout, stderr)

	fmt.Fprintf(stdout, "Workspace %s now uses %s account %s on %s.\n", workspace, svcName, user.Username, base.Host)
	fmt.Fprintf(stdout, "Token stored in %s.\n", where)
	return nil
}

// switchRemotes moves the SSH remotes of the workspace's repos to HTTPS. A
// repo it can't change gets a warning; setup still succeeds.
func switchRemotes(workspace string, base account.Base, stdout, stderr io.Writer) {
	repos, err := remotes.Repos(workspace)
	if err != nil {
		fmt.Fprintf(stderr, "deskhat: warning: looking for repos in %s: %v\n", workspace, err)
		return
	}
	sw := &remotes.Switcher{Base: base}
	for _, repo := range repos {
		changes, err := sw.Switch(repo)
		for _, c := range changes {
			fmt.Fprintf(stdout, "%s: remote %s %s %s -> %s\n", c.Repo, c.Remote, c.Key, c.From, c.To)
		}
		if err != nil {
			fmt.Fprintf(stderr, "deskhat: warning: switching the remotes of %s: %v\n", repo, err)
		}
	}
}

// writeWorkspaceConfig writes deskhat's keys one at a time, so any other
// key in the file survives.
func writeWorkspaceConfig(cfg gitconfig.Config, self string, base account.Base, name account.Name, user service.User) error {
	helperKey := "credential." + base.URL() + ".helper"
	rewriteKey := "url." + base.URL() + "/.insteadOf"
	steps := []func() error{
		func() error { return cfg.Set("user.name", user.Name) },
		func() error { return cfg.Set("user.email", user.Email) },
		// An empty helper first clears any global helper for this host.
		func() error {
			return cfg.SetAll(helperKey, []string{"", "!" + shellQuote(self) + " credential " + name.String()})
		},
		// SSH-style URLs for the host go over HTTPS instead, so pasted
		// git@host: URLs use the account too.
		func() error {
			return cfg.SetAll(rewriteKey, []string{"git@" + base.SSHHost() + ":", "ssh://git@" + base.SSHHost() + "/"})
		},
		func() error { return cfg.Set("deskhat."+name.Service+".url", base.URL()) },
		func() error { return cfg.Set("deskhat."+name.Service+".account", name.Username) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// chooseEmail picks a commit email for an account whose email is private.
// On a terminal it offers the fallback (noreply) address or takes another;
// otherwise it uses the fallback and says so.
func chooseEmail(base account.Base, user service.User, stderr io.Writer) string {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintf(stderr, "%s keeps %s's email private; commits will use the noreply address %s.\n"+
			"To use another address, run: git config --file <workspace>/.gitconfig user.email <address>\n",
			base.Host, user.Username, user.FallbackEmail)
		return user.FallbackEmail
	}
	defer tty.Close()
	fmt.Fprintf(tty, "%s keeps %s's email private.\nCommit email [%s]: ", base.Host, user.Username, user.FallbackEmail)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	if email := strings.TrimSpace(line); email != "" {
		return email
	}
	fmt.Fprintf(stderr, "Commits will use the noreply address %s.\n", user.FallbackEmail)
	return user.FallbackEmail
}

// workspaceFolder is the current folder, symlinks resolved, refused when it
// is inside a git repo.
func workspaceFolder() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	wd, err = filepath.EvalSymlinks(wd)
	if err != nil {
		return "", err
	}
	if repo, ok := insideRepo(wd); ok {
		return "", fmt.Errorf("%s is inside the git repo %s; run setup in the workspace folder that holds your repos", wd, repo)
	}
	return wd, nil
}

func insideRepo(dir string) (string, bool) {
	cmd := exec.Command("git", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		// Inside a .git folder --show-toplevel fails; ask for the git dir alone.
		cmd = exec.Command("git", "rev-parse", "--path-format=absolute", "--git-dir")
		cmd.Dir = dir
		out.Reset()
		cmd.Stdout = &out
		if cmd.Run() != nil {
			return "", false
		}
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	return first, true
}

func readToken(stdin io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
	if err != nil {
		return "", fmt.Errorf("reading the token from standard input: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", errors.New("no token on standard input")
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("standard input should hold one token and nothing else")
	}
	return token, nil
}

// shellQuote quotes s for the POSIX shell git runs helpers with.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
