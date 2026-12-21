package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"

	"github.com/gadfly666/deskhat/internal/account"
	"github.com/gadfly666/deskhat/internal/service"
	"github.com/gadfly666/deskhat/internal/tokenstore"
)

// runCredential is git's credential helper for one account. Whenever it
// can't produce a token it explains why on stderr and answers quit=1, so git
// stops instead of trying other helpers or prompting.
func runCredential(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		fmt.Fprintln(stderr, "deskhat credential: usage: deskhat credential <service>:<host>:<username> get|store|erase")
		fmt.Fprintln(stdout, "quit=1")
		return 2
	}
	acct, op := args[0], args[1]
	if _, err := readCredentialRequest(stdin); err != nil {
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
	secret, err := loadSecret(name, stderr)
	if err != nil {
		return quit(stdout, stderr, acct, err)
	}
	fmt.Fprintf(stdout, "username=%s\npassword=%s\n", adapter.CredentialUsername(), secret.Token)
	return 0
}

func loadSecret(name account.Name, stderr io.Writer) (tokenstore.Secret, error) {
	stores, err := tokenstore.Open(storeTimeout(stderr))
	if err != nil {
		return tokenstore.Secret{}, err
	}
	s, _, err := stores.Get(name.String())
	if errors.Is(err, tokenstore.ErrNotFound) {
		return s, fmt.Errorf("%w; run deskhat setup in the workspace to log in again", err)
	}
	return s, err
}

func quit(stdout, stderr io.Writer, acct string, err error) int {
	fmt.Fprintf(stderr, "deskhat: no credential for %s: %v\n", acct, err)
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
