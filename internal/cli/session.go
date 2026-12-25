package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/config"
	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/queue"
	"github.com/Naveen77qwerty/git-drop/internal/schedule"
	"github.com/Naveen77qwerty/git-drop/internal/state"
)

// lockWait bounds how long a command waits for another gitdrop process.
const lockWait = 30 * time.Second

// idKey is the Git config key holding a repository's gitdrop ID.
const idKey = "gitdrop.id"

// session is one command's view of the repository it runs in.
type session struct {
	opts  Options
	ctx   context.Context
	dir   string
	repo  git.Repository
	id    string
	paths config.Paths
	cfg   config.Config
	zone  *time.Location // the configured time zone
	now   time.Time      // in zone
	// reader buffers answers to prompts, so typed-ahead input is not lost
	// between questions.
	reader *bufio.Reader
	mail   string // email's answer, once known
}

// openSession discovers the repository around the working directory,
// registers it on first use (a random gitdrop.id in its Git config and an
// entry in the registry), and loads the configuration.
func openSession(opts Options) (*session, error) {
	ctx := context.Background()
	dir, err := opts.dir()
	if err != nil {
		return nil, err
	}
	repo, err := git.Discover(ctx, opts.Git, dir)
	if err != nil {
		if errors.Is(err, git.ErrNotRepository) {
			return nil, WithHint(UnsupportedError("not inside a Git repository"), "run gitdrop from a repository's working tree (or `gitdrop init` to create one)")
		}
		return nil, GitError("cannot inspect the repository", err)
	}
	if repo.Bare {
		return nil, UnsupportedError("a bare repository has no working tree; gitdrop needs a normal clone")
	}
	paths, err := config.DefaultPaths(opts.Env, opts.Home)
	if err != nil {
		return nil, StateError("cannot locate gitdrop's files", err)
	}
	cfg, err := config.Load(paths)
	if err != nil {
		return nil, StateError("cannot load the configuration", err)
	}
	zone := cfg.Location()
	s := &session{opts: opts, ctx: ctx, dir: dir, repo: repo, paths: paths, cfg: cfg, zone: zone, now: opts.now().In(zone)}
	if err := s.register(); err != nil {
		return nil, err
	}
	return s, nil
}

// register makes sure the repository has an ID and a registry entry with its
// current root.
func (s *session) register() error {
	// The ID is read, and on first use created, under the state lock: two
	// commands starting at once in a new repository must agree on one.
	return s.locked(func(st *state.Store) error {
		id, ok, err := git.ConfigGet(s.ctx, s.opts.Git, s.repo.Root, idKey)
		if err != nil {
			return GitError("cannot read the repository configuration", err)
		}
		ok = ok && state.ValidRepoID(id)
		reg, err := st.LoadRegistry()
		if err != nil {
			return err
		}
		i := -1
		if ok {
			i = reg.Find(id)
		}
		if i >= 0 && reg.Repositories[i].Root != s.repo.Root && notThere(s.opts, reg.Repositories[i]) == "" {
			// The old root still holds this repository. A linked worktree
			// shares its Git directory: the same repository, whose entry
			// stays where the timer finds it. A copy (cp -r) has its own:
			// sharing the ID would mix the two queues, so it gets its own.
			if other, err := git.Discover(s.ctx, s.opts.Git, reg.Repositories[i].Root); err != nil || other.CommonDir == s.repo.CommonDir {
				s.id = id
				return nil
			}
			ok, i = false, -1
		}
		if !ok {
			buf := make([]byte, 16)
			if _, err := rand.Read(buf); err != nil {
				return StateError("cannot create a repository id", err)
			}
			id = hex.EncodeToString(buf)
			if err := git.ConfigSetLocal(s.ctx, s.opts.Git, s.repo.Root, idKey, id); err != nil {
				return GitError("cannot record the repository id", err)
			}
		}
		s.id = id
		switch {
		case i < 0:
			reg.Repositories = append(reg.Repositories, state.Repository{
				ID: id, Root: s.repo.Root, RegisteredAt: s.now,
			})
		case reg.Repositories[i].Root != s.repo.Root:
			reg.Repositories[i].Root = s.repo.Root // the directory moved
		default:
			return nil
		}
		return st.SaveRegistry(reg)
	})
}

