package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/gitargs"
	"github.com/Naveen77qwerty/git-drop/internal/queue"
	"github.com/Naveen77qwerty/git-drop/internal/schedule"
	"github.com/Naveen77qwerty/git-drop/internal/state"
	"github.com/spf13/cobra"
)

func newCommitCommand(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:   "commit [--date YYYY-MM-DD [--at HH:MM]] [git commit options]",
		Short: "Commit with a time from the daily schedule",
		Long: `Run git commit with author and committer dates from the schedule.

While today (in gitdrop's time zone, UTC unless set) is under the
repository's daily limit the commit keeps the current time. When today is
full you are asked for a date and time; the default is the next day with
room, at the first free hourly slot from 00:00.
Without a terminal the default is used. A commit is never dated before the
commit it builds on, so each branch stays in first-in, first-out order.

  --date YYYY-MM-DD   schedule on this day (refused if that day is full)
  --at HH:MM[:SS]     with --date: at exactly this time

Every git commit option works. --amend keeps the commit's author date (so the
count does not change); with --date it moves the commit. --fixup and --squash
commits keep the real time and never count. -C/-c reuse a message but take the
scheduled dates. Git's own --date and --reset-author are refused.`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCommit(cmd, opts, args, false)
		},
	}
}

func newForceCommand(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:   "force [git commit options]",
		Short: "Commit now even if today's limit is reached (recorded as forced)",
		Long: `Like gitdrop commit, but the daily limit is not checked: the commit keeps the
current time (or the --date/--at you give). It is marked forced in the queue
and never counts toward any day's limit, even after an amend or rebase.`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCommit(cmd, opts, args, true)
		},
	}
}

// errPrompt stops a locked section so the user can be asked a question
// without holding the state lock.
var errPrompt = errors.New("prompt")

func runCommit(cmd *cobra.Command, opts Options, args []string, force bool) error {
	p, err := gitargs.ParseCommit(args)
	if err != nil {
		return UsageError(err.Error())
	}
	if p.Help {
		return cmd.Help()
	}
	if p.DryRun {
		dir, err := opts.dir()
		if err != nil {
			return err
		}
		code, err := opts.Git.RunInteractive(cmd.Context(), dir, gitIO(opts), nil, append([]string{"commit"}, p.GitArgs...)...)
		if err != nil {
			return GitError("cannot run git", err)
		}
		return ExitStatus(code)
	}
	if p.ResetAuthor {
		return WithHint(UnsupportedError("--reset-author is not supported: gitdrop sets the author date itself"),
			"to move a commit to another time, use gitdrop commit --amend --date YYYY-MM-DD [--at HH:MM]")
	}
	s, err := openSession(opts)
	if err != nil {
		return err
	}
	if err := commitState(s.repo, p); err != nil {
		return err
	}
	if p.Amend {
		warnRewritingPushed(s)
	}

	switch {
	case p.Amend && p.Date == nil:
		return amendInPlace(s, p)
	case s.repo.Merging:
		return concludeMerge(s, p)
	case nothingToCommit(s, p):
		// Let Git say so, without taking a slot or asking for a date.
		code, err := s.rawRun(nil, append([]string{"commit"}, p.GitArgs...)...)
		if err != nil {
			return err
		}
		return ExitStatus(code)
	}

	fixup := p.Fixup
	var exclude []state.Key
	if p.Amend {
		// Moving HEAD to another time: it replaces HEAD, so it builds on
		// HEAD's parent and HEAD itself must not count against the new day.
		// It stays what it was: a forced commit stays forced and a fixup
		// a fixup, so neither takes a slot.
		head, err := git.ReadCommit(s.ctx, s.opts.Git, s.repo.Root, "HEAD")
		if err != nil {
			return GitError("cannot read HEAD", err)
		}
		if len(head.Parents) > 1 {
			return WithHint(UnsupportedError("--date and --at do not apply to a merge commit: it never counts, and it is dated after both sides"),
				"amend it without them: `gitdrop commit --amend`")
		}
		exclude = append(exclude, queue.KeyOf(head))
		fixup = fixup || queue.Exempt(head.Subject)
		if !force {
			if force, err = s.wasForced(head.ID); err != nil {
				return err
			}
		}
	}
	kind, reason := state.KindCommit, ""
	switch {
	case force:
		kind = state.KindForce
	case fixup:
		kind = state.KindFixup
	}
	req := schedule.CommitRequest{RepositoryID: s.id, Now: s.now, Date: p.Date, At: p.At, Force: force || fixup}
	if p.Amend {
		req.NotBefore = s.floorAfter("HEAD^")
		reason = "moved with --amend"
	} else {
		req.NotBefore = s.floorAfter("HEAD")
	}
	return scheduledCommit(s, scheduled{
		req: req, kind: kind, forced: force, reason: reason, exclude: exclude, replaces: p.Amend,
		build: func(slot time.Time) ([]string, []string) {
			d := git.FormatDate(slot)
			return append([]string{"commit", "--date=" + d}, p.GitArgs...), []string{"GIT_AUTHOR_DATE=" + d, "GIT_COMMITTER_DATE=" + d}
		},
	})
}

