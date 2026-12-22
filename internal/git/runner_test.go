package git

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeGit writes an executable shell script standing in for git, so tests can
// observe exactly how the runner invokes its executable.
func fakeGit(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-git")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestArgumentsArePassedVerbatimWithoutAShell(t *testing.T) {
	exe := fakeGit(t, `printf '%s\0' "$@"`)
	args := []string{"commit", "-m", "a message; with $(meta) `chars` | & > file", "--", "path with spaces", "*.go", "", "-n"}
	res, err := (&Runner{Executable: exe}).Run(context.Background(), t.TempDir(), args...)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(res.Stdout), "\x00"), "\x00")
	if len(got) != len(args) {
		t.Fatalf("got %d args %q, want %d", len(got), got, len(args))
	}
	for i := range args {
		if got[i] != args[i] {
			t.Errorf("arg %d = %q, want %q", i, got[i], args[i])
		}
	}
}

func TestRunsInTheGivenDirectory(t *testing.T) {
	dir := t.TempDir()
	want, _ := filepath.EvalSymlinks(dir)
	res, err := (&Runner{Executable: fakeGit(t, `pwd -P`)}).Run(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(res.Stdout)); got != want {
		t.Errorf("cwd = %q, want %q", got, want)
	}
}

func TestDirectoryIsRequiredAndMustExist(t *testing.T) {
	r := &Runner{Executable: fakeGit(t, `true`)}
	if _, err := r.Run(context.Background(), "", "status"); err == nil {
		t.Error("an empty directory must be rejected")
	}
	if _, err := r.Run(context.Background(), filepath.Join(t.TempDir(), "missing"), "status"); err == nil {
		t.Error("a missing directory must be an error")
	}
}

func TestCapturesStdoutStderrAndExitCode(t *testing.T) {
	exe := fakeGit(t, `echo out; echo err >&2; exit 3`)
	res, err := (&Runner{Executable: exe}).Run(context.Background(), t.TempDir(), "log", "--oneline")
	var ce *CommandError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *CommandError", err)
	}
	if ce.ExitCode != 3 || ce.Subcommand != "log" || ce.Stderr != "err" {
		t.Errorf("CommandError = %+v", ce)
	}
	if res.ExitCode != 3 || string(res.Stdout) != "out\n" || string(res.Stderr) != "err\n" {
		t.Errorf("Result = %+v / %q / %q", res, res.Stdout, res.Stderr)
	}
	if msg := err.Error(); !strings.Contains(msg, "git log") || !strings.Contains(msg, "err") || strings.Contains(msg, "--oneline") {
		t.Errorf("error message should name the subcommand and stderr only: %q", msg)
	}
}

func TestSuccessHasZeroExitCode(t *testing.T) {
	res, err := (&Runner{Executable: fakeGit(t, `echo ok`)}).Run(context.Background(), t.TempDir(), "x")
	if err != nil || res.ExitCode != 0 || string(res.Stdout) != "ok\n" {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

func TestLocaleIsStableAndOtherEnvIsInherited(t *testing.T) {
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("GIT_DROP_TEST_MARKER", "kept")
	exe := fakeGit(t, `echo "$LC_ALL $GIT_DROP_TEST_MARKER"`)
	res, err := (&Runner{Executable: exe}).Run(context.Background(), t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(res.Stdout)); got != "C kept" {
		t.Errorf("env = %q, want %q", got, "C kept")
	}
}

func TestNoGlobalOptionsArePrepended(t *testing.T) {
	res, err := (&Runner{Executable: fakeGit(t, `printf '%s\n' "$@"`)}).Run(context.Background(), t.TempDir(), "status")
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Stdout) != "status\n" {
		t.Errorf("argv = %q, want only the caller's arguments", res.Stdout)
	}
}

func TestCancellationStopsTheProcess(t *testing.T) {
	exe := fakeGit(t, `exec sleep 30`)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := (&Runner{Executable: exe}).Run(ctx, t.TempDir(), "fetch")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("process was not stopped promptly")
	}
}

func TestMissingExecutable(t *testing.T) {
	_, err := (&Runner{Executable: filepath.Join(t.TempDir(), "no-git")}).Run(context.Background(), t.TempDir(), "status")
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "git") {
		t.Errorf("err = %v", err)
	}
	_, err = (&Runner{Executable: "git-drop-definitely-not-installed"}).Run(context.Background(), t.TempDir(), "status")
	if !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("err = %v, want exec.ErrNotFound", err)
	}
}

func TestDefaultRunnerUsesRealGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	r := NewRunner()
	res, err := r.Run(context.Background(), t.TempDir(), "--version")
	if err != nil || !strings.HasPrefix(string(res.Stdout), "git version") {
		t.Fatalf("res=%q err=%v", res.Stdout, err)
	}
	_, err = r.Run(context.Background(), t.TempDir(), "rev-parse", "--git-dir")
	var ce *CommandError
	if !errors.As(err, &ce) || ce.ExitCode != 128 || !strings.Contains(ce.Stderr, "not a git repository") {
		t.Errorf("err = %v", err)
	}
}
