// Package e2e tests deskhat as a black box: it builds the deskhat executable,
// runs it as a subprocess with a temporary HOME, a scrubbed environment and
// fakes on PATH, and checks only what a user or git can observe.
package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// runTimeout bounds every subprocess a test runs.
const runTimeout = 30 * time.Second

// testVersion is stamped into the deskhat binary under test.
const testVersion = "v9.9.9-test"

// fakeNames are the names the fake binary is linked under.
var fakeNames = []string{
	"gh", "glab",
	"security", "secret-tool", "busctl",
	"ssh",
	"open", "xdg-open", "pbcopy",
}

var (
	deskhatBin string // absolute path of the deskhat binary under test
	fakeBinDir string // folder of links to the fake binary, first on PATH
	gitBinDir  string // folder holding only a link to the real git
	moduleRoot string
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	tmp, err := os.MkdirTemp("", "deskhat-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 1
	}
	defer os.RemoveAll(tmp)

	if err := buildBinaries(tmp); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 1
	}
	return m.Run()
}

func buildBinaries(tmp string) error {
	root, err := filepath.Abs("..")
	if err != nil {
		return err
	}
	moduleRoot = root

	deskhatBin = filepath.Join(tmp, "bin", "deskhat")
	if err := goBuild(deskhatBin, ".", "-ldflags", "-X main.version="+testVersion); err != nil {
		return err
	}

	fake := filepath.Join(tmp, "fake", "fake")
	if err := goBuild(fake, "./e2e/internal/fake"); err != nil {
		return err
	}
	fakeBinDir = filepath.Join(tmp, "fakebin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		return err
	}
	for _, name := range fakeNames {
		if err := os.Symlink(fake, filepath.Join(fakeBinDir, name)); err != nil {
			return err
		}
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("real git is required: %w", err)
	}
	gitBinDir = filepath.Join(tmp, "gitbin")
	if err := os.MkdirAll(gitBinDir, 0o755); err != nil {
		return err
	}
	return os.Symlink(realGit, filepath.Join(gitBinDir, "git"))
}

func goBuild(out, pkg string, flags ...string) error {
	args := append([]string{"build", "-o", out}, flags...)
	args = append(args, pkg)
	cmd := exec.Command("go", args...)
	cmd.Dir = moduleRoot
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if outb, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %v\n%s", pkg, err, outb)
	}
	return nil
}

var registerSourcesOnce sync.Once

