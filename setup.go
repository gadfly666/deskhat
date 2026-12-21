package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/gitconfig"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
)

// workspaceConfigName is the git config file setup writes in a workspace.
const workspaceConfigName = ".gitconfig"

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
	fs.StringVar(&o.store, "store", "os", "")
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
		return errors.New("--github is not implemented yet")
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
	case "file":
	case "os":
		return errors.New("the OS secret store is not implemented yet; use --store file")
	default:
		return fmt.Errorf("--store must be os or file, not %q", o.store)
	}
	if !o.tokenStdin {
		return errors.New("browser login is not implemented yet; use --token-stdin")
	}

	workspace, err := workspaceFolder()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding deskhat's own path: %w", err)
	}

	token, err := readToken(stdin)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	user, err := adapter.WhoAmI(ctx, base, token)
	if errors.Is(err, service.ErrTokenRejected) {
		return fmt.Errorf("%s rejected the token; check that it is valid and has the api scope", base.Host)
	}
	if err != nil {
		return fmt.Errorf("asking %s who the token belongs to: %w", base.Host, err)
	}
	if user.Email == "" {
		return fmt.Errorf("%s did not give an email for %s, so commits can't be attributed", base.Host, user.Username)
	}
	name := account.Name{Service: svcName, Host: base.Host, Username: user.Username}

	dir, err := tokenstore.DefaultFileDir()
	if err != nil {
		return err
	}
	store := tokenstore.File{Dir: dir}
	if err := store.Set(name.String(), tokenstore.Secret{Token: token}); err != nil {
		return fmt.Errorf("storing the token: %w", err)
	}

	cfgPath := filepath.Join(workspace, workspaceConfigName)
	if err := writeWorkspaceConfig(gitconfig.File(cfgPath), self, base, name, user); err != nil {
		return err
	}
	if err := gitconfig.Global().Set("includeIf.gitdir:"+workspace+"/.path", cfgPath); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "Workspace %s now uses %s account %s on %s.\n", workspace, svcName, user.Username, base.Host)
	fmt.Fprintf(stdout, "Token stored in the file %s.\n", store.Path(name.String()))
	return nil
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
		func() error { return cfg.UnsetAll(helperKey) },
		func() error { return cfg.Add(helperKey, "") },
		func() error { return cfg.Add(helperKey, "!"+shellQuote(self)+" credential "+name.String()) },
		// SSH-style URLs for the host go over HTTPS instead, so pasted
		// git@host: URLs use the account too.
		func() error { return cfg.UnsetAll(rewriteKey) },
		func() error { return cfg.Add(rewriteKey, "git@"+base.SSHHost()+":") },
		func() error { return cfg.Add(rewriteKey, "ssh://git@"+base.SSHHost()+"/") },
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