// locked runs fn while holding the state lock.
func (s *session) locked(fn func(*state.Store) error) error {
	ctx, cancel := context.WithTimeout(s.ctx, lockWait)
	defer cancel()
	err := state.WithLock(ctx, s.paths.StateDir, fn)
	if errors.Is(err, context.DeadlineExceeded) {
		return WithHint(StateError("another gitdrop command is still running", err), "wait for it to finish, then try again")
	}
	var classified *Error
	if err != nil && !errors.As(err, &classified) {
		return StateError("gitdrop state", err)
	}
	return err
}

// queueRepo is the repository as the queue sees it. With st (the state lock
// held), reservations are judged by their locks.
func (s *session) queueRepo(st ...*state.Store) queue.Repo {
	r := queue.Repo{Runner: s.opts.Git, Dir: s.repo.Root, ID: s.id, Location: s.zone}
	if len(st) == 1 && st[0] != nil {
		store := st[0]
		r.ReservationAlive = func(e state.Entry) bool {
			alive, known := store.ReservationAlive(s.id, e.Seq)
			if !known {
				return queue.Alive(e.PID)
			}
			return alive
		}
	}
	return r
}

// withQueue loads the queue, reconciles it with the repository, runs fn and
// saves the result, all under the state lock. If fn fails nothing is saved.
func (s *session) withQueue(fn func(st *state.Store, q *state.Queue, snap queue.Snapshot) error) error {
	return s.locked(func(st *state.Store) error {
		q, err := st.LoadQueue(s.id)
		if err != nil {
			return err
		}
		snap, err := queue.Sync(s.ctx, s.queueRepo(st), &q, s.now)
		if err != nil {
			return GitError("cannot read the repository's commits", err)
		}
		if err := fn(st, &q, snap); err != nil {
			return err
		}
		return st.SaveQueue(s.id, q)
	})
}

// sync reconciles the queue with the repository and returns the lanes.
func (s *session) sync() (queue.Snapshot, state.Queue, error) {
	var snap queue.Snapshot
	var out state.Queue
	err := s.withQueue(func(_ *state.Store, q *state.Queue, sn queue.Snapshot) error {
		snap, out = sn, *q
		return nil
	})
	return snap, out, err
}

// limit is the repository's effective daily limit.
func (s *session) limit() int {
	n, _ := config.EffectiveDailyLimit(s.cfg, s.id, nil)
	return n
}

// policy is the scheduling policy for this repository.
func (s *session) policy() schedule.Policy {
	return schedule.Policy{Limit: s.limit(), Location: s.zone}
}

// email is the current user's author email after .mailmap, used for
// counting: each commit's address is compared after .mailmap too (%aE), so a
// .mailmap entry for your own address must apply to both sides.
func (s *session) email() (string, error) {
	if s.mail != "" {
		return s.mail, nil
	}
	id, err := git.AuthorIdentity(s.ctx, s.opts.Git, s.repo.Root)
	if err != nil {
		return "", WithHint(GitError("cannot determine who you are", err),
			"set your identity: git config --global user.email you@example.com")
	}
	if s.mail, err = git.MappedEmail(s.ctx, s.opts.Git, s.repo.Root, id); err != nil {
		return "", GitError("cannot read .mailmap", err)
	}
	return s.mail, nil
}