// nothingToCommit reports whether a plain new commit has nothing to record:
// nothing staged, and with -a no tracked change either. When the command line
// picks the changes itself (pathspecs, -p, ...) only Git can tell, so it is
// left to Git. So is a fixup: --fixup=reword: commits only a new message.
func nothingToCommit(s *session, p gitargs.Commit) bool {
	if p.Amend || p.AllowEmpty || p.Selects || p.Fixup {
		return false
	}
	// git diff --quiet exits 1 when there are changes; any other failure
	// also counts as "changed", so Git gets to decide.
	changed := func(args ...string) bool {
		_, err := s.opts.Git.Run(s.ctx, s.repo.Root, args...)
		return err != nil
	}
	if changed("diff", "--cached", "--quiet") {
		return false
	}
	return !p.All || !changed("diff", "--quiet")
}

// commitState refuses repository states in which gitdrop cannot schedule a
// commit, naming the Git command that finishes the operation.
func commitState(repo git.Repository, p gitargs.Commit) error {
	switch {
	case repo.Shallow:
		return WithHint(UnsupportedError("this is a shallow clone, so today's commits cannot be counted reliably"), "run `git fetch --unshallow` first")
	// A revert's commit is a new commit of the user's, so it is scheduled
	// like any other. Finishing a cherry-pick with git commit would keep the
	// original's author date, which scheduling would overwrite.
	case repo.CherryPicking || (repo.Sequencer && !repo.Merging && !repo.Reverting):
		return WithHint(UnsupportedError("a cherry-pick is in progress"),
			"finish it with `gitdrop cherry-pick --continue` (or commit with plain Git: `gitdrop git commit`)")
	case repo.Rebasing && !p.Amend && !p.Fixup:
		return WithHint(UnsupportedError("a rebase is in progress; only --amend, --fixup and --squash are scheduled during a rebase"),
			"finish the rebase with `gitdrop rebase --continue`, or commit with plain Git: `gitdrop git commit`")
	case repo.Detached && !repo.Rebasing:
		return WithHint(UnsupportedError("HEAD is detached, so the commit would not be on any branch's queue"),
			"switch to a branch first (`git switch <branch>`), or commit with plain Git: `gitdrop git commit`")
	}
	return nil
}

// scheduled describes one commit-creating Git run that takes a slot.
type scheduled struct {
	req      schedule.CommitRequest
	kind     state.EntryKind
	forced   bool
	reason   string // overrides the allocation reason in the queue
	exclude  []state.Key
	replaces bool // the new commit replaces HEAD (amend)
	// build returns the Git arguments and extra environment for a slot.
	build func(slot time.Time) (args, env []string)
}

