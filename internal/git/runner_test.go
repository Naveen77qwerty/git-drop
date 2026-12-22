package git

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
	t.Setenv("GITDROP_TEST_MARKER", "kept")
	exe := fakeGit(t, `echo "$LC_ALL $GITDROP_TEST_MARKER"`)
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
	_, err = (&Runner{Executable: "gitdrop-definitely-not-installed"}).Run(context.Background(), t.TempDir(), "status")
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

func TestRunInteractiveForwardsStdioAndEnvironment(t *testing.T) {
	t.Setenv("LC_ALL", "POSIX")
	exe := fakeGit(t, `read line; echo "out:$line:$EXTRA:$LC_ALL"; echo "err:$1" >&2`)
	var out, errOut bytes.Buffer
	code, err := (&Runner{Executable: exe}).RunInteractive(context.Background(), t.TempDir(),
		IO{In: strings.NewReader("typed\n"), Out: &out, Err: &errOut}, []string{"EXTRA=added"}, "log")
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if got := out.String(); got != "out:typed:added:POSIX\n" {
		t.Errorf("stdout = %q (the user's locale must be left alone)", got)
	}
	if errOut.String() != "err:log\n" {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestRunInteractiveReportsExitCodeWithoutAnError(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{{`exit 0`, 0}, {`exit 1`, 1}, {`exit 128`, 128}, {`kill -TERM $$`, 128 + 15}} {
		code, err := (&Runner{Executable: fakeGit(t, tc.body)}).RunInteractive(context.Background(), t.TempDir(), IO{}, nil, "x")
		if err != nil || code != tc.want {
			t.Errorf("%q: code=%d err=%v, want code %d and no error", tc.body, code, err, tc.want)
		}
	}
}

func TestRunInteractiveErrors(t *testing.T) {
	r := &Runner{Executable: fakeGit(t, `exec sleep 30`)}
	if _, err := r.RunInteractive(context.Background(), "", IO{}, nil, "x"); err == nil {
		t.Error("an empty directory must be rejected")
	}
	if _, err := (&Runner{Executable: "git-drop-definitely-not-installed"}).RunInteractive(context.Background(), t.TempDir(), IO{}, nil, "x"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("err = %v, want exec.ErrNotFound", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := r.RunInteractive(ctx, t.TempDir(), IO{}, nil, "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("process was not stopped promptly")
	}
}

func TestRunInteractiveSurvivesInterruptWhileTheChildRuns(t *testing.T) {
	// Ctrl-C reaches the whole process group; the child (a pager, an editor)
	// decides what to do. The wrapper must neither die nor lose the exit code.
	// Without the handler, SIGINT would terminate this test process.
	stop := filepath.Join(t.TempDir(), "stop")
	exe := fakeGit(t, `echo ready; while [ ! -e "`+stop+`" ]; do sleep 0.02; done; exit 42`)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	done := make(chan int, 1)
	go func() {
		code, _ := (&Runner{Executable: exe}).RunInteractive(context.Background(), t.TempDir(), IO{Out: pw}, nil, "x")
		pw.Close()
		done <- code
	}()
	if _, err := io.ReadFull(pr, make([]byte, 6)); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 42 {
		t.Errorf("exit code = %d, want 42", code)
	}
}
