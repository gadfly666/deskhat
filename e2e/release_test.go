package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// releaseRepo is a throwaway git repo holding the files the release script
// reads and edits, committed and clean.
func releaseRepo(t *testing.T, e *testEnv) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "deskhat")
	for _, f := range []string{"scripts/release.sh", "install.sh", "README.md", "packaging/homebrew/deskhat.rb", ".goreleaser.yaml"} {
		b, err := os.ReadFile(filepath.Join(moduleRoot, f))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(repo, f)
		os.MkdirAll(filepath.Dir(dst), 0o755)
		mode := os.FileMode(0o644)
		if strings.HasSuffix(f, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(dst, b, mode); err != nil {
			t.Fatal(err)
		}
	}
	e.git(e.Home, "init", "-q", "-b", "main", repo)
	e.git(repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "add", "-A")
	e.git(repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "init")
	return repo
}

func (e *testEnv) release(repo string, args ...string) result {
	e.t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		e.t.Skip("no bash")
	}
	return e.runProgram(runOpts{Dir: repo, Env: []string{"PATH=" + fakeBinDir + ":" + gitBinDir + ":/usr/bin:/bin"}},
		bash, append([]string{filepath.Join(repo, "scripts", "release.sh")}, args...)...)
}

func TestReleaseDryRunShowsEveryStepAndChangesNothing(t *testing.T) {
	e := newEnv(t)
	repo := releaseRepo(t, e)
	head := e.git(repo, "rev-parse", "HEAD")

	r := e.release(repo, "--dry-run", "v0.2.0")
	if r.Code != 0 {
		t.Fatalf("release.sh --dry-run:\n%s", r)
	}
	for _, step := range []string{
		"go test ./...",
		"install.sh",
		"README.md",
		"git commit",
		"git tag -a v0.2.0",
		"git push",
		"gh auth token",
		"goreleaser release --clean",
		"releases/download/v0.2.0/deskhat_0.2.0_checksums.txt",
		"Casks/deskhat.rb",
	} {
		if !strings.Contains(r.Stdout, step) {
			t.Errorf("dry run doesn't show %q:\n%s", step, r.Stdout)
		}
	}
	if tags := e.git(repo, "tag"); tags != "" {
		t.Errorf("dry run created tags: %q", tags)
	}
	if after := e.git(repo, "rev-parse", "HEAD"); after != head {
		t.Errorf("dry run committed")
	}
	if st := e.git(repo, "status", "--porcelain"); st != "" {
		t.Errorf("dry run changed files:\n%s", st)
	}
	for _, c := range e.calls() {
		if c.Name == "gh" {
			t.Errorf("dry run ran gh %v", c.Args)
		}
	}
}

func TestReleaseRefusesDirtyTreeAndBadVersion(t *testing.T) {
	e := newEnv(t)
	repo := releaseRepo(t, e)

	if r := e.release(repo, "--dry-run", "0.2"); r.Code == 0 || !strings.Contains(r.Stderr, "vMAJOR.MINOR.PATCH") {
		t.Errorf("a bad version should be refused:\n%s", r)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := e.release(repo, "--dry-run", "v0.2.0"); r.Code == 0 || !strings.Contains(r.Stderr, "uncommitted") {
		t.Errorf("a dirty tree should be refused:\n%s", r)
	}
}

func TestReleaseRefusesExistingTag(t *testing.T) {
	e := newEnv(t)
	repo := releaseRepo(t, e)
	e.git(repo, "tag", "v0.2.0")
	if r := e.release(repo, "--dry-run", "v0.2.0"); r.Code == 0 || !strings.Contains(r.Stderr, "exists") {
		t.Errorf("an existing tag should be refused:\n%s", r)
	}
}

func TestCaskInstallsPrebuiltMacBinaries(t *testing.T) {
	c := readFile(t, filepath.Join(moduleRoot, "packaging", "homebrew", "deskhat.rb"))
	for _, want := range []string{
		`cask "deskhat" do`,
		`arch arm: "arm64", intel: "amd64"`,
		`url "https://github.com/gadfly666/deskhat/releases/download/v#{version}/deskhat_#{version}_darwin_#{arch}"`,
		`binary "deskhat_#{version}_darwin_#{arch}", target: "deskhat"`,
		"com.apple.quarantine",
		"deskhat shim install",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("cask lacks %q", want)
		}
	}
	if strings.Contains(c, `depends_on "go"`) {
		t.Errorf("the cask must not build from source")
	}
	g := readFile(t, filepath.Join(moduleRoot, ".goreleaser.yaml"))
	if !strings.Contains(g, "goos: [linux, darwin]") {
		t.Errorf(".goreleaser.yaml doesn't build macOS binaries")
	}
}

