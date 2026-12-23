package queue

import (
	"context"
	"strings"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/schedule"
	"github.com/Naveen77qwerty/git-drop/internal/state"
)

// usageWindow is how far back, before the start of today (UTC), commits are
// read for counting. Allocation only looks at today and later days; the slack
// covers commits whose committer date is a little older than their author date.
const usageWindow = 2 * 24 * time.Hour

// exemptPrefixes mark commits made to be folded into others by autosquash;
// they do not count toward the daily limit.
var exemptPrefixes = []string{"fixup! ", "squash! ", "amend! "}

// Exempt reports whether a commit subject is exempt from the daily limit.
func Exempt(subject string) bool {
	for _, p := range exemptPrefixes {
		if strings.HasPrefix(subject, p) {
			return true
		}
	}
	return false
}

// UsageItems returns what the scheduler needs to know about repository r on
// and after yesterday: every non-merge commit by email on any branch,
// remote-tracking ref or HEAD (once per key, so a commit and its rewritten
// copies count once), plus reservations in flight. Exempt and forced commits
// occupy their second but do not count. includeHead is false for a
// repository with no commits yet. Commits with an excluded key are left out
// (the commit an amend is about to replace).
func UsageItems(ctx context.Context, r Repo, q state.Queue, email string, now time.Time, includeHead bool, exclude ...state.Key) ([]schedule.LedgerItem, error) {
	since := now.UTC().Truncate(24 * time.Hour).Add(-usageWindow)
	// --since-as-filter, not --since: --since stops walking at the first
	// commit older than the window, so a commit dated before its parent (a
	// plain or rebased commit on top of one scheduled for later) would hide
	// the parent from the count.
	args := []string{"--no-merges", "--since-as-filter=" + since.Format(time.RFC3339), "--branches", "--remotes"}
	if includeHead {
		args = append(args, "HEAD")
	}
	commits, err := git.Log(ctx, r.Runner, r.Dir, args...)
	if err != nil {
		return nil, err
	}
	forced := map[state.Key]bool{}
	for _, e := range q.Entries {
		if e.Forced {
			forced[e.Key] = true
		}
	}
	seen := map[state.Key]bool{}
	for _, k := range exclude {
		seen[k] = true
	}
	var items []schedule.LedgerItem
	for _, c := range commits {
		if !strings.EqualFold(c.MappedEmail, email) {
			continue
		}
		k := KeyOf(c)
		if seen[k] {
			continue
		}
		seen[k] = true
		items = append(items, schedule.LedgerItem{
			RepositoryID: r.ID,
			ScheduledAt:  c.AuthorDate, // with its own offset: the date it shows
			Status:       schedule.StatusCommitted,
			Force:        forced[k] || Exempt(c.Subject),
		})
	}
	// The queue remembers every commit it has seen leave this clone, by key
	// and author time. That covers the commits the window above misses:
	// Git filters by committer date, and a commit rewritten with plain Git
	// (a rebasing pull, say) can have a committer date long before its
	// scheduled author date.
	for _, e := range q.Entries {
		if (e.State != state.EntryQueued && e.State != state.EntryPushed) || e.Merge || e.Kind == state.KindMerge || e.Key.AuthorUnix < since.Unix() ||
			!strings.EqualFold(e.Key.Email, email) || seen[e.Key] {
			continue
		}
		seen[e.Key] = true
		items = append(items, schedule.LedgerItem{
			RepositoryID: r.ID,
			ScheduledAt:  time.Unix(e.Key.AuthorUnix, 0).In(r.loc()),
			Status:       schedule.StatusCommitted,
			Force:        e.Forced || Exempt(e.Key.Subject),
		})
	}
	for _, e := range q.Entries {
		if e.State == state.EntryReserved {
			items = append(items, schedule.LedgerItem{
				RepositoryID: r.ID, ScheduledAt: e.ScheduledAt.In(r.loc()),
				Status: schedule.StatusReserved, Force: e.Forced,
			})
		}
	}
	return items, nil
}
