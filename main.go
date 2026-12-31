// Command deskhat gives each workspace folder its own account on a git
// hosting service, so git and the service's CLI act as that account anywhere
// inside the folder.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/ui"
)

// version is stamped at build time with -ldflags "-X main.version=<tag>".
var version = "dev"

// command is one deskhat command, named by the words typed after "deskhat".
type command struct {
	name     string
	summary  string
	usage    string // arguments after the name, for the usage line
	help     string // what it does, in a paragraph; may be empty
	flags    [][2]string
	examples []example
	internal bool // left out of the command list in deskhat --help
	run      func(args []string, stdin io.Reader, stdout, stderr io.Writer) int
}

type example struct{ about, command string }

var jsonOption = [][2]string{{"--json", "Print machine-readable output"}}

var commands = []command{
	{
		name:    "setup",
		summary: "Assign an account to the current workspace folder",
		usage:   "(--gitlab | --github) [flags]",
		help: "Run it in a workspace folder. It logs in to the service, or reads a token from standard input, " +
			"and makes every repo under the folder use that account for git over HTTPS and for the service's CLI.",
		flags: [][2]string{
			{"--gitlab", "Use GitLab (default host gitlab.com)"},
			{"--github", "Use GitHub (default host github.com)"},
			{"-H <host-or-url>", "A self-hosted host, or a full base URL with scheme and port"},
			{"--client-id <id>", "Client ID of your own OAuth app, for browser login. Required the first time on every host " +
				"except gitlab.com and github.com, then remembered for that host"},
			{"--token-stdin", "Read a personal access token from standard input instead of logging in through the browser"},
			{"--store <os|file>", "Keep the token in the OS secret store (default) or in a file readable only by you"},
			{"-b <browser>", "The browser to open for the login (macOS only)"},
		},
		examples: []example{
			{"Log in to gitlab.com through the browser", "deskhat setup --gitlab"},
			{"Log in to a self-hosted GitLab with your own OAuth app", "deskhat setup --gitlab -H gitlab.example.com --client-id <id>"},
			{"Use a personal access token", "deskhat setup --github --token-stdin < token.txt"},
		},
		run: runSetup,
	},
	{
		name:    "list",
		summary: "Show every workspace with its service, host, account and token store",
		usage:   "[--json]",
		flags:   jsonOption,
		examples: []example{
			{"Print the workspace folders only", "deskhat list --json | jq -r '.workspaces[].path'"},
		},
		run: runList,
	},
	{
		name:    "doctor",
		summary: "Check every workspace and exit non-zero if something is wrong",
		usage:   "[--json]",
		help: "Checks each workspace's token, commit identity, remotes, shims, token store and service CLI. " +
			"Tokens never appear in the output.",
		flags: jsonOption,
		examples: []example{
			{"Print only what is wrong", "deskhat doctor --json | jq '.checks[] | select(.status == \"fail\")'"},
		},
		run: runDoctor,
	},
	{
		name:    "clean",
		summary: "Remove the current workspace's configuration",
		usage:   "[--restore-remotes]",
		help: "Removes the workspace's configuration, and the account's stored token once no other workspace uses it. " +
			"Offers to restore the remotes' original URLs, and says how to revoke the account's access on the service.",
		flags: [][2]string{
			{"--restore-remotes", "Restore the remotes setup switched to HTTPS without asking"},
		},
		examples: []example{
			{"Remove the workspace and put its SSH remotes back", "deskhat clean --restore-remotes"},
		},
		run: runClean,
	},
	{
		name:    "shim install",
		summary: "Put the gh and glab shims first on PATH",
		help: "Creates a shim for each service CLI it finds and adds the shim folder to the front of PATH in your shell profile. " +
			"Set PROFILE=/dev/null to skip the profile edit.",
		examples: []example{
			{"Create the shims without editing your shell profile", "PROFILE=/dev/null deskhat shim install"},
		},
		run: runShimInstall,
	},
	{
		name:     "credential",
		summary:  "Git credential helper (called by git, not by hand)",
		usage:    "<service>:<host>:<username> (get | store | erase)",
		help:     "Speaks git's credential protocol for one account.",
		internal: true,
		run:      runCredential,
	},
}

