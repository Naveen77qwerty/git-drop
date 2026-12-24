package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/spf13/cobra"
)

// ErrorKind classifies a failure so the CLI can choose output and exit status.
type ErrorKind int

const (
	// KindOther is any error that was not classified.
	KindOther ErrorKind = iota
	// KindUsage is a malformed command line: unknown command, flag or argument.
	KindUsage
	// KindState is a problem with gitdrop's config, ledger or other state.
	KindState
	// KindUnsupported is a Git workflow gitdrop refuses to handle.
	KindUnsupported
	// KindGit is a failed native Git command.
	KindGit
	// KindSafety is a refusal made to protect history or prevent an early push.
	KindSafety
	// KindRecovery means an interrupted operation needs attention first.
	KindRecovery
)

var kindNames = map[ErrorKind]string{
	KindOther:       "other",
	KindUsage:       "usage",
	KindState:       "state",
	KindUnsupported: "unsupported",
	KindGit:         "git",
	KindSafety:      "safety",
	KindRecovery:    "recovery",
}

func (k ErrorKind) String() string { return kindNames[k] }

// ExitCode is the process exit status for a failure of this kind. Success is
// always 0. Usage errors use 2 (the shell convention for misuse); every other
// failure uses 1.
func (k ErrorKind) ExitCode() int {
	if k == KindUsage {
		return 2
	}
	return 1
}

// Error is a classified failure with an optional cause and an optional
// actionable hint for the user.
type Error struct {
	Kind ErrorKind
	Msg  string
	Hint string
	Err  error
}

func (e *Error) Error() string {
	switch {
	case e.Msg == "" && e.Err != nil:
		return e.Err.Error()
	case e.Err != nil:
		return e.Msg + ": " + e.Err.Error()
	default:
		return e.Msg
	}
}

func (e *Error) Unwrap() error { return e.Err }

// UsageError reports a malformed command line.
func UsageError(msg string) error { return &Error{Kind: KindUsage, Msg: msg} }

// StateError reports a config or state problem, wrapping its cause.
func StateError(msg string, cause error) error {
	return &Error{Kind: KindState, Msg: msg, Err: cause}
}

// UnsupportedError reports a Git workflow that gitdrop refuses to handle.
func UnsupportedError(msg string) error { return &Error{Kind: KindUnsupported, Msg: msg} }

// GitError reports a failed native Git command, wrapping its cause.
func GitError(msg string, cause error) error {
	return &Error{Kind: KindGit, Msg: msg, Err: cause}
}

// SafetyError reports a refusal made to protect history or block an early push.
func SafetyError(msg string) error { return &Error{Kind: KindSafety, Msg: msg} }

// RecoveryError reports an interrupted operation that must be recovered first.
func RecoveryError(msg string) error { return &Error{Kind: KindRecovery, Msg: msg} }

// WithHint attaches a suggested next step to err, keeping its kind and message.
func WithHint(err error, hint string) error {
	if err == nil {
		return nil
	}
	return &Error{Kind: KindOf(err), Hint: hint, Err: err}
}

// KindOf returns the kind of the outermost classified error in err's chain,
// or KindOther.
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindOther
}

func hintOf(err error) string {
	for ; err != nil; err = errors.Unwrap(err) {
		if e, ok := err.(*Error); ok && e.Hint != "" {
			return e.Hint
		}
	}
	return ""
}

// usageArgs makes a positional-argument validator report KindUsage errors.
func usageArgs(validate cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := validate(cmd, args); err != nil {
			return UsageError(err.Error())
		}
		return nil
	}
}

func rejectUnknownCommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return UsageError(fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath()))
}

func flagError(_ *cobra.Command, err error) error { return UsageError(err.Error()) }

// exitStatus carries a child process's exit status out of a command whose
// failure Git has already reported on the user's streams.
type exitStatus struct{ code int }

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// ExitStatus makes a command exit with code without printing anything more.
// A zero code is success.
func ExitStatus(code int) error {
	if code == 0 {
		return nil
	}
	return exitStatus{code}
}

// Execute runs root and returns the process exit status. It is the only place
// that prints a command error, so a failure appears exactly once. Only usage
// errors also print the command's usage text.
func Execute(root *cobra.Command, errOut io.Writer) int {
	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	return report(err, cmd, errOut)
}

// report prints err (and, for usage errors, cmd's usage) and returns the exit
// status for its kind.
func report(err error, cmd *cobra.Command, errOut io.Writer) int {
	var status exitStatus
	if errors.As(err, &status) {
		return status.code
	}
	kind := KindOf(err)
	fmt.Fprintf(errOut, "gitdrop: %v\n", err)
	if hint := hintOf(err); hint != "" {
		fmt.Fprintf(errOut, "hint: %s\n", hint)
	}
	if kind == KindUsage && cmd != nil {
		fmt.Fprintf(errOut, "\n%s", cmd.UsageString())
	}
	return kind.ExitCode()
}

// gitSaid is Git's own message for err, without its "fatal: " prefix.
func gitSaid(err error) string {
	var ce *git.CommandError
	if errors.As(err, &ce) {
		return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ce.Stderr), "fatal: "))
	}
	return err.Error()
}