// scheduledCommit reserves a slot, runs Git, and records the resulting commit
// in the queue. The reservation is released (and the slot freed) if Git does
// not create a commit. Git's exit status is returned.
func scheduledCommit(s *session, sc scheduled) error {
	email, err := s.email()
	if err != nil {
		return err
	}
	oldHead := s.head()
	var seq int64
	var alloc schedule.Allocation
	var hold *os.File // the reservation's lock, held until Git is done
	prompted := false
	for {
		var allocErr error
		err := s.withQueue(func(st *state.Store, q *state.Queue, _ queue.Snapshot) error {
			items, err := s.usage(*q, sc.exclude...)
			if err != nil {
				return err
			}
			a, err := schedule.Allocate(sc.req, items, s.policy())
			if err == nil && sc.req.At != nil && taken(items, s.id, a.ScheduledAt) {
				err = fmt.Errorf("%w: %s", errTimeTaken, s.fmtTime(a.ScheduledAt))
			}
			if err != nil {
				allocErr = err
				if prompted {
					// Offer a free slot again, not the refused one: a
					// proposal accepted at another prompt meanwhile is
					// taken now.
					def := sc.req
					def.Date, def.At = nil, nil
					if d, err := schedule.Allocate(def, items, s.policy()); err == nil {
						alloc = d
					}
				}
				return errPrompt
			}
			alloc = a
			if a.Reason == schedule.ReasonOverflow && sc.req.Date == nil && !prompted && s.opts.Interactive() {
				return errPrompt
			}
			reason := string(a.Reason)
			if sc.reason != "" {
				reason = sc.reason
			}
			e := q.Append(state.Entry{
				Kind: sc.kind, State: state.EntryReserved, Branch: s.repo.Branch,
				Key:         state.Key{Email: strings.ToLower(email), AuthorUnix: a.ScheduledAt.Unix()},
				ScheduledAt: a.ScheduledAt, Reason: reason, Forced: sc.forced,
				PID: os.Getpid(), CreatedAt: s.now, UpdatedAt: s.now,
			})
			seq = e.Seq
			f, err := st.HoldReservation(s.id, seq)
			if err != nil {
				return StateError("cannot lock the reservation", err)
			}
			hold = f
			return nil
		})
		switch {
		case err == nil:
		case errors.Is(err, errPrompt) && allocErr != nil && prompted:
			fmt.Fprintf(s.opts.Err, "gitdrop: %v\n", allocErr)
			if err := s.askDate(&sc.req, alloc); err != nil {
				return err
			}
			continue
		case errors.Is(err, errPrompt) && allocErr != nil:
			return scheduleError(allocErr)
		case errors.Is(err, errPrompt):
			prompted = true
			if err := s.askDate(&sc.req, alloc); err != nil {
				return err
			}
			continue
		default:
			return err
		}
		break
	}

	args, env := sc.build(alloc.ScheduledAt)
	code, runErr := s.rawRunHolding(hold, env, args...)

	var final state.Entry
	err = s.locked(func(st *state.Store) error {
		st.DropReservation(s.id, seq, hold)
		q, err := st.LoadQueue(s.id)
		if err != nil {
			return err
		}
		i := findSeq(q, seq)
		if i >= 0 {
			newHead := s.head()
			e := &q.Entries[i]
			// HEAD moved: Git wrote the commit, even if it then exited
			// nonzero (Ctrl-C, or a closed pipe while it printed). Unless
			// the new HEAD lacks the reserved author time: another command,
			// gitdrop or plain Git, committed while Git ran here (with its
			// editor open, say).
			var c git.Commit
			if runErr == nil && newHead != "" && newHead != oldHead {
				if c, err = git.ReadCommit(s.ctx, s.opts.Git, s.repo.Root, newHead); err != nil {
					return err
				}
			}
			if c.ID != "" && c.AuthorDate.Unix() == alloc.ScheduledAt.Unix() {
				e.State, e.PID, e.CommitID, e.Key = state.EntryQueued, 0, c.ID, queue.KeyOf(c)
				e.ScheduledAt, e.UpdatedAt = c.Latest().UTC(), s.now
				// A fixup takes no slot. One whose subject was edited
				// into a normal one would count all the same: it is a
				// commit made past the limit, like a forced one.
				if sc.kind == state.KindFixup && !queue.Exempt(c.Subject) {
					e.Forced = true
				}
				if sc.replaces {
					supersede(&q, oldHead, s.now)
				}
			} else {
				e.State, e.PID, e.UpdatedAt = state.EntryCanceled, 0, s.now
			}
			final = *e
		}
		if _, err := queue.Sync(s.ctx, s.queueRepo(st), &q, s.now); err != nil {
			return GitError("cannot read the repository's commits", err)
		}
		return st.SaveQueue(s.id, q)
	})
	if runErr != nil {
		return runErr
	}
	if err != nil {
		return err
	}
	if final.State == state.EntryQueued {
		fmt.Fprintf(s.opts.Err, "gitdrop: #%d queued for %s (%s)\n", final.Seq, s.fmtTime(final.ScheduledAt), s.describe(alloc, sc, final, email))
	}
	return ExitStatus(code)
}

