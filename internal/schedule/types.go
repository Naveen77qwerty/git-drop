// Package schedule decides which UTC timestamp each commit gets. It is pure:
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
	StatusReserved         Status = "reserved"
	StatusCommitted        Status = "committed"
	StatusRecoveryRequired Status = "recovery_required"
	StatusCanceled         Status = "canceled"
)

// consumesCapacity reports whether an entry in this status occupies a slot.
// Reserved, committed and recovery-required entries do; canceled ones do not.
func (s Status) consumesCapacity() bool {
	switch s {
	case StatusReserved, StatusCommitted, StatusRecoveryRequired:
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
	// Limit is the maximum number of non-forced commits per UTC day.
	Limit int
	// Spacing is the gap between spread-out commits. Zero means DefaultSpacing.
	// It is shortened if Limit commits would not otherwise fit in one day.
	Spacing time.Duration
}

// CommitRequest asks for a timestamp for one new commit.
type CommitRequest struct {
	RepositoryID string
	// Now is the current time. It is an input so results are reproducible.
	Now time.Time
	// Date, when set, is the UTC calendar date the user wants (its time of day
	// is ignored). Nil means "as soon as capacity allows".
	Date *time.Time
	// At, when set together with Date, is the exact UTC time of day, as an
	// offset from midnight. Without At, the first free spread-out slot on Date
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
	// ReasonOverflow: today is full, so the commit moved to the next UTC day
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
	ScheduledAt time.Time // UTC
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
	Date      time.Time // UTC midnight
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

func pastDate(d time.Time) error {
	return fmt.Errorf("%w: %s is before today (UTC)", ErrPast, d.Format("2006-01-02"))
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

// dayStart returns UTC midnight of the day containing t. Truncate on a UTC
// time aligns to UTC days because the zero Time is itself a UTC midnight.
func dayStart(t time.Time) time.Time { return t.UTC().Truncate(day) }
