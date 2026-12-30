package git

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ConfigGet returns a configuration value as Git resolves it (all scopes), and
// whether it is set.
func ConfigGet(ctx context.Context, runner *Runner, dir, key string) (string, bool, error) {
	res, err := runner.Run(ctx, dir, "config", "--get", key)
	if err != nil {
		if exitCode(err) == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimRight(string(res.Stdout), "\n"), true, nil
}

// ConfigSetLocal writes key=value into the repository's own configuration
// (shared by its linked worktrees).
func ConfigSetLocal(ctx context.Context, runner *Runner, dir, key, value string) error {
	_, err := runner.Run(ctx, dir, "config", "--local", key, value)
	return err
}

// ConfigUnsetLocal removes key from the repository's own configuration. A key
// that is not set is not an error.
func ConfigUnsetLocal(ctx context.Context, runner *Runner, dir, key string) error {
	_, err := runner.Run(ctx, dir, "config", "--local", "--unset-all", key)
	if exitCode(err) == 5 {
		return nil
	}
	return err
}

// ConfigMatching returns every key matching the extended regular expression
// pattern, with its last value.
func ConfigMatching(ctx context.Context, runner *Runner, dir, pattern string, global ...string) (map[string]string, error) {
	res, err := runner.Run(ctx, dir, append(slices.Clip(global), "config", "--null", "--get-regexp", pattern)...)
	if exitCode(err) == 1 {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, rec := range strings.Split(strings.TrimSuffix(string(res.Stdout), "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		key, value, _ := strings.Cut(rec, "\n")
		out[key] = value
	}
	return out, nil
}

// AuthorIdentity returns the identity Git would record as the author of a new
// commit, honoring GIT_AUTHOR_* and user.* settings.
func AuthorIdentity(ctx context.Context, runner *Runner, dir string) (Identity, error) {
	res, err := runner.Run(ctx, dir, "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return Identity{}, err
	}
	line := strings.TrimSpace(string(res.Stdout))
	lt, gt := strings.Index(line, "<"), strings.LastIndex(line, ">")
	if lt < 0 || gt < lt {
		return Identity{}, fmt.Errorf("git var: unexpected identity %q", line)
	}
	return Identity{Name: strings.TrimSpace(line[:lt]), Email: line[lt+1 : gt]}, nil
}

// MappedEmail returns id's email after .mailmap: what %aE shows for a commit
// id authors.
func MappedEmail(ctx context.Context, runner *Runner, dir string, id Identity) (string, error) {
	res, err := runner.Run(ctx, dir, "check-mailmap", strings.TrimSpace(id.Name+" <"+id.Email+">"))
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(res.Stdout))
	lt, gt := strings.Index(line, "<"), strings.LastIndex(line, ">")
	if lt < 0 || gt < lt {
		return "", fmt.Errorf("git check-mailmap: unexpected contact %q", line)
	}
	return line[lt+1 : gt], nil
}

// MergeBases returns the best common ancestors of commit and the union of
// others (git merge-base --all), or none when they share no history.
func MergeBases(ctx context.Context, runner *Runner, dir, commit string, others ...string) ([]string, error) {
	res, err := runner.Run(ctx, dir, append([]string{"merge-base", "--all", commit}, others...)...)
	if exitCode(err) == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(res.Stdout)), nil
}

// Branch is one local branch and what it tracks.
type Branch struct {
	Name        string // short name, e.g. "main" or "feat/x"
	Tip         string
	TrackingRef string // e.g. refs/remotes/origin/main; empty without upstream
	Remote      string // upstream remote name; empty without upstream
	RemoteRef   string // e.g. refs/heads/main on the remote
	TrackingID  string // commit of TrackingRef; empty if never fetched
	// PushRemote is the remote git push sends the branch to:
	// branch.<name>.pushRemote, remote.pushDefault, then the upstream's.
	PushRemote string
}

// Branches lists local branches in ref order, with upstream information read
// locally (nothing contacts a remote).
func Branches(ctx context.Context, runner *Runner, dir string) ([]Branch, error) {
	const format = "%(refname:lstrip=2)%00%(objectname)%00%(upstream)%00%(upstream:remotename)%00%(upstream:remoteref)%00%(push:remotename)"
	res, err := runner.Run(ctx, dir, "for-each-ref", "--format="+format, "refs/heads/")
	if err != nil {
		return nil, err
	}
	tracking, err := TrackingRefs(ctx, runner, dir, "")
	if err != nil {
		return nil, err
	}
	var out []Branch
	for _, line := range splitLines(res.Stdout) {
		f := strings.Split(line, "\x00")
		if len(f) != 6 {
			return nil, fmt.Errorf("git for-each-ref: unexpected output %q", line)
		}
		b := Branch{Name: f[0], Tip: f[1], TrackingRef: f[2], Remote: f[3], RemoteRef: f[4], PushRemote: f[5]}
		b.TrackingID = tracking[b.TrackingRef]
		out = append(out, b)
	}
	return out, nil
}

// IsAncestor reports whether commit a is an ancestor of (or equal to) b.
func IsAncestor(ctx context.Context, runner *Runner, dir, a, b string) (bool, error) {
	_, err := runner.Run(ctx, dir, "merge-base", "--is-ancestor", a, b)
	switch {
	case err == nil:
		return true, nil
	case exitCode(err) == 1:
		return false, nil
	default:
		return false, err
	}
}

// RefsContaining returns the refs under prefix (for example "refs/remotes/")
// whose history contains commit.
func RefsContaining(ctx context.Context, runner *Runner, dir, commit, prefix string) ([]string, error) {
	res, err := runner.Run(ctx, dir, "for-each-ref", "--format=%(refname)", "--contains", commit, prefix)
	if err != nil {
		return nil, err
	}
	return splitLines(res.Stdout), nil
}

// MergeResult is the outcome of a merge computed without touching the
// working tree or index.
type MergeResult struct {
	Tree      string   // the merged tree (with conflict markers if not Clean)
	Conflicts []string // paths with conflicts
	Clean     bool
}

// MergeTree merges theirs into ours in memory (git merge-tree --write-tree).
// mergeBase may be empty to let Git find it. Needs Git 2.40 or newer.
func MergeTree(ctx context.Context, runner *Runner, dir, mergeBase, ours, theirs string) (MergeResult, error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages"}
	if mergeBase != "" {
		args = append(args, "--merge-base", mergeBase)
	}
	res, err := runner.Run(ctx, dir, append(args, ours, theirs)...)
	if err != nil && exitCode(err) != 1 {
		return MergeResult{}, err
	}
	lines := splitLines(res.Stdout)
	if len(lines) == 0 {
		return MergeResult{}, errors.New("git merge-tree: no tree in output")
	}
	return MergeResult{Tree: lines[0], Conflicts: lines[1:], Clean: err == nil}, nil
}

// CommitTree creates a commit object for tree with the given parents and
// message, without moving any ref. env sets identities and dates.
func CommitTree(ctx context.Context, runner *Runner, dir, tree string, parents []string, message string, env []string) (string, error) {
	args := []string{"commit-tree", tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	res, err := runner.RunEnv(ctx, dir, env, append(args, "-m", message)...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// Worktree is one working tree of a repository.
type Worktree struct {
	Path   string
	Head   string
	Branch string // short name; empty when detached or bare
}

// Worktrees lists the repository's working trees.
func Worktrees(ctx context.Context, runner *Runner, dir string) ([]Worktree, error) {
	res, err := runner.Run(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var out []Worktree
	var cur *Worktree
	for _, field := range strings.Split(string(res.Stdout), "\x00") {
		switch {
		case strings.HasPrefix(field, "worktree "):
			out = append(out, Worktree{Path: normalize(strings.TrimPrefix(field, "worktree "))})
			cur = &out[len(out)-1]
		case cur == nil:
		case strings.HasPrefix(field, "HEAD "):
			cur.Head = strings.TrimPrefix(field, "HEAD ")
		case strings.HasPrefix(field, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(field, "branch "), "refs/heads/")
		}
	}
	return out, nil
}

// DefaultBranch guesses the branch pull requests target: the remote's HEAD
// branch for remote, else init.defaultBranch, "main" or "master" if it exists
// locally, else fallback.
func DefaultBranch(ctx context.Context, runner *Runner, dir, remote, fallback string) string {
	if remote != "" {
		if res, err := runner.Run(ctx, dir, "symbolic-ref", "-q", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
			if name := strings.TrimPrefix(strings.TrimSpace(string(res.Stdout)), remote+"/"); name != "" && branchExists(ctx, runner, dir, name) {
				return name
			}
		}
	}
	candidates := []string{"main", "master"}
	if v, ok, _ := ConfigGet(ctx, runner, dir, "init.defaultBranch"); ok && v != "" {
		candidates = append([]string{v}, candidates...)
	}
	for _, name := range candidates {
		if branchExists(ctx, runner, dir, name) {
			return name
		}
	}
	return fallback
}

func branchExists(ctx context.Context, runner *Runner, dir, name string) bool {
	_, err := runner.Run(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+name)
	return err == nil
}

// BranchExists reports whether a local branch exists.
func BranchExists(ctx context.Context, runner *Runner, dir, name string) bool {
	return branchExists(ctx, runner, dir, name)
}
