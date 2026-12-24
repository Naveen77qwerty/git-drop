package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/testutil"
)

func discover(t *testing.T, dir string) Repository {
	t.Helper()
	repo, err := Discover(context.Background(), NewRunner(), dir)
	if err != nil {
		t.Fatalf("Discover(%s): %v", dir, err)
	}
	return repo
}

// conflict leaves two branches that edit the same line differently and
// returns the commit on "other".
func conflict(r *testing.T, repo *testutil.Repo) (otherCommit string) {
	r.Helper()
	repo.CommitFile("f.txt", "base\n", "base")
	repo.Git("checkout", "-q", "-b", "other")
	otherCommit = repo.CommitFile("f.txt", "other\n", "other change")
	repo.Git("checkout", "-q", "main")
	repo.CommitFile("f.txt", "main\n", "main change")
	return otherCommit
}

func TestNormalRepository(t *testing.T) {
	r := testutil.NewRepo(t)
	head := r.CommitFile("a.txt", "a\n", "first")

	repo := discover(t, r.Dir)
	if repo.Root != r.Dir || repo.GitDir != filepath.Join(r.Dir, ".git") || repo.CommonDir != repo.GitDir {
		t.Errorf("paths: %+v", repo)
	}
	if repo.Branch != "main" || repo.Detached || repo.Empty || repo.HeadID != head {
		t.Errorf("head: %+v (want branch main, head %s)", repo, head)
	}
	if repo.Bare || repo.Shallow || repo.LinkedWorktree {
		t.Errorf("flags: %+v", repo)
	}
	if repo.HooksPath != filepath.Join(r.Dir, ".git", "hooks") {
		t.Errorf("HooksPath = %q", repo.HooksPath)
	}
	if repo.Merging || repo.Rebasing || repo.CherryPicking || repo.Reverting || repo.Sequencer {
		t.Errorf("a clean repo has no state flags: %+v", repo)
	}
}

func TestBranchNamesWithSlashes(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	r.Git("checkout", "-q", "-b", "feat/algo-tailoring")
	if got := discover(t, r.Dir).Branch; got != "feat/algo-tailoring" {
		t.Errorf("Branch = %q", got)
	}
}

func TestDiscoverFromSubdirectory(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("deep/er/a.txt", "a\n", "first")
	repo := discover(t, filepath.Join(r.Dir, "deep", "er"))
	if repo.Root != r.Dir {
		t.Errorf("Root = %q, want %q", repo.Root, r.Dir)
	}
}

func TestPathWithSpaces(t *testing.T) {
	testutil.IsolateGit(t)
	r := testutil.NewRepoAt(t, filepath.Join(t.TempDir(), "my project (v2)"))
	r.CommitFile("a.txt", "a\n", "first")
	repo := discover(t, r.Dir)
	if repo.Root != r.Dir || !strings.HasPrefix(repo.HooksPath, r.Dir) {
		t.Errorf("repo = %+v", repo)
	}
}

func TestSymlinkedPathIsNormalized(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(r.Dir, link); err != nil {
		t.Fatal(err)
	}
	if got := discover(t, link).Root; got != r.Dir {
		t.Errorf("Root via symlink = %q, want %q", got, r.Dir)
	}
}

func TestNotARepository(t *testing.T) {
	testutil.IsolateGit(t)
	_, err := Discover(context.Background(), NewRunner(), t.TempDir())
	if !errors.Is(err, ErrNotRepository) {
		t.Errorf("err = %v, want ErrNotRepository", err)
	}
}

func TestInsideGitDirectoryIsRefused(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	if _, err := Discover(context.Background(), NewRunner(), filepath.Join(r.Dir, ".git")); err == nil {
		t.Error("running from inside .git has no working tree and must be an error")
	}
}

func TestBareRepository(t *testing.T) {
	testutil.IsolateGit(t)
	bare := filepath.Join(t.TempDir(), "bare.git")
	testutil.NewRepoAt(t, filepath.Join(t.TempDir(), "scratch")).Git("init", "-q", "--bare", bare)
	repo := discover(t, bare)
	if !repo.Bare || repo.Root != "" {
		t.Errorf("repo = %+v", repo)
	}
}

func TestEmptyRepository(t *testing.T) {
	r := testutil.NewRepo(t)
	repo := discover(t, r.Dir)
	if !repo.Empty || repo.HeadID != "" || repo.Branch != "main" || repo.Detached {
		t.Errorf("repo = %+v", repo)
	}
}

