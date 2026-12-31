package tokenstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/gadfly666/deskhat/internal/ui"
)

// DefaultTimeout bounds each call to a store tool unless the global git
// config's deskhat.storeTimeout says otherwise. It leaves room for the OS's
// own unlock prompt.
const DefaultTimeout = 60 * time.Second

// toolError is a store tool that ran and failed.
type toolError struct {
	tool   string
	code   int
	stderr string
}

func (e *toolError) Error() string {
	msg := fmt.Sprintf("%s failed (exit %d)", e.tool, e.code)
	if e.stderr != "" {
		msg += ": " + e.stderr
	}
	return msg
}

// runTool runs a store tool with stdin, and kills it after timeout. Secrets
// go on stdin only, never in args.
func runTool(timeout time.Duration, name string, args []string, stdin string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s is not installed: %w", name, err)
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = time.Second // don't wait on pipes a killed tool's children hold
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", fixable(ErrTimeout, fmt.Sprintf("%s did not answer within %s and was stopped", name, timeout),
			"The token store may be waiting to be unlocked. To wait longer, raise the limit:\n"+ui.Code("git config --global deskhat.storeTimeout 120s"),
			fmt.Sprintf("%s did not answer within %s and was stopped; the token store may be waiting to be unlocked (the limit is deskhat.storeTimeout in the global git config)", name, timeout))
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.String(), &toolError{tool: name, code: exitErr.ExitCode(), stderr: strings.TrimSpace(stderr.String())}
	}
	if err != nil {
		return "", fmt.Errorf("running %s: %w", name, err)
	}
	return stdout.String(), nil
}

func exitCodeOf(err error) int {
	var te *toolError
	if errors.As(err, &te) {
		return te.code
	}
	return -1
}