// registerSources reads the module's Go sources from inside a test, so that
// go test's result cache notices when deskhat or the fake change. The
// binaries are built in a subprocess, which the cache cannot see.
func registerSources(t *testing.T) {
	registerSourcesOnce.Do(func() {
		err := filepath.WalkDir(moduleRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && path != moduleRoot && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			if !d.IsDir() && (strings.HasSuffix(path, ".go") || d.Name() == "go.mod") {
				_, err := os.ReadFile(path)
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatalf("reading module sources: %v", err)
		}
	})
}

// testEnv is one test's isolated world: its own HOME and its own fake state.
type testEnv struct {
	t       *testing.T
	Home    string
	fakeDir string // where the fake reads its scenario and writes its call log
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	registerSources(t)
	base := t.TempDir()
	e := &testEnv{
		t:       t,
		Home:    filepath.Join(base, "home"),
		fakeDir: filepath.Join(base, "fake"),
	}
	for _, d := range []string{e.Home, e.fakeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// environ is the whole environment a subprocess sees. Nothing is inherited
// from the test process, so GH_TOKEN, GITLAB_TOKEN, SSH_AUTH_SOCK and XDG_*
// never leak in.
func (e *testEnv) environ(extra []string) []string {
	env := []string{
		"HOME=" + e.Home,
		"PATH=" + fakeBinDir + string(os.PathListSeparator) + gitBinDir,
		"TMPDIR=" + os.TempDir(),
		"LANG=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"FAKE_STATE_DIR=" + e.fakeDir,
	}
	return append(env, extra...)
}

// runOpts adjusts one subprocess run.
type runOpts struct {
	Dir   string   // working folder; HOME when empty
	Stdin string   // standard input
	Env   []string // extra KEY=value entries
}

type result struct {
	Stdout, Stderr string
	Code           int
}

func (r result) String() string {
	return fmt.Sprintf("exit %d\nstdout:\n%s\nstderr:\n%s", r.Code, r.Stdout, r.Stderr)
}

// deskhat runs the deskhat binary under test.
func (e *testEnv) deskhat(args ...string) result {
	e.t.Helper()
	return e.runProgram(runOpts{}, deskhatBin, args...)
}

func (e *testEnv) deskhatWith(o runOpts, args ...string) result {
	e.t.Helper()
	return e.runProgram(o, deskhatBin, args...)
}

// run runs a program by name, found on the test PATH (fakes, then real git).
func (e *testEnv) run(o runOpts, name string, args ...string) result {
	e.t.Helper()
	for _, dir := range []string{fakeBinDir, gitBinDir} {
		p := filepath.Join(dir, name)
		if _, err := os.Lstat(p); err == nil {
			return e.runProgram(o, p, args...)
		}
	}
	e.t.Fatalf("%s is not on the test PATH", name)
	return result{}
}

func (e *testEnv) runProgram(o runOpts, path string, args ...string) result {
	e.t.Helper()
	cmd := exec.Command(path, args...)
	cmd.Env = e.environ(o.Env)
	cmd.Dir = o.Dir
	if cmd.Dir == "" {
		cmd.Dir = e.Home
	}
	cmd.Stdin = strings.NewReader(o.Stdin)
	// A new session has no controlling terminal, so nothing run here can
	// prompt on the developer's terminal: a prompt fails instead.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		e.t.Fatalf("starting %s: %v", filepath.Base(path), err)
	}
	timer := time.AfterFunc(runTimeout, func() { cmd.Process.Kill() })
	err := cmd.Wait()
	if !timer.Stop() {
		e.t.Fatalf("%s %q did not finish within %s (waiting on a prompt?)\nstdout:\n%s\nstderr:\n%s",
			filepath.Base(path), args, runTimeout, stdout.String(), stderr.String())
	}
	r := result{Stdout: stdout.String(), Stderr: stderr.String()}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		r.Code = exitErr.ExitCode()
	default:
		e.t.Fatalf("running %s: %v", filepath.Base(path), err)
	}
	return r
}

// scenario tells the fake how to answer. It is keyed by the name the fake
// was called as; each name has rules tried in order, and the first that
// matches answers. A call no rule matches exits 0 with no output.
type scenario map[string][]rule

type rule struct {
	ArgsPrefix    []string `json:"args_prefix,omitempty"`    // argv after the name starts with these
	StdinContains string   `json:"stdin_contains,omitempty"` // stdin contains this
	Stdout        string   `json:"stdout,omitempty"`
	Stderr        string   `json:"stderr,omitempty"`
	Exit          int      `json:"exit,omitempty"`
	SleepMS       int      `json:"sleep_ms,omitempty"` // wait before answering, for timeout tests
}

func (e *testEnv) writeScenario(s scenario) {
	e.t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.fakeDir, "scenario.json"), b, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// call is one logged run of the fake.
type call struct {
	Name  string   `json:"name"`
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
	Env   []string `json:"env"`
}

// calls returns every logged run of the fake, oldest first.
func (e *testEnv) calls() []call {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.fakeDir, "calls.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		e.t.Fatal(err)
	}
	var out []call
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var c call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			e.t.Fatalf("bad call log line %q: %v", line, err)
		}
		out = append(out, c)
	}
	return out
}

// callsWithSecretInArgv returns the calls whose argv contains secret.
func callsWithSecretInArgv(calls []call, secret string) []call {
	var out []call
	for _, c := range calls {
		for _, a := range c.Args {
			if strings.Contains(a, secret) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// assertNoSecretInArgv fails the test if any logged fake call carried secret
// on its command line.
func (e *testEnv) assertNoSecretInArgv(secret string) {
	e.t.Helper()
	if secret == "" {
		e.t.Fatal("assertNoSecretInArgv: empty secret matches everything")
	}
	for _, c := range callsWithSecretInArgv(e.calls(), secret) {
		e.t.Errorf("secret found on the command line of %s %q", c.Name, c.Args)
	}
}

func (c call) env(key string) (string, bool) {
	for _, kv := range c.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

// fakeSecrets returns what the fake security and secret-tool hold, keyed
// "keychain service=<s> account=<a>" or "secret-service <k>=<v> ...".
func (e *testEnv) fakeSecrets() map[string]string {
	e.t.Helper()
	secrets := map[string]string{}
	b, err := os.ReadFile(filepath.Join(e.fakeDir, "secrets.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return secrets
	}
	if err != nil {
		e.t.Fatal(err)
	}
	if err := json.Unmarshal(b, &secrets); err != nil {
		e.t.Fatal(err)
	}
	return secrets
}

// callsNamed returns the logged calls of one fake tool.
func (e *testEnv) callsNamed(name string) []call {
	e.t.Helper()
	var out []call
	for _, c := range e.calls() {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}
