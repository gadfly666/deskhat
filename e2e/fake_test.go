package e2e

import (
	"reflect"
	"strings"
	"testing"
)

func TestFakeLogsArgvAndStdinAndFollowsScenario(t *testing.T) {
	e := newEnv(t)
	e.writeScenario(scenario{
		"security": {
			{ArgsPrefix: []string{"-i"}, StdinContains: "find-generic-password", Stdout: "locked\n", Stderr: "keychain locked\n", Exit: 36},
			{ArgsPrefix: []string{"-i"}, Stdout: "ok\n"},
		},
	})

	r := e.run(runOpts{Stdin: "find-generic-password -s deskhat\n"}, "security", "-i")
	if r.Code != 36 || r.Stdout != "locked\n" || r.Stderr != "keychain locked\n" {
		t.Fatalf("first rule not followed:\n%s", r)
	}
	r = e.run(runOpts{Stdin: "add-generic-password\n"}, "security", "-i")
	if r.Code != 0 || r.Stdout != "ok\n" {
		t.Fatalf("second rule not followed:\n%s", r)
	}
	r = e.run(runOpts{}, "gh", "auth", "status")
	if r.Code != 0 || r.Stdout != "" || r.Stderr != "" {
		t.Fatalf("a call with no matching rule should exit 0 silently:\n%s", r)
	}

	calls := e.calls()
	if len(calls) != 3 {
		t.Fatalf("want 3 logged calls, got %d: %+v", len(calls), calls)
	}
	want := []struct {
		name  string
		args  []string
		stdin string
	}{
		{"security", []string{"-i"}, "find-generic-password -s deskhat\n"},
		{"security", []string{"-i"}, "add-generic-password\n"},
		{"gh", []string{"auth", "status"}, ""},
	}
	for i, w := range want {
		c := calls[i]
		if c.Name != w.name || !reflect.DeepEqual(c.Args, w.args) || c.Stdin != w.stdin {
			t.Errorf("call %d: got %s %q stdin %q, want %s %q stdin %q", i, c.Name, c.Args, c.Stdin, w.name, w.args, w.stdin)
		}
	}
}

func TestFakeAnswersUnderEveryName(t *testing.T) {
	e := newEnv(t)
	s := scenario{}
	for _, name := range fakeNames {
		s[name] = []rule{{ArgsPrefix: []string{"--probe"}}}
	}
	e.writeScenario(s)
	for _, name := range fakeNames {
		if r := e.run(runOpts{}, name, "--probe"); r.Code != 0 {
			t.Errorf("%s: %s", name, r)
		}
	}
	calls := e.calls()
	if len(calls) != len(fakeNames) {
		t.Fatalf("want %d calls, got %d", len(fakeNames), len(calls))
	}
	for i, name := range fakeNames {
		if calls[i].Name != name {
			t.Errorf("call %d logged as %q, want %q", i, calls[i].Name, name)
		}
	}
}

func TestEnvironmentIsScrubbed(t *testing.T) {
	for _, kv := range []string{"GH_TOKEN=leak", "GITLAB_TOKEN=leak", "SSH_AUTH_SOCK=/leak", "XDG_DATA_HOME=/leak"} {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	e := newEnv(t)
	e.run(runOpts{}, "gh", "api", "user")

	c := e.calls()[0]
	for _, kv := range c.Env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GH_TOKEN" || k == "GITLAB_TOKEN" || k == "SSH_AUTH_SOCK" || strings.HasPrefix(k, "XDG_") {
			t.Errorf("inherited %s reached the subprocess", kv)
		}
	}
	if home, _ := c.env("HOME"); home != e.Home {
		t.Errorf("HOME = %q, want the test's temporary home %q", home, e.Home)
	}
}

func TestRealGitIsOnPath(t *testing.T) {
	e := newEnv(t)
	r := e.run(runOpts{}, "git", "--version")
	if r.Code != 0 || !strings.HasPrefix(r.Stdout, "git version ") {
		t.Fatalf("git --version:\n%s", r)
	}
}

func TestNoSecretInArgvCheck(t *testing.T) {
	e := newEnv(t)
	const secret = "glpat-s3cret"
	e.run(runOpts{Stdin: secret}, "secret-tool", "store", "--label", "deskhat")
	if got := callsWithSecretInArgv(e.calls(), secret); len(got) != 0 {
		t.Fatalf("a secret on stdin was reported as on argv: %+v", got)
	}
	e.assertNoSecretInArgv(secret)

	e.run(runOpts{}, "secret-tool", "store", "--password="+secret)
	if got := callsWithSecretInArgv(e.calls(), secret); len(got) != 1 || got[0].Args[1] != "--password="+secret {
		t.Fatalf("a secret on argv was not found: %+v", got)
	}
}