// wasForced reports whether commit is queued as made with gitdrop force.
func (s *session) wasForced(commit string) (bool, error) {
	forced := false
	err := s.withQueue(func(_ *state.Store, q *state.Queue, _ queue.Snapshot) error {
		for _, e := range q.Entries {
			if e.State == state.EntryQueued && e.CommitID == commit && (e.Forced || e.Kind == state.KindForce) {
				forced = true
			}
		}
		return nil
	})
	return forced, err
}

// supersede drops the queue entry of a commit an amend replaced.
func supersede(q *state.Queue, commit string, now time.Time) {
	for i := range q.Entries {
		if e := &q.Entries[i]; e.State == state.EntryQueued && e.CommitID == commit {
			e.State, e.UpdatedAt = state.EntryDropped, now
		}
	}
}

// errTimeTaken refuses an exact time another commit already has: the
// second is how a commit is found again, so no two may share it.
var errTimeTaken = errors.New("requested time is taken by another commit")

// taken reports whether a commit or reservation of the repository holds the
// second of at.
func taken(items []schedule.LedgerItem, id string, at time.Time) bool {
	for _, it := range items {
		if it.RepositoryID != id || it.ScheduledAt.Unix() != at.Unix() {
			continue
		}
		switch it.Status {
		case schedule.StatusReserved, schedule.StatusCommitted:
			return true
		}
	}
	return false
}

func findSeq(q state.Queue, seq int64) int {
	for i, e := range q.Entries {
		if e.Seq == seq {
			return i
		}
	}
	return -1
}

// describe says how the commit recorded as e counts, as queue --explain
// will; email is the user's.
func (s *session) describe(a schedule.Allocation, sc scheduled, e state.Entry, email string) string {
	u := a.Usage
	day := u.Date.Format("2006-01-02")
	switch {
	case e.Key.Email != "" && !strings.EqualFold(e.Key.Email, email):
		return "another author: does not count"
	case sc.kind == state.KindFixup && e.Forced:
		return "forced: does not count" // its subject no longer marks a fixup
	case sc.kind == state.KindFixup:
		return "fixup: does not count"
	case sc.forced && a.Bypassed:
		return fmt.Sprintf("forced past the limit: %s already had %d of %d", day, u.Count, u.Limit)
	case sc.forced:
		return "forced: does not count"
	case a.Reason == schedule.ReasonOverflow:
		full := "today is full"
		if first := later(sc.req.Now, sc.req.NotBefore); !sameDay(first, sc.req.Now, s.zone) {
			full = first.In(s.zone).Format("2006-01-02") + " is full"
		}
		return fmt.Sprintf("%s; %d of %d on %s", full, u.Count, u.Limit, day)
	case a.Reason == schedule.ReasonAfterParent:
		return fmt.Sprintf("after the commit it builds on; %d of %d on %s", u.Count, u.Limit, day)
	default:
		return fmt.Sprintf("%d of %d on %s", u.Count, u.Limit, day)
	}
}

// scheduleError turns a scheduler refusal into a classified error.
func scheduleError(err error) error {
	var full *schedule.DayFullError
	switch {
	case errors.As(err, &full):
		return WithHint(SafetyError(err.Error()), "pick another date, or use `gitdrop force` to go over the limit")
	case errors.Is(err, schedule.ErrPast), errors.Is(err, schedule.ErrBeforeParent), errors.Is(err, schedule.ErrNoSlot),
		errors.Is(err, schedule.ErrNoSuchTime), errors.Is(err, errTimeTaken):
		return UnsupportedError(err.Error())
	default:
		return StateError("cannot schedule the commit", err)
	}
}

