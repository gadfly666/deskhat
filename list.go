package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/gadfly666/deskhat/internal/tokenstore"
	ws "github.com/gadfly666/deskhat/internal/workspace"
)

// The --json shapes are documented in docs/json-output.md; bump
// jsonVersion on any change that isn't adding a field.
const jsonVersion = 1

type listOutput struct {
	Version    int             `json:"version"`
	Workspaces []listWorkspace `json:"workspaces"`
}

type listWorkspace struct {
	Path     string        `json:"path"`
	Accounts []listAccount `json:"accounts"`
}

type listAccount struct {
	Account  string `json:"account"`
	Service  string `json:"service"`
	Host     string `json:"host"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Store    string `json:"store"` // keychain, secret-service, file or none
}

// jsonFlag parses a command's only option, --json.
func jsonFlag(name string, args []string, stderr io.Writer) (asJSON bool, code int, ok bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	j := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		return false, 2, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "deskhat %s: unexpected argument %q\n", name, fs.Arg(0))
		return false, 2, false
	}
	return *j, 0, true
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func runList(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	asJSON, code, ok := jsonFlag("list", args, stderr)
	if !ok {
		return code
	}
	out, err := listWorkspaces(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "deskhat list: %v\n", err)
		return 1
	}
	if asJSON {
		writeJSON(stdout, out)
		return 0
	}
	if len(out.Workspaces) == 0 {
		fmt.Fprintln(stdout, "No workspaces. Run deskhat setup in a folder to make one.")
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "WORKSPACE\tSERVICE\tHOST\tACCOUNT\tSTORE")
	for _, w := range out.Workspaces {
		for _, a := range w.Accounts {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", w.Path, a.Service, a.Host, a.Username, a.Store)
		}
	}
	tw.Flush()
	return 0
}

// listWorkspaces reads every workspace and where each account's token
// lives, without reading any token.
func listWorkspaces(stderr io.Writer) (listOutput, error) {
	out := listOutput{Version: jsonVersion, Workspaces: []listWorkspace{}}
	all, err := ws.List()
	if err != nil {
		return out, err
	}
	stores, err := tokenstore.Open(storeTimeout(stderr))
	if err != nil {
		return out, err
	}
	for _, w := range all {
		accts, err := accountsOf(w.Config)
		if err != nil {
			fmt.Fprintf(stderr, "deskhat: warning: %v\n", err)
			continue
		}
		lw := listWorkspace{Path: w.Dir, Accounts: []listAccount{}}
		for _, a := range accts {
			lw.Accounts = append(lw.Accounts, listAccount{
				Account:  a.name.String(),
				Service:  a.name.Service,
				Host:     a.base.Host,
				URL:      a.base.URL(),
				Username: a.name.Username,
				Store:    storeOf(stores, a.name.String()),
			})
		}
		out.Workspaces = append(out.Workspaces, lw)
	}
	return out, nil
}

// storeOf is where an account's token lives by the lookup rule: its file if
// there is one, else the OS store. It doesn't check the token is there.
func storeOf(stores tokenstore.Stores, acct string) string {
	switch {
	case stores.InFile(acct):
		return "file"
	case stores.OS != nil:
		return stores.OS.Kind()
	default:
		return "none"
	}
}