func TestDetachedHead(t *testing.T) {
	r := testutil.NewRepo(t)
	head := r.CommitFile("a.txt", "a\n", "first")
	r.Git("checkout", "-q", "--detach")
	repo := discover(t, r.Dir)
	if !repo.Detached || repo.Branch != "" || repo.HeadID != head {
		t.Errorf("repo = %+v", repo)
	}
}

func TestShallowClone(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	r.CommitFile("a.txt", "b\n", "second")
	clone := filepath.Join(t.TempDir(), "clone")
	r.Git("clone", "-q", "--depth", "1", "file://"+r.Dir, clone)
	repo := discover(t, clone)
	if !repo.Shallow {
		t.Errorf("repo = %+v", repo)
	}
}

func TestLinkedWorktree(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	wt := filepath.Join(t.TempDir(), "wt")
	r.Git("worktree", "add", "-q", "-b", "feature", wt)
	wtReal, _ := filepath.EvalSymlinks(wt)

	repo := discover(t, wt)
	if !repo.LinkedWorktree || repo.Root != wtReal || repo.Branch != "feature" {
		t.Errorf("repo = %+v", repo)
	}
	if repo.CommonDir != filepath.Join(r.Dir, ".git") || repo.GitDir == repo.CommonDir {
		t.Errorf("GitDir/CommonDir = %q / %q", repo.GitDir, repo.CommonDir)
	}
	// The main worktree of the same repository is still a plain repository.
	if main := discover(t, r.Dir); main.LinkedWorktree {
		t.Errorf("main worktree misdetected: %+v", main)
	}
}

func TestHooksPath(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")

	abs := filepath.Join(t.TempDir(), "my hooks")
	r.Git("config", "core.hooksPath", abs)
	if got := discover(t, r.Dir).HooksPath; got != abs {
		t.Errorf("absolute core.hooksPath: got %q, want %q", got, abs)
	}
	if _, err := os.Stat(abs); !os.IsNotExist(err) {
		t.Error("Discover must not create the hooks directory")
	}

	r.Git("config", "core.hooksPath", ".githooks")
	want := filepath.Join(r.Dir, ".githooks")
	if got := discover(t, r.Dir).HooksPath; got != want {
		t.Errorf("relative core.hooksPath: got %q, want %q", got, want)
	}
	if got := discover(t, filepath.Join(r.Dir, "sub", "..")).HooksPath; got != want {
		t.Errorf("relative core.hooksPath from another cwd: got %q, want %q", got, want)
	}
}

func TestMergeInProgress(t *testing.T) {
	r := testutil.NewRepo(t)
	conflict(t, r)
	r.GitFails("merge", "other")
	repo := discover(t, r.Dir)
	if !repo.Merging {
		t.Errorf("repo = %+v", repo)
	}
}

func TestRebaseInProgress(t *testing.T) {
	r := testutil.NewRepo(t)
	conflict(t, r)
	r.GitFails("rebase", "other")
	repo := discover(t, r.Dir)
	if !repo.Rebasing {
		t.Errorf("repo = %+v", repo)
	}
}

func TestCherryPickInProgress(t *testing.T) {
	r := testutil.NewRepo(t)
	other := conflict(t, r)
	r.GitFails("cherry-pick", other)
	repo := discover(t, r.Dir)
	if !repo.CherryPicking {
		t.Errorf("repo = %+v", repo)
	}
}

func TestRevertInProgress(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("f.txt", "1\n", "one")
	target := r.CommitFile("f.txt", "2\n", "two")
	r.CommitFile("f.txt", "3\n", "three")
	r.GitFails("revert", target)
	repo := discover(t, r.Dir)
	if !repo.Reverting {
		t.Errorf("repo = %+v", repo)
	}
}

func TestDiscoverDoesNotModifyTheRepository(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	// Make the index stale without changing content: a plain "git status"
	// would rewrite the index to refresh it.
	if err := os.Chtimes(filepath.Join(r.Dir, "a.txt"), fileTime(), fileTime()); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(r.Dir, ".git", "index")
	before, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	beforeBytes, _ := os.ReadFile(index)

	discover(t, r.Dir)

	after, _ := os.Stat(index)
	afterBytes, _ := os.ReadFile(index)
	if !after.ModTime().Equal(before.ModTime()) || string(beforeBytes) != string(afterBytes) {
		t.Error("Discover rewrote the index; detection must be read-only")
	}
}

func fileTime() time.Time { return time.Now().Add(2 * time.Hour) }