// askDate asks when to schedule a commit whose day is full. Enter accepts
// the proposed slot, a date (and optional time) picks another, q cancels.
func (s *session) askDate(req *schedule.CommitRequest, proposed schedule.Allocation) error {
	if !proposed.ScheduledAt.IsZero() && req.Date == nil {
		limit := plural(proposed.Usage.Limit, "commit", "commits")
		if first := later(s.now, req.NotBefore); sameDay(first, s.now, s.zone) {
			fmt.Fprintf(s.opts.Err, "gitdrop: today (%s %s) has reached its limit of %s.\n", s.now.Format("2006-01-02"), s.zone, limit)
		} else {
			fmt.Fprintf(s.opts.Err, "gitdrop: %s (%s), the day of the commit this builds on, has reached its limit of %s.\n", first.In(s.zone).Format("2006-01-02"), s.zone, limit)
		}
	}
	if s.reader == nil {
		s.reader = bufio.NewReader(s.opts.In)
	}
	for {
		fmt.Fprintf(s.opts.Err, "Schedule for %s? [Enter = yes, YYYY-MM-DD [HH:MM] = another time, q = cancel]: ", s.fmtTime(proposed.ScheduledAt))
		line, err := s.reader.ReadString('\n')
		if err != nil && line == "" {
			return WithHint(errors.New("no answer: commit canceled"), "give --date YYYY-MM-DD [--at HH:MM] to schedule without a prompt")
		}
		answer := strings.TrimSpace(line)
		switch strings.ToLower(answer) {
		case "", "y", "yes":
			// The proposed slot as a date and wall-clock time in the zone.
			local := proposed.ScheduledAt.In(s.zone)
			y, m, dd := local.Date()
			h, mi, sec := local.Clock()
			d := time.Date(y, m, dd, 0, 0, 0, 0, time.UTC)
			at := time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute + time.Duration(sec)*time.Second
			req.Date, req.At = &d, &at
			return nil
		case "q", "n", "no", "quit", "cancel":
			return errors.New("commit canceled")
		}
		fields := strings.Fields(answer)
		if len(fields) > 2 {
			fmt.Fprintln(s.opts.Err, "gitdrop: answer with YYYY-MM-DD, YYYY-MM-DD HH:MM, Enter or q")
			continue
		}
		d, err := time.Parse("2006-01-02", fields[0])
		if err != nil {
			fmt.Fprintf(s.opts.Err, "gitdrop: %q is not a date (YYYY-MM-DD)\n", fields[0])
			continue
		}
		var at *time.Duration
		if len(fields) == 2 {
			t, err := gitargs.ParseTimeOfDay(fields[1])
			if err != nil {
				fmt.Fprintf(s.opts.Err, "gitdrop: %v\n", err)
				continue
			}
			at = &t
		}
		req.Date, req.At = &d, at
		return nil
	}
}

// amendInPlace runs git commit --amend keeping the author date, so the
// commit stays on its day. The committer date becomes now, unless the commit
// is scheduled for later than now (then it is kept), so a waiting commit stays
// waiting.
func amendInPlace(s *session, p gitargs.Commit) error {
	if s.repo.HeadID == "" {
		return UnsupportedError("there is no commit to amend yet")
	}
	old, err := git.ReadCommit(s.ctx, s.opts.Git, s.repo.Root, "HEAD")
	if err != nil {
		return GitError("cannot read HEAD", err)
	}
	committer := later(old.CommitterDate, s.now).In(s.zone)
	// --date keeps the author date even with -C/-c, which would take the
	// other commit's.
	args := append([]string{"commit", "--date=" + git.FormatDate(old.AuthorDate)}, p.GitArgs...)
	code, err := s.rawRun([]string{"GIT_COMMITTER_DATE=" + git.FormatDate(committer)}, args...)
	if err != nil {
		return err
	}
	var amended *state.Entry
	err = s.locked(func(st *state.Store) error {
		q, err := st.LoadQueue(s.id)
		if err != nil {
			return err
		}
		newHead := s.head()
		// Amended, whatever Git's exit status, if the new HEAD keeps the
		// old commit's author time, as the amend does; a commit made
		// meanwhile by another command has its own (see scheduledCommit).
		var c git.Commit
		if newHead != "" && newHead != old.ID {
			if c, err = git.ReadCommit(s.ctx, s.opts.Git, s.repo.Root, newHead); err != nil {
				return err
			}
		}
		ours := c.ID != "" && c.AuthorDate.Unix() == old.AuthorDate.Unix()
		if ours {
			for i := range q.Entries {
				if e := &q.Entries[i]; e.State == state.EntryQueued && e.CommitID == old.ID {
					e.CommitID, e.Key, e.ScheduledAt, e.UpdatedAt = c.ID, queue.KeyOf(c), c.Latest().UTC(), s.now
					if e.Kind == state.KindFixup && !queue.Exempt(c.Subject) {
						e.Forced = true // see scheduledCommit
					}
				}
			}
		}
		if _, err := queue.Sync(s.ctx, s.queueRepo(st), &q, s.now); err != nil {
			return GitError("cannot read the repository's commits", err)
		}
		for i := range q.Entries {
			if e := q.Entries[i]; e.State == state.EntryQueued && e.CommitID == newHead && ours {
				amended = &e
			}
		}
		return st.SaveQueue(s.id, q)
	})
	if err != nil {
		return err
	}
	if amended != nil {
		fmt.Fprintf(s.opts.Err, "gitdrop: #%d amended; still queued for %s (author date kept, so the count is unchanged)\n", amended.Seq, s.fmtTime(amended.ScheduledAt))
	}
	return ExitStatus(code)
}