func main() {
	// Run through a shim, deskhat is named after the service CLI it stands in for.
	if a, ok := service.ByCLI(filepath.Base(os.Args[0])); ok {
		os.Exit(runShim(a, os.Args[1:], os.Stderr))
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeUsage(stderr)
		return 2
	}
	switch args[0] {
	case "--version":
		fmt.Fprintf(stdout, "deskhat %s\n", version)
		return 0
	case "-h", "--help":
		writeUsage(stdout)
		return 0
	case "help":
		if len(args) == 1 {
			writeUsage(stdout)
			return 0
		}
		c, _, ok := findCommand(args[1:])
		if !ok {
			return unknown(stderr, args[1:])
		}
		writeCommandHelp(stdout, c)
		return 0
	}

	c, rest, ok := findCommand(args)
	if !ok {
		return unknown(stderr, args)
	}
	for _, a := range rest {
		if a == "-h" || a == "--help" {
			writeCommandHelp(stdout, c)
			return 0
		}
	}
	return c.run(rest, stdin, stdout, stderr)
}

// findCommand matches the longest command name at the start of args.
func findCommand(args []string) (command, []string, bool) {
	for _, c := range commands {
		words := strings.Fields(c.name)
		if len(args) >= len(words) && strings.Join(args[:len(words)], " ") == c.name {
			return c, args[len(words):], true
		}
	}
	return command{}, nil, false
}

func unknown(stderr io.Writer, args []string) int {
	ui.New(stderr).Fail(&ui.Problem{
		Head: fmt.Sprintf("unknown command %q", strings.Join(args, " ")),
		Body: "For the list of commands, run " + ui.Code("deskhat --help"),
	})
	return 2
}

// usageError reports a command called the wrong way, and returns its exit code.
func usageError(stderr io.Writer, command, problem string) int {
	ui.New(stderr).Fail(&ui.Problem{Head: problem, Body: "For the options, run " + ui.Code("deskhat "+command+" --help")})
	return 2
}

func heading(p *ui.Printer, s string) { p.Text("\n" + ui.Bold(s)) }

func writeUsage(w io.Writer) {
	p := ui.New(w)
	p.Text("deskhat gives each workspace folder its own account on a git hosting service, " +
		"so git and the service's CLI act as that account anywhere inside it.")
	heading(p, "USAGE")
	p.Text("  deskhat <command> [flags]")
	heading(p, "COMMANDS")
	var rows [][2]string
	for _, c := range commands {
		if !c.internal {
			rows = append(rows, [2]string{ui.Code(c.name), c.summary})
		}
	}
	p.Rows(rows)
	heading(p, "FLAGS")
	p.Rows([][2]string{{ui.Code("-h, --help"), "Show help"}, {ui.Code("--version"), "Print the version"}})
	heading(p, "EXAMPLES")
	writeExamples(p, []example{
		{"Give the current folder a gitlab.com account", "deskhat setup --gitlab"},
		{"Make gh and glab use each folder's account", "deskhat shim install"},
	})
	heading(p, "LEARN MORE")
	p.Text("  Run " + ui.Code("deskhat <command> --help") + " for more about a command.")
}

func writeCommandHelp(w io.Writer, c command) {
	p := ui.New(w)
	p.Text(c.summary + ".")
	if c.help != "" {
		p.Text("\n" + c.help)
	}
	heading(p, "USAGE")
	p.Text(strings.TrimRight("  deskhat "+c.name+" "+c.usage, " "))
	if len(c.flags) > 0 {
		heading(p, "FLAGS")
		rows := make([][2]string, len(c.flags))
		for i, f := range c.flags {
			rows[i] = [2]string{ui.Code(f[0]), f[1]}
		}
		p.Rows(rows)
	}
	if len(c.examples) > 0 {
		heading(p, "EXAMPLES")
		writeExamples(p, c.examples)
	}
}

func writeExamples(p *ui.Printer, all []example) {
	for i, e := range all {
		if i > 0 {
			p.Text("")
		}
		p.Text("  " + ui.Muted("# "+e.about) + "\n  " + ui.Code(e.command))
	}
}