// usage returns the scheduler's view of the repository; q must be current.
// Commits with an excluded key are left out.
func (s *session) usage(q state.Queue, exclude ...state.Key) ([]schedule.LedgerItem, error) {
	email, err := s.email()
	if err != nil {
		return nil, err
	}
	items, err := queue.UsageItems(s.ctx, s.queueRepo(), q, email, s.now, s.repo.HeadID != "", exclude...)
	if err != nil {
		return nil, GitError("cannot count today's commits", err)
	}
	return items, nil
}

// floorAfter returns one second after the later date of each named commit
// that exists, or the zero time. It is the earliest time a commit built on
// them may have.
func (s *session) floorAfter(revs ...string) time.Time {
	var floor time.Time
	for _, rev := range revs {
		c, err := git.ReadCommit(s.ctx, s.opts.Git, s.repo.Root, rev)
		if err != nil {
			continue
		}
		if t := c.Latest().Add(time.Second); t.After(floor) {
			floor = t
		}
	}
	return floor.In(s.zone)
}

// later returns the later of a and b.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// rawRun runs git in the repository with the user's streams, on gitdrop's
// clock: a commit Git dates itself (a pull rebasing local commits, say) gets
// gitdrop's now as its committer date, unless env sets one.
// (rebase --committer-date-is-author-date still wins over this.)
func (s *session) rawRun(env []string, args ...string) (int, error) {
	return s.rawRunHolding(nil, env, args...)
}

// rawRunHolding is rawRun handing Git a lock file to hold while it runs.
func (s *session) rawRunHolding(lock *os.File, env []string, args ...string) (int, error) {
	if !hasEnv(env, "GIT_COMMITTER_DATE") {
		env = append(env, "GIT_COMMITTER_DATE="+git.FormatDate(s.now))
	}
	streams := gitIO(s.opts)
	if lock != nil {
		streams.ExtraFiles = []*os.File{lock}
	}
	code, err := s.opts.Git.RunInteractive(s.ctx, s.dir, streams, env, args...)
	if err != nil {
		return code, GitError("cannot run git", err)
	}
	return code, nil
}

func hasEnv(env []string, key string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			return true
		}
	}
	return false
}

// head returns the current HEAD commit ID, or "" if there is none.
func (s *session) head() string {
	id, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "HEAD")
	if err != nil {
		return ""
	}
	return id
}

// claimNew records the commits in old..new on branch that no queue entry
// stands for yet. Sync adopts new commits only on branches with a remote, so
// without this a command that makes commits through Git (cherry-pick, a
// concluded merge, a pull request merge) would leave them untracked in a
// repository without one. With onlyMerges just the merge commits are
// recorded: the commits a merge brings in keep their own history. Commits a
// remote already has (the merges a pull brings in) are not new. tagMade
// labels the new entries afterwards.
func (s *session) claimNew(q *state.Queue, branch, old, new string, onlyMerges bool) error {
	not, err := s.remoteBases(new)
	if err != nil {
		return GitError("cannot list the new commits", err)
	}
	if old != "" {
		not = append(not, old)
	}
	args := []string{"--topo-order", "--reverse", "--max-count=1000", new}
	if len(not) > 0 {
		args = append(append(args, "--not"), not...)
	}
	commits, err := git.Log(s.ctx, s.opts.Git, s.repo.Root, args...)
	if err != nil {
		return GitError("cannot list the new commits", err)
	}
	tracked := map[string]bool{}
	for _, e := range q.Entries {
		if e.State == state.EntryQueued {
			tracked[e.CommitID] = true
		}
	}
	for _, c := range commits {
		merge := len(c.Parents) > 1
		if tracked[c.ID] || (onlyMerges && !merge) {
			continue
		}
		kind := state.KindAdopted
		if merge {
			kind = state.KindMerge
		}
		q.Append(state.Entry{
			Kind: kind, State: state.EntryQueued, Branch: branch, CommitID: c.ID,
			Key: queue.KeyOf(c), ScheduledAt: c.Latest().UTC(), Merge: len(c.Parents) > 1, Reason: "made outside gitdrop",
			CreatedAt: s.now, UpdatedAt: s.now,
		})
	}
	return nil
}

