// Package schedule decides which timestamp each commit gets. It is pure:
// no filesystem, clock, Git or environment access. Callers pass the current
// time and the relevant ledger entries, and persist what comes back.
package schedule

import (
	"errors"
	"fmt"
	"time"
)

const (
	// DefaultSpacing is the gap between commits that are spread across a day.
	DefaultSpacing = time.Hour
	// MaxSearchDays bounds how far ahead an overflowing commit is placed.
	MaxSearchDays = 3650

	day = 24 * time.Hour
)

// Status is a ledger entry's lifecycle state, as far as capacity is concerned.
type Status string

const (
	StatusReserved  Status = "reserved"
	StatusCommitted Status = "committed"
	StatusCanceled  Status = "canceled"
)

// consumesCapacity reports whether an entry in this status occupies a slot.
// Reserved and committed entries do; canceled ones do not.
func (s Status) consumesCapacity() bool {
	switch s {
	case StatusReserved, StatusCommitted:
		return true
	}
	return false
}

// LedgerItem is the part of a ledger entry the scheduler needs.
type LedgerItem struct {
	RepositoryID string
	ScheduledAt  time.Time
	Status       Status
	// Force marks a commit made past the cap. It occupies its time slot but
	// does not count toward the daily limit.
	Force bool
}

// Policy is the scheduling configuration for one repository.
type Policy struct {
	// Limit is the maximum number of non-forced commits per calendar day.
	Limit int
	// Spacing is the gap between spread-out commits. Zero means DefaultSpacing.
	// It is shortened if Limit commits would not otherwise fit in one day.
	Spacing time.Duration
	// Location decides "today", where a day starts and the wall-clock slots,
	// and the offset new commits carry. Nil means UTC.
	Location *time.Location
}

func (p Policy) loc() *time.Location {
	if p.Location == nil {
		return time.UTC
	}
	return p.Location
}

// CommitRequest asks for a timestamp for one new commit.
type CommitRequest struct {
	RepositoryID string
	// Now is the current time. It is an input so results are reproducible.
	Now time.Time
	// Date, when set, is the calendar date the user wants, in Policy.Location,
	// held as that date's UTC midnight (its time of day is ignored). Nil means "as soon as capacity allows".
	Date *time.Time
	// At, when set together with Date, is the exact wall-clock time of day in
	// Policy.Location, as an offset from midnight. Without At, the first free spread-out slot on Date
	// is used. It is invalid without Date.
	At *time.Duration
	// Force allows exceeding the daily limit for this one commit.
	Force bool
	// NotBefore, when set, is the earliest instant the commit may have:
	// normally one second after the commit it builds on. A branch's commits
	// are released in order (first in, first out), so a child scheduled before
	// its parent could never leave earlier anyway; the floor keeps the dates
	// honest. Zero means no constraint.
	NotBefore time.Time
}

// Reason says why a timestamp was chosen.
type Reason string

const (
	// ReasonNow: capacity remains today, so the commit keeps the current time
	// and no explicit dates are needed.
	ReasonNow Reason = "now"
	// ReasonOverflow: today is full, so the commit moved to the next day
	// with capacity, at the first free spread-out slot.
	ReasonOverflow Reason = "overflow"
	// ReasonRequested: the user chose the date (and possibly the time).
	ReasonRequested Reason = "requested"
	// ReasonAfterParent: the commit builds on one scheduled later than now,
	// so it was placed after that commit (FIFO order).
	ReasonAfterParent Reason = "after-parent"
)

// Allocation is the scheduler's answer. The caller persists it.
type Allocation struct {
	ScheduledAt time.Time // in Policy.Location
	Reason      Reason
	// Bypassed is true when Force was used on a day that was already full.
	Bypassed bool
	// SetDates is true when ScheduledAt differs from the request's Now, so the
	// commit must be created with explicit author and committer dates. When
	// false the commit simply keeps the real current time.
	SetDates bool
	// Usage is the chosen day's usage including this commit (unless forced).
	Usage Usage
}

