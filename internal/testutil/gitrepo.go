// Package testutil provides helpers for tests that need real Git repositories.
package testutil

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// IsolateGit makes Git ignore the developer's global and system configuration
// and fixes identity and dates, so tests behave the same on every machine. It
// also points gitdrop's config and state into the temporary home, so a test
// never touches the developer's real gitdrop files. It uses t.Setenv, so
// tests that call it cannot run in parallel.
func IsolateGit(t testing.TB) {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{
		"HOME":                home,
		"XDG_CONFIG_HOME":     filepath.Join(home, ".config"),
		"XDG_STATE_HOME":      filepath.Join(home, ".local", "state"),
		"GITDROP_CONFIG":      filepath.Join(home, ".config", "gitdrop"),
		"GITDROP_STATE":       filepath.Join(home, ".local", "state", "gitdrop"),
		"GITDROP_NOW":         "",
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Test Author",
		"GIT_AUTHOR_EMAIL":    "author@example.com",
		"GIT_COMMITTER_NAME":  "Test Committer",
		"GIT_COMMITTER_EMAIL": "committer@example.com",
		"GIT_AUTHOR_DATE":     "2026-01-02T03:04:05Z",
		"GIT_COMMITTER_DATE":  "2026-01-02T03:04:05Z",
	} {
		t.Setenv(k, v)
	}
}

// Repo is a throwaway Git repository.
type Repo struct {
	t   testing.TB
	Dir string // canonical (symlink-free) working tree path
}

// NewRepo initializes a repository on branch "main" in a temporary directory.
func NewRepo(t testing.TB) *Repo {
	t.Helper()
	IsolateGit(t)
	return NewRepoAt(t, filepath.Join(t.TempDir(), "repo"))
}

// NewRepoAt initializes a repository on branch "main" at dir (created if needed).
// Call IsolateGit first if NewRepo was not used.
func NewRepoAt(t testing.TB, dir string) *Repo {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := &Repo{t: t, Dir: real}
	r.Git("init", "-q", "-b", "main")
	return r
}

// NewRepoAtExisting wraps a repository that already exists at dir, for example
// a clone. Call IsolateGit first if NewRepo was not used.
func NewRepoAtExisting(t testing.TB, dir string) *Repo {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &Repo{t: t, Dir: real}
}

// Git runs git in the repository and returns trimmed stdout; it fails the test
// on a nonzero exit.
func (r *Repo) Git(args ...string) string {
	r.t.Helper()
	out, err := r.run(args...)
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// GitFails runs git and fails the test if it succeeds; it returns the output.
// Use it for commands that are expected to stop, such as a conflicting merge.
func (r *Repo) GitFails(args ...string) string {
	r.t.Helper()
	out, err := r.run(args...)
	if err == nil {
		r.t.Fatalf("git %s: expected a failure, got success\n%s", strings.Join(args, " "), out)
	}
	return out
}

// GitEnv is Git with extra environment variables (later entries win).
func (r *Repo) GitEnv(env []string, args ...string) string {
	r.t.Helper()
	out, err := r.runEnv(env, args...)
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// CommitFileAt is CommitFile with both commit dates set to when.
func (r *Repo) CommitFileAt(rel, content, msg string, when time.Time) string {
	r.t.Helper()
	r.Write(rel, content)
	r.Git("add", "--", rel)
	d := fmt.Sprintf("@%d +0000", when.Unix())
	r.GitEnv([]string{"GIT_AUTHOR_DATE=" + d, "GIT_COMMITTER_DATE=" + d}, "commit", "-q", "-m", msg)
	return r.Git("rev-parse", "HEAD")
}

// WithBareRemote adds a bare repository as "origin" and pushes main to it
// with upstream tracking. It returns the bare repository's path.
func (r *Repo) WithBareRemote() string {
	r.t.Helper()
	bare := filepath.Join(r.t.TempDir(), "origin.git")
	r.Git("init", "-q", "--bare", "-b", "main", bare)
	r.Git("remote", "add", "origin", bare)
	r.Git("push", "-q", "-u", "origin", "main")
	return bare
}

func (r *Repo) run(args ...string) (string, error) { return r.runEnv(nil, args...) }

func (r *Repo) runEnv(env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}

// Write creates or replaces a file (and its directories) in the working tree.
func (r *Repo) Write(rel, content string) {
	r.t.Helper()
	path := filepath.Join(r.Dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// CommitFile writes a file, stages it, commits, and returns the new commit ID.
func (r *Repo) CommitFile(rel, content, msg string) string {
	r.t.Helper()
	r.Write(rel, content)
	r.Git("add", "--", rel)
	r.Git("commit", "-q", "-m", msg)
	return r.Git("rev-parse", "HEAD")
}