// concludeMerge finishes an in-progress merge. Merge commits never count; the
// commit is dated no earlier than either side, so the branch stays in order.
func concludeMerge(s *session, p gitargs.Commit) error {
	if p.Date != nil || p.At != nil {
		return WithHint(UnsupportedError("--date and --at do not apply when concluding a merge: a merge commit never counts, and it is dated after both sides"),
			"conclude it without them: `gitdrop commit` (or `gitdrop commit --no-edit` to keep Git's message)")
	}
	when := later(s.now, s.floorAfter("HEAD", "MERGE_HEAD"))
	return runRecorded(s, state.KindMerge, "merge concluded with gitdrop commit", git.DateEnv(when), append([]string{"commit"}, p.GitArgs...)...)
}

// runRecorded runs a commit-creating Git command and labels the commits it
// adds to the queue. It returns Git's exit status.
func runRecorded(s *session, kind state.EntryKind, reason string, env []string, args ...string) error {
	// Sync first, so commits made earlier with plain Git are adopted (and
	// keep their own labels) before the run.
	var since int64
	if err := s.withQueue(func(_ *state.Store, q *state.Queue, _ queue.Snapshot) error {
		since = q.NextSeq
		return nil
	}); err != nil {
		return err
	}
	oldHead := s.head()
	code, err := s.rawRun(env, args...)
	if err != nil {
		return err
	}
	newHead := s.head()
	made, err := s.madeBetween(oldHead, newHead)
	if err != nil {
		return err
	}
	if err := s.withQueue(func(_ *state.Store, q *state.Queue, _ queue.Snapshot) error {
		if newHead != "" && newHead != oldHead && s.repo.Branch != "" {
			if err := s.claimNew(q, s.repo.Branch, oldHead, newHead, kind == state.KindMerge); err != nil {
				return err
			}
		}
		// Only this run's commits: another terminal may commit meanwhile.
		tagMade(q, since, made, kind, reason, 0)
		return nil
	}); err != nil {
		return err
	}
	return ExitStatus(code)
}

// warnRewritingPushed warns before an amend replaces a commit that is
// already on the branch's upstream: the remote keeps the old one, so the
// next push has to choose how to reconcile the two.
func warnRewritingPushed(s *session) {
	if s.repo.HeadID == "" || s.repo.Branch == "" {
		return
	}
	up, err := s.opts.Git.Run(s.ctx, s.repo.Root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil {
		return // no upstream
	}
	if _, err := s.opts.Git.Run(s.ctx, s.repo.Root, "merge-base", "--is-ancestor", "HEAD", "@{upstream}"); err != nil {
		return // not pushed
	}
	fmt.Fprintf(s.opts.Err, "gitdrop: HEAD is already on %s; the amend rewrites a pushed commit, so push it with --force-with-lease\n", strings.TrimSpace(string(up.Stdout)))
}
