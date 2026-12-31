package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
	"github.com/gadfly666/deskhat/internal/ui"
)

// runCredential is git's credential helper for one account. Whenever it
// can't produce a token it explains why on stderr and answers quit=1, so git
// stops instead of trying other helpers or prompting.
func runCredential(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ui.DontAskTerminal() // git, and maybe other helpers, share it
	if len(args) != 2 {
		usageError(stderr, "credential", "expected an account and get, store or erase")
		fmt.Fprintln(stdout, "quit=1")
		return 2
	}
	acct, op := args[0], args[1]
	req, err := readCredentialRequest(stdin)
	if err != nil {
		return quit(stdout, stderr, acct, err)
	}
	if op != "get" {
		// deskhat owns the token store; git's store and erase change nothing.
		return 0
	}

	name, err := account.ParseName(acct)
	if err != nil {
		return quit(stdout, stderr, acct, err)
	}
	adapter, ok := service.Lookup(name.Service)
	if !ok {
		return quit(stdout, stderr, acct, fmt.Errorf("unknown service %q", name.Service))
	}
	// The token endpoint is on the account's host, reached with the scheme
	// git is using for it.
	scheme := req["protocol"]
	if scheme == "" {
		scheme = "https"
	}
	base, err := account.ParseBase(scheme + "://" + name.Host)
	if err != nil {
		return quit(stdout, stderr, acct, err)
	}
	secret, err := loadSecret(name, adapter, base, stderr)
	if err != nil {
		return quit(stdout, stderr, acct, err)
	}
	fmt.Fprintf(stdout, "username=%s\npassword=%s\n", adapter.CredentialUsername(), secret.Token)
	return 0
}

func loadSecret(name account.Name, adapter service.Adapter, base account.Base, stderr io.Writer) (tokenstore.Secret, error) {
	stores, err := tokenstore.Open(storeTimeout(stderr))
	if err != nil {
		return tokenstore.Secret{}, err
	}
	s, err := freshSecret(stores, adapter, base, name.String(), stderr)
	if errors.Is(err, tokenstore.ErrNotFound) {
		return s, &ui.Problem{Err: err, Head: err.Error(),
			Body: "To log in again, run " + ui.Code("deskhat setup") + " in the workspace.",
			Text: err.Error() + "; run deskhat setup in the workspace to log in again"}
	}
	return s, err
}

func quit(stdout, stderr io.Writer, acct string, err error) int {
	ui.New(stderr).Fail(ui.Under("deskhat has no credential for "+acct, err))
	fmt.Fprintln(stdout, "quit=1")
	return 1
}

// readCredentialRequest reads git's key=value lines up to a blank line or
// the end of input.
func readCredentialRequest(r io.Reader) (map[string]string, error) {
	req := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			break
		}
		k, v, ok := cutKV(line)
		if !ok {
			return nil, fmt.Errorf("bad credential request line %q", line)
		}
		req[k] = v
	}
	return req, sc.Err()
}

func cutKV(line string) (string, string, bool) {
	for i := 0; i < len(line); i++ {
		if line[i] == '=' {
			return line[:i], line[i+1:], i > 0
		}
	}
	return "", "", false
}
