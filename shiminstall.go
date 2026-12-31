package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/ui"
)

const (
	profileStart = "# >>> deskhat >>>"
	profileEnd   = "# <<< deskhat <<<"
)

func runShimInstall(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		return usageError(stderr, "shim install", fmt.Sprintf("unexpected argument %q", args[0]))
	}
	if err := shimInstall(stdout, stderr); err != nil {
		ui.New(stderr).Fail(err)
		return 1
	}
	return 0
}

func shimInstall(stdout, stderr io.Writer) error {
	dir, err := shimDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	self, err := os.Executable() // as run, so a Homebrew upgrade keeps it valid
	if err != nil {
		return err
	}

	out, warn := ui.New(stdout), ui.New(stderr)
	installed := false
	for _, a := range service.All() {
		cli := a.CLI()
		real, err := findRealCLI(cli.Name, dir)
		if errors.Is(err, errNoCLI) {
			out.Info(cli.Name+" has no shim: it is not on PATH",
				"After installing it, run "+ui.Code("deskhat shim install")+" again.")
			continue
		}
		if err != nil {
			return err
		}
		if err := linkShim(filepath.Join(dir, cli.Name), self); err != nil {
			return err
		}
		installed = true
		version := ""
		if cli.MinOAuthVersion != "" {
			if v, err := cliVersion(real); err == nil {
				version = " " + v
			} else {
				warn.Warn(err.Error(), "")
			}
		}
		out.Done(cli.Name+version+" now runs through deskhat", "The real one is "+ui.Path(real))
	}
	if installed {
		out.Text("  The shims are in " + ui.Path(dir))
	}

	if err := editProfile(dir, stdout, stderr); err != nil {
		return err
	}
	if !firstOnPath(dir) {
		warn.Warn("the shims are not first on PATH in this shell, so gh and glab run without deskhat here",
			"Open a new shell, or run:\n"+ui.Code(fmt.Sprintf(`export PATH="%s:$PATH"`, dir)))
	}
	return nil
}

// linkShim points path at deskhat, replacing whatever was there.
func linkShim(path, target string) error {
	if cur, err := os.Readlink(path); err == nil && cur == target {
		return nil
	}
	if err := os.Remove(path); err != nil && !isNotExist(err) {
		return err
	}
	return os.Symlink(target, path)
}

func firstOnPath(dir string) bool {
	entries := filepath.SplitList(os.Getenv("PATH"))
	if len(entries) == 0 {
		return false
	}
	first := filepath.Clean(entries[0])
	if first == filepath.Clean(dir) {
		return true
	}
	a, err1 := filepath.EvalSymlinks(first)
	b, err2 := filepath.EvalSymlinks(dir)
	return err1 == nil && err2 == nil && a == b
}

// profilePath is the shell profile to edit: $PROFILE when set, else the rc
// file of $SHELL. skip is true for PROFILE=/dev/null; an empty path means no
// profile was found.
func profilePath() (path string, skip bool, err error) {
	if p := os.Getenv("PROFILE"); p != "" {
		return p, p == os.DevNull, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false, err
	}
	zshrc := filepath.Join(home, ".zshrc")
	if z := os.Getenv("ZDOTDIR"); filepath.IsAbs(z) {
		zshrc = filepath.Join(z, ".zshrc")
	}
	bashrc := filepath.Join(home, ".bashrc")
	switch filepath.Base(os.Getenv("SHELL")) {
	case "zsh":
		return zshrc, false, nil
	case "bash":
		return bashrc, false, nil
	}
	for _, p := range []string{zshrc, bashrc} {
		if _, err := os.Stat(p); err == nil {
			return p, false, nil
		}
	}
	return "", false, nil
}

// profileBlock puts the shim folder first on PATH, and ~/.local/bin on it
// when missing. Sourcing it twice changes nothing.
func profileBlock(dir string) string {
	home, _ := os.UserHomeDir()
	d := shellDouble(dir)
	if home != "" && strings.HasPrefix(dir, home+"/") {
		d = "$HOME/" + shellDouble(strings.TrimPrefix(dir, home+"/"))
	}
	return profileStart + "\n" +
		"# Added by deskhat shim install: puts deskhat's gh and glab shims first on PATH.\n" +
		`case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) PATH="$HOME/.local/bin:$PATH" ;; esac` + "\n" +
		`case ":$PATH:" in ":` + d + `:"*) ;; *) PATH="` + d + `:$PATH" ;; esac` + "\n" +
		"export PATH\n" +
		profileEnd + "\n"
}

// shellDouble escapes s for use inside double quotes.
func shellDouble(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`")
	return r.Replace(s)
}

func editProfile(dir string, stdout, stderr io.Writer) error {
	path, skip, err := profilePath()
	if err != nil {
		return err
	}
	block := profileBlock(dir)
	if skip {
		ui.New(stdout).Info("no shell profile changed, because PROFILE is /dev/null", "")
		return nil
	}
	if path == "" {
		lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
		for i, l := range lines {
			lines[i] = ui.Code(l)
		}
		ui.New(stderr).Warn("no ~/.zshrc or ~/.bashrc found", "Add these lines to your shell profile:\n"+strings.Join(lines, "\n"))
		return nil
	}

	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r // edit a dotfiles-managed profile where it really lives
	}
	old, err := os.ReadFile(path)
	if err != nil && !isNotExist(err) {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}

	text := string(old)
	var next, verb string
	start := strings.Index(text, profileStart)
	end := strings.Index(text, profileEnd)
	switch {
	case start >= 0 && end > start:
		end += len(profileEnd)
		if end < len(text) && text[end] == '\n' {
			end++
		}
		next = text[:start] + block + text[end:]
		verb = "Updated deskhat's PATH block in"
	default:
		next = text
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
		if next != "" {
			next += "\n"
		}
		next += block
		verb = "Added deskhat's PATH block to"
	}
	if next == text {
		ui.New(stdout).Done(ui.Path(path)+" already puts the shims first on PATH", "")
		return nil
	}
	if err := writeFileAtomic(path, []byte(next), mode); err != nil {
		return err
	}
	ui.New(stdout).Done(verb+" "+ui.Path(path), "Open a new shell to use it.")
	return nil
}

func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".deskhat-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