// remoteBases returns where commit's history meets the remote-tracking
// branches: what commit shares with them is behind these. merge-base, not
// --not --remotes, for the reason queue.Sync gives.
func (s *session) remoteBases(commit string) ([]string, error) {
	tracking, err := git.TrackingRefs(s.ctx, s.opts.Git, s.repo.Root, "")
	if err != nil {
		return nil, err
	}
	var tips []string
	for _, id := range tracking {
		if !slices.Contains(tips, id) {
			tips = append(tips, id)
		}
	}
	if len(tips) == 0 {
		return nil, nil
	}
	slices.Sort(tips)
	return git.MergeBases(s.ctx, s.opts.Git, s.repo.Root, commit, tips...)
}

// madeBetween returns the commits in old..new, the ones a command that moved
// HEAD from old to new added to it; none if HEAD did not move.
func (s *session) madeBetween(old, new string) (map[string]bool, error) {
	made := map[string]bool{}
	if new == "" || new == old {
		return made, nil
	}
	args := []string{"rev-list", new}
	if old != "" {
		args = append(args, "--not", old)
	}
	res, err := s.opts.Git.Run(s.ctx, s.repo.Root, args...)
	if err != nil {
		return nil, GitError("cannot list the new commits", err)
	}
	for _, id := range strings.Fields(string(res.Stdout)) {
		made[id] = true
	}
	return made, nil
}

// tagMade labels the queue entries adopted since seq whose commit is in made
// (the commits a gitdrop-run Git command just made) with the kind and reason
// that made them. Another terminal can commit while a command runs: those
// entries are new too, but not the command's. For kind merge only merge
// commits are labelled (the merged-in commits keep their own history);
// otherwise only non-merge commits are. pr, if set, is recorded on all of
// those entries, the merged-in ones too.
func tagMade(q *state.Queue, since int64, made map[string]bool, kind state.EntryKind, reason string, pr int) {
	for i := range q.Entries {
		e := &q.Entries[i]
		if e.Seq < since || (e.Kind != state.KindAdopted && e.Kind != state.KindMerge) || !made[e.CommitID] {
			continue
		}
		if pr != 0 {
			e.PR = pr
		}
		if (kind == state.KindMerge) != (e.Kind == state.KindMerge) {
			continue
		}
		e.Kind, e.Reason = kind, reason
	}
}

// sameDay reports whether a and b fall on the same date in loc.
func sameDay(a, b time.Time, loc *time.Location) bool {
	ay, am, ad := a.In(loc).Date()
	by, bm, bd := b.In(loc).Date()
	return ay == by && am == bm && ad == bd
}

// fmtTime renders a time for people in loc, to the minute unless seconds
// matter: "2026-12-23 02:00 UTC", or with the offset in any other zone,
// "2026-12-23 02:00 +0530" (headers name the zone).
func fmtTime(t time.Time, loc *time.Location) string {
	t = t.In(loc)
	layout := "2006-01-02 15:04"
	if t.Second() != 0 {
		layout += ":05"
	}
	if loc == time.UTC {
		return t.Format(layout) + " UTC"
	}
	return t.Format(layout + " -0700")
}

// fmtTime renders t in the configured zone.
func (s *session) fmtTime(t time.Time) string { return fmtTime(t, s.zone) }

// zoneOf is the configured time zone, for commands that run without a
// session (the pre-push hook); UTC if the config cannot be read.
func zoneOf(opts Options) *time.Location {
	paths, err := config.DefaultPaths(opts.Env, opts.Home)
	if err != nil {
		return time.UTC
	}
	cfg, err := config.Load(paths)
	if err != nil {
		return time.UTC
	}
	return cfg.Location()
}

func short(id string) string {
	if len(id) > 7 {
		return id[:7]
	}
	return id
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
