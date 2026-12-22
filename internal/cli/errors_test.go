package cli

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestErrorKindsAreClassifiable(t *testing.T) {
	cause := errors.New("disk full")
	cases := []struct {
		name string
		err  error
		kind ErrorKind
	}{
		{"usage", UsageError("bad flag"), KindUsage},
		{"state", StateError("cannot read state", cause), KindState},
		{"unsupported", UnsupportedError("rebase in progress"), KindUnsupported},
		{"git", GitError("git push failed", cause), KindGit},
		{"safety", SafetyError("commit is scheduled for the future"), KindSafety},
		{"recovery", RecoveryError("interrupted commit"), KindRecovery},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := fmt.Errorf("context: %w", tc.err)
			if got := KindOf(wrapped); got != tc.kind {
				t.Errorf("KindOf = %v, want %v", got, tc.kind)
			}
		})
	}
	if got := KindOf(errors.New("plain")); got != KindOther {
		t.Errorf("plain error kind = %v, want KindOther", got)
	}
	if got := KindOf(nil); got != KindOther {
		t.Errorf("nil error kind = %v, want KindOther", got)
	}
}

func TestErrorMessageAndUnwrap(t *testing.T) {
	cause := errors.New("permission denied")
	err := StateError("cannot write config", cause)
	if err.Error() != "cannot write config: permission denied" {
		t.Errorf("Error() = %q", err.Error())
	}
	if !errors.Is(err, cause) {
		t.Error("errors.Is should reach the wrapped cause")
	}
	if got := UsageError("bad").Error(); got != "bad" {
		t.Errorf("no-cause Error() = %q", got)
	}
}

func TestWithHint(t *testing.T) {
	err := WithHint(SafetyError("push refused"), "run `git drop status`")
	var de *Error
	if !errors.As(err, &de) || de.Hint != "run `git drop status`" {
		t.Fatalf("hint not attached: %#v", err)
	}
	if KindOf(err) != KindSafety {
		t.Error("WithHint must keep the kind")
	}
	plain := WithHint(errors.New("x"), "try again")
	if KindOf(plain) != KindOther || !strings.Contains(plain.Error(), "x") {
		t.Errorf("WithHint on plain error misbehaved: %v", plain)
	}
}

func TestExitCodes(t *testing.T) {
	want := map[ErrorKind]int{
		KindUsage: 2, KindState: 1, KindUnsupported: 1, KindGit: 1,
		KindSafety: 1, KindRecovery: 1, KindOther: 1,
	}
	for kind, code := range want {
		if got := kind.ExitCode(); got != code {
			t.Errorf("%v exit code = %d, want %d", kind, got, code)
		}
	}
}

func execute(t *testing.T, mutate func(*cobra.Command), args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	root := NewRootCommand(Options{Out: &o, Err: &e, Version: "v"})
	if mutate != nil {
		mutate(root)
	}
	root.SetArgs(args)
	code = Execute(root, &e)
	return code, o.String(), e.String()
}

func TestExecuteSuccessReturnsZero(t *testing.T) {
	code, out, errOut := execute(t, nil, "version")
	if code != 0 || errOut != "" || !strings.Contains(out, "git-drop v") {
		t.Errorf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestExecuteRuntimeErrorPrintsOnceWithoutUsage(t *testing.T) {
	cause := errors.New("exit status 128")
	code, _, errOut := execute(t, func(r *cobra.Command) {
		r.AddCommand(failingCommand(WithHint(GitError("git push failed", cause), "check your remote")))
	}, "fail")
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if n := strings.Count(errOut, "git push failed"); n != 1 {
		t.Errorf("message printed %d times:\n%s", n, errOut)
	}
	if strings.Contains(errOut, "Usage:") {
		t.Errorf("runtime error printed usage:\n%s", errOut)
	}
	if !strings.Contains(errOut, "check your remote") {
		t.Errorf("hint missing:\n%s", errOut)
	}
}

func TestExecutePlainErrorIsReported(t *testing.T) {
	code, _, errOut := execute(t, func(r *cobra.Command) {
		r.AddCommand(failingCommand(errors.New("boom")))
	}, "fail")
	if code != 1 || strings.Count(errOut, "boom") != 1 {
		t.Errorf("code=%d err=%q", code, errOut)
	}
}

func TestExecuteUsageErrorsPrintUsageAndExitTwo(t *testing.T) {
	cases := map[string][]string{
		"unknown command": {"no-such-command"},
		"unknown flag":    {"version", "--nope"},
		"extra args":      {"version", "extra"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			code, _, errOut := execute(t, nil, args...)
			if code != 2 {
				t.Errorf("exit code = %d, want 2", code)
			}
			if !strings.Contains(errOut, "Usage:") {
				t.Errorf("usage not printed:\n%s", errOut)
			}
		})
	}
}

func TestExecuteUsageErrorMessagePrintedOnce(t *testing.T) {
	_, _, errOut := execute(t, nil, "no-such-command")
	if n := strings.Count(errOut, `unknown command "no-such-command"`); n != 1 {
		t.Errorf("message printed %d times:\n%s", n, errOut)
	}
}