// Usage is one repository's cap consumption for one UTC day.
type Usage struct {
	Date      time.Time // the calendar date, as midnight UTC
	Count     int
	Limit     int
	Remaining int
}

var (
	// ErrInvalid wraps problems with the request or policy.
	ErrInvalid = errors.New("invalid scheduling request")
	// ErrPast is returned when the requested date or time has already passed.
	ErrPast = errors.New("requested time is in the past")
	// ErrNoSlot is returned when a day has no free spread-out slot left.
	ErrNoSlot = errors.New("no free time slot on that day; choose an explicit time")
	// ErrHorizon is returned when no day with capacity exists within MaxSearchDays.
	ErrHorizon = errors.New("no day with free capacity within the search horizon")
	// ErrBeforeParent is returned when the requested date or time is earlier
	// than the commit it would build on.
	ErrBeforeParent = errors.New("requested time is before the commit it builds on")
	// ErrNoSuchTime is returned for a wall-clock time a DST change skips.
	ErrNoSuchTime = errors.New("requested time does not exist")
)

// DayFullError reports that an explicitly requested day is at its limit. The
// request is never silently moved to another day.
type DayFullError struct {
	Date  time.Time
	Limit int
}

func (e *DayFullError) Error() string {
	return fmt.Sprintf("%s is full: the daily limit of %d commits is reached", e.Date.Format("2006-01-02"), e.Limit)
}

func pastDate(d time.Time, loc *time.Location) error {
	return fmt.Errorf("%w: %s is before today (%s)", ErrPast, d.Format("2006-01-02"), loc)
}

func pastTime(t time.Time) error {
	return fmt.Errorf("%w: %s", ErrPast, t.Format(time.RFC3339))
}

func beforeParent(t, floor time.Time) error {
	return fmt.Errorf("%w: %s is before %s; a commit cannot be released before its parent",
		ErrBeforeParent, t.Format(time.RFC3339), floor.Add(-time.Second).Format(time.RFC3339))
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// civil returns the calendar date of t in t's own location, written as
// midnight UTC: a plain date that AddDate, Equal and Format handle. A commit
// read from Git carries its own offset, so it lands on the day it shows.
func civil(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// wall returns the instant at wall-clock time tod on date d (a civil date) in
// loc. ok is false when that time does not exist there (the hour a DST change
// skips); a time that happens twice gives the earlier instant.
func wall(loc *time.Location, d time.Time, tod time.Duration) (time.Time, bool) {
	y, m, dd := d.Date()
	h, mi, sec := int(tod/time.Hour), int(tod%time.Hour/time.Minute), int(tod%time.Minute/time.Second)
	naive := time.Date(y, m, dd, h, mi, sec, 0, time.UTC)
	var best time.Time
	// The offsets in force a day either side cover both sides of any
	// transition near this time.
	for _, probe := range []time.Duration{-day, 0, day} {
		_, off := naive.Add(probe).In(loc).Zone()
		t := naive.Add(-time.Duration(off) * time.Second)
		lt := t.In(loc)
		ly, lm, ld := lt.Date()
		lh, lmi, ls := lt.Clock()
		if ly == y && lm == m && ld == dd && lh == h && lmi == mi && ls == sec && (best.IsZero() || lt.Before(best)) {
			best = lt
		}
	}
	return best, !best.IsZero()
}

func noSuchTime(d time.Time, tod time.Duration, loc *time.Location) error {
	clock := fmt.Sprintf("%02d:%02d", int(tod/time.Hour), int(tod%time.Hour/time.Minute))
	if sec := int(tod % time.Minute / time.Second); sec != 0 {
		clock += fmt.Sprintf(":%02d", sec)
	}
	return fmt.Errorf("%w: %s %s does not exist in %s (the clocks skip it)", ErrNoSuchTime, d.Format("2006-01-02"), clock, loc)
}
