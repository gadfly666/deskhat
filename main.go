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
)

// version is stamped at build time with -ldflags "-X main.version=<tag>".
var version = "dev"

// command is one deskhat command, named by the words typed after "deskhat".
type command struct {
	name     string
	summary  string
	usage    string // arguments after the name, for the Usage line
	help     string
	internal bool // left out of the command list in deskhat --help
	run      func(args []string, stdin io.Reader, stdout, stderr io.Writer) int
}

var commands = []command{
	{
		name:    "setup",
		summary: "Assign an account to the current workspace folder",
		usage:   "[--gitlab | --github] [-H host-or-url] [--token-stdin] [--client-id id] [--store os|file] [-b browser]",
		help: `Run in a workspace folder. Logs in to the service (or reads a token from
standard input) and makes every repo under the folder use that account for
git over HTTPS and for the service's CLI.

Options:
  --gitlab            Use GitLab (default host gitlab.com)
  --github            Use GitHub (default host github.com)
  -H host-or-url      A self-hosted host, or a full base URL with scheme and port
  --token-stdin       Read a personal access token from standard input
                      instead of logging in through the browser
  --client-id id      OAuth client ID for browser login on a self-hosted host
  --store os|file     Keep the token in the OS secret store (default) or in a
                      file readable only by you
  -b browser          On macOS, the browser to open for the login`,
		run: runSetup,
	},
	{
		name:    "list",
		summary: "Show every workspace with its service, host, account and token store",
		usage:   "[--json]",
		help: `Options:
  --json              Print machine-readable output`,
		run: notImplemented("list"),
	},
	{
		name:    "doctor",
		summary: "Check every workspace and exit non-zero if something is wrong",
		usage:   "[--json]",
		help: `Checks each workspace's token, commit identity, remotes, shims, token store
and service CLI. Tokens never appear in the output.

Options:
  --json              Print machine-readable output`,
		run: notImplemented("doctor"),
	},
	{
		name:    "clean",
		summary: "Remove the current workspace's configuration",
		help: `Removes the workspace's configuration, and the account's stored token once no
other workspace uses it. Offers to restore the remotes' original URLs, and
says how to revoke the account's access on the service.

Options:
  --restore-remotes   Restore the remotes setup switched to HTTPS without
                      asking`,
		usage: "[--restore-remotes]",
		run:   runClean,
	},
	{
		name:    "shim install",
		summary: "Put the gh and glab shims first on PATH",
		help: `Creates a shim for each service CLI it finds and adds the shim folder to the
front of PATH in your shell profile. Set PROFILE=/dev/null to skip the
profile edit.`,
		run: runShimInstall,
	},
	{
		name:     "credential",
		summary:  "Git credential helper (called by git, not by hand)",
		usage:    "<service>:<host>:<username> get|store|erase",
		help:     `Speaks git's credential protocol for one account.`,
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
	fmt.Fprintf(stderr, "deskhat: unknown command %q\nRun 'deskhat --help' for the list of commands.\n", strings.Join(args, " "))
	return 2
}

func writeUsage(w io.Writer) {
	fmt.Fprint(w, `deskhat gives each workspace folder its own account on a git hosting
service, so git and the service's CLI act as that account anywhere inside it.

Usage: deskhat <command> [options]

Commands:
`)
	for _, c := range commands {
		if !c.internal {
			fmt.Fprintf(w, "  %-14s %s\n", c.name, c.summary)
		}
	}
	fmt.Fprint(w, `
Options:
  -h, --help     Show help (also: deskhat <command> --help)
  --version      Print the version
`)
}

func writeCommandHelp(w io.Writer, c command) {
	usage := "deskhat " + c.name
	if c.usage != "" {
		usage += " " + c.usage
	}
	fmt.Fprintf(w, "Usage: %s\n\n%s.\n", usage, c.summary)
	if c.help != "" {
		fmt.Fprintf(w, "\n%s\n", c.help)
	}
}

func notImplemented(name string) func([]string, io.Reader, io.Writer, io.Writer) int {
	return func(_ []string, _ io.Reader, _, stderr io.Writer) int {
		fmt.Fprintf(stderr, "deskhat %s: not implemented yet\n", name)
		return 1
	}
}
