package queue

import (
	"context"
	"strconv"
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

// Verdict says how one commit or reservation was counted.
type Verdict string

const (
	VerdictCounted     Verdict = "counted"
	VerdictRemembered  Verdict = "counted (remembered by the queue)"
	VerdictReserved    Verdict = "reserved (a commit in progress)"
	VerdictExempt      Verdict = "fixup/squash/amend: not counted"
	VerdictForced      Verdict = "forced: not counted"
	VerdictDuplicate   Verdict = "copy of an earlier commit: counted once"
	VerdictOtherAuthor Verdict = "another author: not counted"
	VerdictExcluded    Verdict = "being replaced: not counted"
)

// Seen is one commit (or reservation) the count looked at.
type Seen struct {
	ID      string // empty for a commit only the queue remembers, or a reservation
	Email   string
	Subject string
	At      time.Time // author time, with the offset that decides its day
	Verdict Verdict
	Item    *schedule.LedgerItem // what the scheduler gets; nil if nothing
}

// UsageItems returns what the scheduler needs to know about repository r on
// and after yesterday: every non-merge commit by email on any branch,
// remote-tracking ref or HEAD (once per key, so a commit and its rewritten
// copies count once), plus reservations in flight. Exempt and forced commits
// occupy their second but do not count. includeHead is false for a
// repository with no commits yet. Commits with an excluded key are left out
// (the commit an amend is about to replace).
func UsageItems(ctx context.Context, r Repo, q state.Queue, email string, now time.Time, includeHead bool, exclude ...state.Key) ([]schedule.LedgerItem, error) {
	seen, err := Census(ctx, r, q, email, now, includeHead, exclude...)
	if err != nil {
		return nil, err
	}
	var items []schedule.LedgerItem
	for _, c := range seen {
		if c.Item != nil {
			items = append(items, *c.Item)
		}
	}
	return items, nil
}

// Census is UsageItems with its reasons: every commit and reservation it
// looked at, with the verdict for each (`gitdrop queue --explain`).
func Census(ctx context.Context, r Repo, q state.Queue, email string, now time.Time, includeHead bool, exclude ...state.Key) ([]Seen, error) {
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
	seenKey := map[state.Key]bool{}
	excluded := map[state.Key]bool{}
	for _, k := range exclude {
		excluded[k] = true
	}
	var out []Seen
	item := func(at time.Time, status schedule.Status, force bool) *schedule.LedgerItem {
		return &schedule.LedgerItem{RepositoryID: r.ID, ScheduledAt: at, Status: status, Force: force}
	}
	for _, c := range commits {
		s := Seen{ID: c.ID, Email: c.MappedEmail, Subject: c.Subject, At: c.AuthorDate} // its own offset: the date it shows
		k := KeyOf(c)
		switch {
		case !strings.EqualFold(c.MappedEmail, email):
			s.Verdict = VerdictOtherAuthor
		case excluded[k]:
			s.Verdict = VerdictExcluded
		case seenKey[k]:
			s.Verdict = VerdictDuplicate
		default:
			seenKey[k] = true
			force := forced[k] || Exempt(c.Subject)
			s.Item = item(c.AuthorDate, schedule.StatusCommitted, force)
			switch {
			case forced[k]:
				s.Verdict = VerdictForced
			case force:
				s.Verdict = VerdictExempt
			default:
				s.Verdict = VerdictCounted
			}
		}
		out = append(out, s)
	}
	// The queue remembers every commit it has seen leave this clone, by key
	// and author time. That covers the commits the window above misses:
	// Git filters by committer date, and a commit rewritten with plain Git
	// (a rebasing pull, say) can have a committer date long before its
	// scheduled author date. The queue keeps no offset, so these fall on
	// the date they show in the configured zone.
	for _, e := range q.Entries {
		if (e.State != state.EntryQueued && e.State != state.EntryPushed) || e.Merge || e.Kind == state.KindMerge || e.Key.AuthorUnix < since.Unix() ||
			!strings.EqualFold(e.Key.Email, email) || seenKey[e.Key] || excluded[e.Key] {
			continue
		}
		seenKey[e.Key] = true
		at := time.Unix(e.Key.AuthorUnix, 0).In(r.loc())
		force := e.Forced || Exempt(e.Key.Subject)
		v := VerdictRemembered
		if force {
			v = VerdictForced
		}
		out = append(out, Seen{Email: e.Key.Email, Subject: e.Key.Subject, At: at, Verdict: v, Item: item(at, schedule.StatusCommitted, force)})
	}
	for _, e := range q.Entries {
		if e.State == state.EntryReserved {
			at := e.ScheduledAt.In(r.loc())
			out = append(out, Seen{Subject: "#" + strconv.FormatInt(e.Seq, 10), At: at, Verdict: VerdictReserved, Item: item(at, schedule.StatusReserved, e.Forced)})
		}
	}
	return out, nil
}
