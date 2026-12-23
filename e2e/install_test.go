package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRelease serves a release the way GitHub Releases lays it out:
// <base>/<tag>/deskhat_<version>_linux_<arch> plus a checksums file. Each
// "binary" is a script that logs its arguments, so the test sees install.sh
// run deskhat shim install.
type fakeRelease struct {
	URL string
	dir string
}

func newFakeRelease(t *testing.T, tag string, corrupt string) fakeRelease {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, tag)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	version := strings.TrimPrefix(tag, "v")
	var sums strings.Builder
	for _, arch := range []string{"amd64", "arm64"} {
		name := "deskhat_" + version + "_linux_" + arch
		body := "#!/bin/sh\necho \"" + arch + " $*\" >> \"$HOME/deskhat-calls.log\"\n" +
			"[ \"$1\" = --version ] && echo 'deskhat " + tag + "'\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		if arch == corrupt {
			sum[0] ^= 0xff
		}
		sums.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "deskhat_"+version+"_checksums.txt"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(root)))
	t.Cleanup(srv.Close)
	return fakeRelease{URL: srv.URL, dir: dir}
}

// toolDir holds a fake uname (so the test can pose as any Linux machine),
// links to the real tools install.sh needs, and optionally secret-tool.
func toolDir(t *testing.T, machine string, withSecretTool bool) string {
	t.Helper()
	dir := t.TempDir()
	uname := "#!/bin/sh\ncase \"$1\" in -s) echo Linux;; -m) echo " + machine + ";; *) echo Linux;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "uname"), []byte(uname), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"sh", "bash", "curl", "mkdir", "mv", "rm", "chmod", "cat", "grep", "awk", "sed", "mktemp", "sha256sum", "shasum", "tr", "dirname", "perl"} {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(dir, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if withSecretTool {
		if err := os.WriteFile(filepath.Join(dir, "secret-tool"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runInstall(t *testing.T, home string, rel fakeRelease, tools string, extra ...string) result {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	script := readFile(t, filepath.Join(moduleRoot, "install.sh"))
	cmd := exec.Command(bash) // as with curl ... | bash
	cmd.Stdin = strings.NewReader(script)
	cmd.Dir = home
	cmd.Env = append([]string{
		"HOME=" + home,
		"PATH=" + tools,
		"DESKHAT_RELEASE_URL=" + rel.URL,
		"PROFILE=/dev/null",
	}, extra...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}
}

func TestInstallScriptInstallsVerifiedBinary(t *testing.T) {
	for _, c := range []struct{ machine, arch string }{{"x86_64", "amd64"}, {"aarch64", "arm64"}} {
		t.Run(c.machine, func(t *testing.T) {
			home := t.TempDir()
			rel := newFakeRelease(t, "v0.3.1", "")
			r := runInstall(t, home, rel, toolDir(t, c.machine, false), "DESKHAT_VERSION=v0.3.1")
			if r.Code != 0 {
				t.Fatalf("install.sh:\n%s", r)
			}
			bin := filepath.Join(home, ".local", "bin", "deskhat")
			fi, err := os.Stat(bin)
			if err != nil || fi.Mode()&0o111 == 0 {
				t.Fatalf("no executable deskhat in ~/.local/bin (%v)", err)
			}
			calls := readFile(t, filepath.Join(home, "deskhat-calls.log"))
			if !strings.Contains(calls, c.arch+" shim install") {
				t.Errorf("install.sh didn't run the %s binary's shim install; calls:\n%s", c.arch, calls)
			}
			if !strings.Contains(r.Stdout+r.Stderr, "secret-tool") || !strings.Contains(r.Stdout+r.Stderr, "libsecret") {
				t.Errorf("no warning about the missing secret-tool:\n%s", r)
			}
		})
	}
}

func TestInstallScriptRefusesChecksumMismatch(t *testing.T) {
	home := t.TempDir()
	rel := newFakeRelease(t, "v0.3.1", "amd64")
	r := runInstall(t, home, rel, toolDir(t, "x86_64", true), "DESKHAT_VERSION=v0.3.1")
	if r.Code == 0 || !strings.Contains(strings.ToLower(r.Stderr), "checksum") {
		t.Fatalf("a checksum mismatch should be refused:\n%s", r)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "deskhat")); err == nil {
		t.Errorf("a binary with a bad checksum was installed")
	}
	entries, _ := os.ReadDir(filepath.Join(home, ".local", "bin"))
	if len(entries) != 0 {
		t.Errorf("install.sh left files behind: %v", entries)
	}
}

func TestInstallScriptQuietWithSecretTool(t *testing.T) {
	home := t.TempDir()
	rel := newFakeRelease(t, "v0.3.1", "")
	r := runInstall(t, home, rel, toolDir(t, "x86_64", true), "DESKHAT_VERSION=v0.3.1")
	if r.Code != 0 || strings.Contains(r.Stdout+r.Stderr, "libsecret") {
		t.Errorf("with secret-tool present, no warning expected:\n%s", r)
	}
}

func TestInstallScriptRefusesUnsupportedMachine(t *testing.T) {
	home := t.TempDir()
	rel := newFakeRelease(t, "v0.3.1", "")
	r := runInstall(t, home, rel, toolDir(t, "riscv64", true), "DESKHAT_VERSION=v0.3.1")
	if r.Code == 0 || !strings.Contains(r.Stderr, "riscv64") {
		t.Errorf("an unsupported machine should be refused by name:\n%s", r)
	}
}

func TestInstallScriptIsPinnedToARelease(t *testing.T) {
	script := readFile(t, filepath.Join(moduleRoot, "install.sh"))
	if !strings.Contains(script, `DESKHAT_VERSION:-v`) {
		t.Errorf("install.sh has no pinned default version")
	}
	// The default comes from the tag the script is fetched at; the release
	// script rewrites it, so a missing DESKHAT_VERSION uses that default.
	home := t.TempDir()
	tag := pinnedTag(t, script)
	rel := newFakeRelease(t, tag, "")
	if r := runInstall(t, home, rel, toolDir(t, "x86_64", true)); r.Code != 0 {
		t.Fatalf("install.sh with the pinned default %s:\n%s", tag, r)
	}
}

func pinnedTag(t *testing.T, script string) string {
	t.Helper()
	i := strings.Index(script, "DESKHAT_VERSION:-")
	rest := script[i+len("DESKHAT_VERSION:-"):]
	return rest[:strings.IndexAny(rest, "}\"")]
}
