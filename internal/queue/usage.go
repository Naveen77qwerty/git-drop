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
	args := []string{"--no-merges", "--since=" + since.Format(time.RFC3339), "--branches", "--remotes"}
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
			ScheduledAt:  c.AuthorDate.UTC(),
			Status:       schedule.StatusCommitted,
			Force:        forced[k] || Exempt(c.Subject),
		})
	}
	for _, e := range q.Entries {
		if e.State == state.EntryReserved {
			items = append(items, schedule.LedgerItem{
				RepositoryID: r.ID, ScheduledAt: e.ScheduledAt,
				Status: schedule.StatusReserved, Force: e.Forced,
			})
		}
	}
	return items, nil
}
