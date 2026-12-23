package cli

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errBuf bytes.Buffer
	cmd := NewRootCommand(Options{
		In:      strings.NewReader(""),
		Out:     &out,
		Err:     &errBuf,
		Version: "test-version",
	})
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), errBuf.String(), err
}

func TestRootHelp(t *testing.T) {
	out, _, err := run(t, "--help")
	if err != nil {
		t.Fatalf("help returned error: %v", err)
	}
	for _, want := range []string{"gitdrop", "version"} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %q:\n%s", want, out)
		}
	}
}

func TestVersionCommand(t *testing.T) {
	out, _, err := run(t, "version")
	if err != nil {
		t.Fatalf("version returned error: %v", err)
	}
	if strings.TrimSpace(out) != "gitdrop test-version" {
		t.Errorf("unexpected version output: %q", out)
	}
}

func TestDefaultVersionIsDev(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCommand(Options{Out: &out, Err: &out})
	cmd.SetArgs([]string{"version"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "gitdrop dev" {
		t.Errorf("unexpected default version output: %q", out.String())
	}
}

func TestUnknownCommandReturnsError(t *testing.T) {
	_, _, err := run(t, "no-such-command")
	if err == nil {
		t.Fatal("expected an error for an unknown command")
	}
	if KindOf(err) != KindUsage {
		t.Errorf("unknown command kind = %v, want KindUsage", KindOf(err))
	}
}

func TestRuntimeErrorDoesNotPrintUsage(t *testing.T) {
	var out, errBuf bytes.Buffer
	cmd := NewRootCommand(Options{Out: &out, Err: &errBuf, Version: "x"})
	boom := errors.New("boom")
	cmd.AddCommand(failingCommand(boom))
	cmd.SetArgs([]string{"fail"})
	err := cmd.Execute()
	if !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if strings.Contains(out.String()+errBuf.String(), "Usage:") {
		t.Errorf("runtime error printed usage:\n%s%s", out.String(), errBuf.String())
	}
}

func TestDevNullIsNotATerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Error("/dev/null must not count as a terminal: a commit from an IDE would prompt and cancel")
	}
	if isTerminal(strings.NewReader("")) {
		t.Error("a reader that is not a file is not a terminal")
	}
}
