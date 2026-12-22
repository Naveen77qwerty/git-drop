package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotRepository is returned when the directory is not inside a Git repository.
var ErrNotRepository = errors.New("not a git repository")

// Repository is a read-only snapshot of a repository's identity and state.
// It needs Git 2.31 or newer (rev-parse --path-format).
type Repository struct {
	// Root is the working tree's top-level directory, symlinks resolved. It is
	// the identity used for registration. Empty for a bare repository.
	Root      string
	GitDir    string // this working tree's Git directory
	CommonDir string // the shared Git directory (equals GitDir unless linked)
	HooksPath string // effective hooks directory, honoring core.hooksPath

	Bare           bool
	Shallow        bool
	LinkedWorktree bool

	Branch   string // short branch name; empty when HEAD is detached
	Detached bool
	Empty    bool   // the branch has no commits yet
	HeadID   string // empty when Empty

	Merging       bool
	Rebasing      bool // a rebase or an am session
	CherryPicking bool
	Reverting     bool
	Sequencer     bool // a multi-commit cherry-pick or revert is queued
	UnmergedIndex bool

	Staged    bool // changes in the index
	Unstaged  bool // tracked files modified in the working tree
	Untracked bool
}

// UnsupportedError lists why a repository is outside what git-drop supports.
type UnsupportedError struct{ Reasons []string }

func (e *UnsupportedError) Error() string {
	return "unsupported repository state: " + strings.Join(e.Reasons, "; ")
}

// CheckSupported returns an *UnsupportedError naming every unsupported
// condition (each with a safe next step), or nil for a supported repository:
// a non-bare, non-shallow, non-linked working tree on a named branch with at
// least one commit and no merge, rebase, cherry-pick or revert in progress.
// A dirty working tree is supported: staged changes are what gets committed.
func (r Repository) CheckSupported() error {
	var reasons []string
	add := func(cond bool, reason string) {
		if cond {
			reasons = append(reasons, reason)
		}
	}
	add(r.Bare, "bare repository has no working tree to commit from; use a normal clone")
	add(r.Shallow, "shallow clone cannot be reasoned about safely; run `git fetch --unshallow` first")
	add(r.LinkedWorktree, "linked worktree is not supported yet; use the main working tree")
	add(r.Detached, "HEAD is detached; check out a branch first")
	add(r.Empty, "branch has no commits yet; make the first commit with plain git (not supported yet)")
	add(r.Merging, "a merge is in progress; finish or abort it first")
	add(r.Rebasing, "a rebase or am session is in progress; finish or abort it first")
	add(r.CherryPicking, "a cherry-pick is in progress; finish or abort it first")
	add(r.Reverting, "a revert is in progress; finish or abort it first")
	add(r.Sequencer && !r.CherryPicking && !r.Reverting, "a multi-commit cherry-pick or revert is in progress; finish or abort it first")
	add(r.UnmergedIndex, "the index has unresolved conflicts; resolve them first")
	if len(reasons) == 0 {
		return nil
	}
	return &UnsupportedError{Reasons: reasons}
}

// Discover inspects the repository containing cwd. It only reads: it never
// creates directories, changes configuration, takes optional locks or
// refreshes the index.
func Discover(ctx context.Context, runner *Runner, cwd string) (Repository, error) {
	statePaths := []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"}
	args := []string{"rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir",
		"--git-path", "hooks", "--is-bare-repository", "--is-shallow-repository"}
	for _, p := range statePaths {
		args = append(args, "--git-path", p)
	}
	res, err := runner.Run(ctx, cwd, args...)
	if err != nil {
		var ce *CommandError
		if errors.As(err, &ce) && strings.Contains(ce.Stderr, "not a git repository") {
			return Repository{}, fmt.Errorf("%w: %s", ErrNotRepository, cwd)
		}
		return Repository{}, err
	}
	lines := strings.Split(strings.TrimRight(string(res.Stdout), "\n"), "\n")
	if len(lines) != 5+len(statePaths) {
		return Repository{}, fmt.Errorf("git rev-parse: unexpected output (%d lines)", len(lines))
	}

	repo := Repository{
		GitDir:    normalize(lines[0]),
		CommonDir: normalize(lines[1]),
		HooksPath: normalize(lines[2]),
		Bare:      lines[3] == "true",
		Shallow:   lines[4] == "true",
	}
	repo.LinkedWorktree = repo.GitDir != repo.CommonDir
	flags := []*bool{&repo.Merging, &repo.CherryPicking, &repo.Reverting, &repo.Rebasing, &repo.Rebasing, &repo.Sequencer}
	for i, flag := range flags {
		if exists(lines[5+i]) {
			*flag = true
		}
	}

	if repo.Bare {
		return repo, nil
	}
	top, err := runner.Run(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return Repository{}, fmt.Errorf("%s is not inside a working tree: %w", cwd, err)
	}
	repo.Root = normalize(strings.TrimSpace(string(top.Stdout)))

	if err := readHead(ctx, runner, cwd, &repo); err != nil {
		return Repository{}, err
	}
	if err := readIndexState(ctx, runner, cwd, &repo); err != nil {
		return Repository{}, err
	}
	return repo, nil
}

func readHead(ctx context.Context, runner *Runner, cwd string, repo *Repository) error {
	ref, err := runner.Run(ctx, cwd, "symbolic-ref", "-q", "HEAD")
	switch {
	case err == nil:
		repo.Branch = strings.TrimPrefix(strings.TrimSpace(string(ref.Stdout)), "refs/heads/")
	case exitCode(err) == 1: // quiet failure: HEAD is not a symbolic ref
		repo.Detached = true
	default:
		return err
	}

	head, err := runner.Run(ctx, cwd, "rev-parse", "--verify", "-q", "HEAD")
	switch {
	case err == nil:
		repo.HeadID = strings.TrimSpace(string(head.Stdout))
	case exitCode(err) == 1 && !repo.Detached: // unborn branch
		repo.Empty = true
	default:
		return err
	}
	return nil
}

func readIndexState(ctx context.Context, runner *Runner, cwd string, repo *Repository) error {
	unmerged, err := runner.Run(ctx, cwd, "ls-files", "--unmerged", "-z")
	if err != nil {
		return err
	}
	repo.UnmergedIndex = len(bytes.TrimSpace(unmerged.Stdout)) > 0

	// --no-optional-locks stops status from opportunistically rewriting the
	// index, keeping detection read-only.
	status, err := runner.Run(ctx, cwd, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	if err != nil {
		return err
	}
	parseStatus(status.Stdout, repo)
	return nil
}

// parseStatus reads "XY path\0" records; renames and copies add a second
// "origin\0" field that must be skipped, not read as a record.
func parseStatus(out []byte, repo *Repository) {
	fields := bytes.Split(out, []byte{0})
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 3 {
			continue
		}
		x, y := f[0], f[1]
		switch {
		case x == '?' && y == '?':
			repo.Untracked = true
			continue
		case x == '!' && y == '!':
			continue
		}
		if x != ' ' {
			repo.Staged = true
		}
		if y != ' ' {
			repo.Unstaged = true
		}
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
	}
}

func exitCode(err error) int {
	var ce *CommandError
	if errors.As(err, &ce) {
		return ce.ExitCode
	}
	return -1
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// normalize cleans a path and resolves symlinks so the same repository always
// yields the same string.
func normalize(path string) string {
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}