// TestReleaseRunsEveryStep runs a real release against local stand-ins: a
// bare origin, a tap clone, and fake go, goreleaser and curl. It checks the
// pinning, the tag, the push, the formula and that the token stays off
// every command line.
func TestReleaseRunsEveryStep(t *testing.T) {
	e := newEnv(t)
	repo := releaseRepo(t, e)
	base := filepath.Dir(repo)
	origin := filepath.Join(base, "origin.git")
	e.git(base, "init", "-q", "--bare", origin)
	e.git(repo, "remote", "add", "origin", origin)
	e.git(repo, "push", "-q", "origin", "main")

	tapOrigin := filepath.Join(base, "tap.git")
	e.git(base, "init", "-q", "--bare", tapOrigin)
	tap := filepath.Join(base, "homebrew-tap")
	e.git(base, "clone", "-q", tapOrigin, tap)
	os.WriteFile(filepath.Join(tap, "README.md"), []byte("tap\n"), 0o644)
	os.MkdirAll(filepath.Join(tap, "Formula"), 0o755)
	os.WriteFile(filepath.Join(tap, "Formula", "deskhat.rb"), []byte("class Deskhat < Formula\nend\n"), 0o644)
	e.git(tap, "add", "-A")
	e.git(tap, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init")
	e.git(tap, "push", "-q", "origin", "HEAD")

	const token = "gho_release_token_123456"
	e.writeScenario(scenario{"gh": {{ArgsPrefix: []string{"auth", "token"}, Stdout: token + "\n"}}})
	stand := t.TempDir()
	log := filepath.Join(base, "stand-ins.log")
	for name, body := range map[string]string{
		"go":         "echo \"go $*\" >> '" + log + "'\n",
		"goreleaser": "echo \"goreleaser $* token=${GITHUB_TOKEN:+set}\" >> '" + log + "'\n",
		"curl":       "echo \"curl $*\" >> '" + log + "'\ncat '" + filepath.Join(stand, "checksums.txt") + "'\n",
	} {
		os.WriteFile(filepath.Join(stand, name), []byte("#!/bin/sh\n"+body), 0o755)
	}
	armSum, intelSum := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	os.WriteFile(filepath.Join(stand, "checksums.txt"), []byte(
		strings.Repeat("c3", 32)+"  deskhat_0.2.0_linux_amd64\n"+
			intelSum+"  deskhat_0.2.0_darwin_amd64\n"+
			armSum+"  deskhat_0.2.0_darwin_arm64\n"), 0o644)
	path := "PATH=" + stand + ":" + fakeBinDir + ":" + gitBinDir + ":/usr/bin:/bin"
	env := []string{path, "TAP_DIR=" + tap, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
	r := e.runProgram(runOpts{Dir: repo, Env: env}, "/bin/bash", filepath.Join(repo, "scripts", "release.sh"), "v0.2.0")
	if r.Code != 0 {
		t.Fatalf("release.sh:\n%s", r)
	}

	if !strings.Contains(readFile(t, filepath.Join(repo, "install.sh")), "DESKHAT_VERSION:-v0.2.0}") {
		t.Errorf("install.sh isn't pinned to v0.2.0")
	}
	if !strings.Contains(readFile(t, filepath.Join(repo, "README.md")), "gadfly666/deskhat/v0.2.0/install.sh") {
		t.Errorf("README's install line isn't pinned to v0.2.0")
	}
	if got := e.git(repo, "log", "-1", "--format=%s"); strings.TrimSpace(got) != "chore(release): v0.2.0" {
		t.Errorf("release commit subject %q", got)
	}
	if tags := e.git(origin, "tag"); strings.TrimSpace(tags) != "v0.2.0" {
		t.Errorf("origin tags: %q", tags)
	}
	if e.git(origin, "rev-parse", "main") != e.git(repo, "rev-parse", "HEAD") {
		t.Errorf("main wasn't pushed")
	}
	stands := readFile(t, log)
	for _, want := range []string{"go test ./...", "goreleaser release --clean token=set", "curl -fsSL https://github.com/gadfly666/deskhat/releases/download/v0.2.0/deskhat_0.2.0_checksums.txt"} {
		if !strings.Contains(stands, want) {
			t.Errorf("stand-ins didn't see %q:\n%s", want, stands)
		}
	}

	cask := e.git(tapOrigin, "show", "HEAD:Casks/deskhat.rb")
	for _, want := range []string{`version "0.2.0"`, `arm:   "` + armSum + `"`, `intel: "` + intelSum + `"`, "deskhat shim install"} {
		if !strings.Contains(cask, want) {
			t.Errorf("pushed cask lacks %q:\n%s", want, cask)
		}
	}
	if files := e.git(tapOrigin, "ls-tree", "-r", "--name-only", "HEAD"); strings.Contains(files, "Formula/deskhat.rb") {
		t.Errorf("the old formula is still in the tap:\n%s", files)
	}
	if strings.Contains(stands+r.Stdout+r.Stderr, token) {
		t.Errorf("the token leaked into output or a command line")
	}
	e.assertNoSecretInArgv(token)
}

func TestReleaseFailsWithoutAMacChecksum(t *testing.T) {
	e := newEnv(t)
	repo := releaseRepo(t, e)
	base := filepath.Dir(repo)
	origin := filepath.Join(base, "origin.git")
	e.git(base, "init", "-q", "--bare", origin)
	e.git(repo, "remote", "add", "origin", origin)
	tap := filepath.Join(base, "homebrew-tap")
	e.git(base, "init", "-q", tap)

	e.writeScenario(scenario{"gh": {{ArgsPrefix: []string{"auth", "token"}, Stdout: "gho_x\n"}}})
	stand := t.TempDir()
	for name, body := range map[string]string{
		"go":         "true\n",
		"goreleaser": "true\n",
		"curl":       "echo '" + strings.Repeat("c3", 32) + "  deskhat_0.2.0_linux_amd64'\n",
	} {
		os.WriteFile(filepath.Join(stand, name), []byte("#!/bin/sh\n"+body), 0o755)
	}
	env := []string{"PATH=" + stand + ":" + fakeBinDir + ":" + gitBinDir + ":/usr/bin:/bin", "TAP_DIR=" + tap,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
	r := e.runProgram(runOpts{Dir: repo, Env: env}, "/bin/bash", filepath.Join(repo, "scripts", "release.sh"), "v0.2.0")
	if r.Code == 0 || !strings.Contains(r.Stderr, "darwin_arm64") {
		t.Errorf("a release without macOS checksums should fail and name the missing binary:\n%s", r)
	}
	if _, err := os.Stat(filepath.Join(tap, "Casks", "deskhat.rb")); err == nil {
		t.Errorf("a cask was written without checksums")
	}
}
