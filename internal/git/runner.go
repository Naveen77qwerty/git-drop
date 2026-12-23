// Package git runs the native Git executable and models what gitdrop needs to
// know about repositories and commits. Git itself owns every object, ref and
// transport operation; this package never reimplements them.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// Runner invokes the Git executable. Every Git call in gitdrop goes through
// Run, so tests can substitute the executable.
type Runner struct {
	// Executable is the Git binary to run; a bare name is looked up on PATH.
	Executable string
	// Env is added to the environment of every Git it runs.
	Env []string
}

// trace makes every Run log its arguments and duration to stderr. It is set by
// GITDROP_TRACE=1 and exists for debugging; arguments can contain remote URLs,
// so it is never on by default.
var trace = os.Getenv("GITDROP_TRACE") == "1"

// NewRunner returns a Runner that uses "git" from PATH.
func NewRunner() *Runner { return &Runner{Executable: "git"} }

// Result is the captured outcome of one Git invocation.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int // -1 if the process did not exit normally
}

// CommandError is a Git invocation that ran and exited with a nonzero status.
// Only the subcommand name is recorded, never the arguments or environment,
// since either can contain credentials (for example a remote URL).
type CommandError struct {
	Subcommand string
	ExitCode   int
	Stderr     string // trimmed
}

func (e *CommandError) Error() string {
	msg := fmt.Sprintf("git %s failed (exit %d)", e.Subcommand, e.ExitCode)
	if e.Stderr != "" {
		msg += ": " + truncate(e.Stderr, 1000)
	}
	return msg
}

// Run executes git with the given arguments in dir and waits for it.
//
// No shell is involved: each argument reaches Git unchanged. dir is required.
// The result is returned even on failure. A nonzero exit is reported as a
// *CommandError; callers for whom a nonzero code is meaningful (for example
// "git diff --quiet") should inspect it with errors.As. If ctx ends first, the
// process is killed and the error wraps ctx.Err().
//
// The environment is inherited except LC_ALL=C, which keeps messages in a
// parseable, untranslated form. No -c options are added and no Git
// configuration is changed.
func (r *Runner) Run(ctx context.Context, dir string, args ...string) (Result, error) {
	return r.RunEnv(ctx, dir, nil, args...)
}

// RunEnv is Run with extra environment variables (for example commit dates or
// identities for commit-tree). Later entries override inherited ones.
func (r *Runner) RunEnv(ctx context.Context, dir string, extraEnv []string, args ...string) (Result, error) {
	sub := subcommand(args)
	if dir == "" {
		return Result{ExitCode: -1}, fmt.Errorf("git %s: a working directory is required", sub)
	}

	cmd := exec.CommandContext(ctx, r.Executable, args...)
	cmd.Dir = dir
	cmd.Env = append(append(append(os.Environ(), r.Env...), "LC_ALL=C"), extraEnv...)
	cmd.WaitDelay = 2 * time.Second
	if trace {
		start := time.Now()
		defer func() {
			fmt.Fprintf(os.Stderr, "gitdrop trace: git %s (%s)\n", strings.Join(args, " "), time.Since(start).Round(time.Millisecond))
		}()
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	res := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: -1}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if err == nil {
		return res, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return res, fmt.Errorf("git %s: %w", sub, ctxErr)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return res, &CommandError{
			Subcommand: sub,
			ExitCode:   res.ExitCode,
			Stderr:     strings.TrimSpace(stderr.String()),
		}
	}
	return res, fmt.Errorf("git %s: cannot run %s: %w", sub, r.Executable, err)
}

// subcommand returns the first non-option argument as the Git subcommand name.
// gitdrop never passes global options that take a value, so this is exact.
func subcommand(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	if len(args) > 0 {
		return args[0]
	}
	return "(none)"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// IO is the set of streams connected to an interactive Git run. A nil stream
// is the null device (stdin) or discarded (stdout, stderr).
type IO struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
	// ExtraFiles are handed to Git as file descriptors 3 and up (and so to
	// the editor and hooks it runs), for locks that must live as long as Git.
	ExtraFiles []*os.File
}

// RunInteractive runs git with the caller's streams attached, for commands
// that talk to the user (an editor, a pager, hook output, a signing prompt) and
// for passing commands straight through.
//
// Unlike Run, the environment is inherited untouched (so the user's locale and
// pager settings apply) with extraEnv added. A nonzero exit is not an error:
// Git has already reported it on the user's streams, so the exit status is
// returned for the caller to act on or mirror. A process killed by a signal
// reports 128 plus the signal number. The error is non-nil only if Git could
// not be run or ctx ended first.
//
// While Git runs, SIGINT and SIGQUIT are ignored here: the terminal delivers
// them to the whole process group, and the child decides what an interrupt
// means (a pager quits, an editor keeps going).
func (r *Runner) RunInteractive(ctx context.Context, dir string, streams IO, extraEnv []string, args ...string) (int, error) {
	sub := subcommand(args)
	if dir == "" {
		return -1, fmt.Errorf("git %s: a working directory is required", sub)
	}
	cmd := exec.CommandContext(ctx, r.Executable, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), r.Env...), extraEnv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = streams.In, streams.Out, streams.Err
	cmd.ExtraFiles = streams.ExtraFiles
	cmd.WaitDelay = 2 * time.Second

	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGQUIT)
	defer signal.Stop(signals)
	go func() {
		for range signals {
		}
	}()

	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return -1, fmt.Errorf("git %s: %w", sub, ctxErr)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return exitErr.ExitCode(), nil
	}
	return -1, fmt.Errorf("git %s: cannot run %s: %w", sub, r.Executable, err)
}
