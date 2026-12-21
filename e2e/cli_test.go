package e2e

import (
	"strings"
	"testing"
)

// commands are the user-facing commands from the spec, as typed after "deskhat".
var commands = [][]string{
	{"setup"},
	{"list"},
	{"clean"},
	{"doctor"},
	{"shim", "install"},
}

func TestVersion(t *testing.T) {
	e := newEnv(t)
	r := e.deskhat("--version")
	if r.Code != 0 || r.Stdout != "deskhat "+testVersion+"\n" {
		t.Fatalf("deskhat --version:\n%s", r)
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		r := e.deskhat(args...)
		if r.Code != 0 {
			t.Fatalf("deskhat %s:\n%s", strings.Join(args, " "), r)
		}
		for _, c := range commands {
			if !strings.Contains(r.Stdout, strings.Join(c, " ")) {
				t.Errorf("deskhat %s does not list %q:\n%s", strings.Join(args, " "), strings.Join(c, " "), r.Stdout)
			}
		}
	}
}

func TestPerCommandHelp(t *testing.T) {
	e := newEnv(t)
	for _, c := range append(commands, []string{"credential"}) {
		name := strings.Join(c, " ")
		for _, args := range [][]string{append(c, "--help"), append([]string{"help"}, c...)} {
			r := e.deskhat(args...)
			if r.Code != 0 || !strings.Contains(r.Stdout, "Usage: deskhat "+name) {
				t.Errorf("deskhat %s:\n%s", strings.Join(args, " "), r)
			}
		}
	}
}

func TestSetupHelpListsItsOptions(t *testing.T) {
	e := newEnv(t)
	r := e.deskhat("setup", "--help")
	for _, opt := range []string{"--gitlab", "--github", "-H", "--token-stdin", "--client-id", "--store", "-b"} {
		if !strings.Contains(r.Stdout, opt) {
			t.Errorf("setup --help does not mention %s:\n%s", opt, r.Stdout)
		}
	}
}

func TestUnimplementedCommandsSaySo(t *testing.T) {
	e := newEnv(t)
	for _, c := range [][]string{{"list"}, {"clean"}, {"doctor"}, {"shim", "install"}} {
		r := e.deskhat(c...)
		if r.Code != 1 || !strings.Contains(r.Stderr, "not implemented yet") {
			t.Errorf("deskhat %s:\n%s", strings.Join(c, " "), r)
		}
	}
}

func TestSetupNeedsAService(t *testing.T) {
	e := newEnv(t)
	dir := e.newWorkspaceDir("client")
	for _, args := range [][]string{{"setup"}, {"setup", "--gitlab", "--github"}} {
		r := e.deskhatWith(runOpts{Dir: dir}, args...)
		if r.Code != 1 || !strings.Contains(r.Stderr, "--gitlab") {
			t.Errorf("deskhat %s:\n%s", strings.Join(args, " "), r)
		}
	}
	if r := e.deskhatWith(runOpts{Dir: dir}, "setup", "--bogus"); r.Code != 2 {
		t.Errorf("an unknown setup option should be a usage error:\n%s", r)
	}
}

func TestUnknownCommandIsAUsageError(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{{"frobnicate"}, {"shim", "frobnicate"}, {}} {
		r := e.deskhat(args...)
		if r.Code != 2 || r.Stderr == "" {
			t.Errorf("deskhat %s:\n%s", strings.Join(args, " "), r)
		}
	}
}
