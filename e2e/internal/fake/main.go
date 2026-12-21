// Command fake stands in, during the black-box tests, for every external
// program deskhat runs: gh, glab, security, secret-tool, busctl, ssh, open,
// xdg-open and pbcopy. It is linked under each of those names and picks its
// behaviour from the name it was called as and a scenario file the test
// writes. Every call's argv, stdin and environment are appended to a log the
// test reads.
//
// As ssh it does not read stdin, which callers keep open as a session.
//
// A call no rule matches exits 0 with no output, except for security,
// secret-tool and busctl, which imitate the real tools (see emulate.go) so
// that what one call stores the next can read.
//
// Both files live in $FAKE_STATE_DIR:
//
//	scenario.json  {"<name>": [rule, ...]}; first matching rule answers
//	secrets.json   the imitated tools' stored secrets
//	calls.jsonl    one JSON object per call: name, args, stdin, env
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type rule struct {
	ArgsPrefix    []string `json:"args_prefix"`
	StdinContains string   `json:"stdin_contains"`
	Stdout        string   `json:"stdout"`
	Stderr        string   `json:"stderr"`
	Exit          int      `json:"exit"`
	SleepMS       int      `json:"sleep_ms"`
}

type call struct {
	Name  string   `json:"name"`
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
	Env   []string `json:"env"`
}

func main() {
	os.Exit(run())
}

func run() int {
	name := filepath.Base(os.Args[0])
	args := os.Args[1:]

	dir := os.Getenv("FAKE_STATE_DIR")
	if dir == "" {
		fmt.Fprintf(os.Stderr, "fake %s: FAKE_STATE_DIR is not set\n", name)
		return 99
	}

	// ssh doesn't wait for its stdin to close: git keeps it open as the
	// session's input, so reading it to the end would never return.
	var stdin []byte
	if name != "ssh" {
		var err error
		if stdin, err = io.ReadAll(os.Stdin); err != nil {
			fmt.Fprintf(os.Stderr, "fake %s: reading stdin: %v\n", name, err)
			return 99
		}
	}

	if err := logCall(dir, call{Name: name, Args: args, Stdin: string(stdin), Env: os.Environ()}); err != nil {
		fmt.Fprintf(os.Stderr, "fake %s: logging call: %v\n", name, err)
		return 99
	}

	rules, err := loadRules(dir, name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake %s: %v\n", name, err)
		return 99
	}
	for _, r := range rules {
		if !matches(r, args, string(stdin)) {
			continue
		}
		time.Sleep(time.Duration(r.SleepMS) * time.Millisecond)
		os.Stdout.WriteString(r.Stdout)
		os.Stderr.WriteString(r.Stderr)
		return r.Exit
	}
	if code, ok := emulate(dir, name, args, string(stdin)); ok {
		return code
	}
	return 0
}

func matches(r rule, args []string, stdin string) bool {
	if len(r.ArgsPrefix) > len(args) || !slices.Equal(r.ArgsPrefix, args[:len(r.ArgsPrefix)]) {
		return false
	}
	return strings.Contains(stdin, r.StdinContains)
}

func loadRules(dir, name string) ([]rule, error) {
	b, err := os.ReadFile(filepath.Join(dir, "scenario.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s map[string][]rule
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("bad scenario.json: %w", err)
	}
	return s[name], nil
}

// logCall appends one line in a single write, so concurrent calls don't
// interleave.
func logCall(dir string, c call) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
