package schedule

import "time"

// Allocate chooses the instant for one new commit. Days, "today" and the
// spread-out slots are wall-clock dates and times in p.Location (UTC when
// nil); ledger items fall on the date their own time shows.
//
// Without a requested date: if today has capacity the commit keeps the
// current time. If today is full it moves to the next day with capacity —
// tomorrow, or the day after if tomorrow is full too, and so on — at the first
// free spread-out slot (midnight, then one Spacing apart on the wall clock;
// a slot a DST change skips is skipped too, one that happens twice takes the
// earlier instant).
//
// With a requested date (and optionally a time of day): the request is honored
// exactly or refused. A full day is a *DayFullError, never silently moved, and
// dates and times already past are ErrPast; a time the clocks skip is
// ErrNoSuchTime. Force skips the capacity check for that one commit and
// reports Bypassed when the day was already full.
//
// NotBefore moves "now" forward to the parent's time: a natural commit on top
// of a commit scheduled for later today keeps that later time; on top of one
// scheduled for a later day it takes that day's first free slot after the
// parent. Explicit dates or times before NotBefore are ErrBeforeParent.
func Allocate(req CommitRequest, items []LedgerItem, p Policy) (Allocation, error) {
	if err := validate(req, p); err != nil {
		return Allocation{}, err
	}
	loc := p.loc()
	now := req.Now.In(loc).Truncate(time.Second)
	today := civil(now)
	floor := ceilSecond(req.NotBefore).In(loc)
	if req.NotBefore.IsZero() {
		floor = time.Time{}
	}
	start := now
	if floor.After(start) {
		start = floor
	}
	occ := newOccupancy(items, req.RepositoryID)

	if req.Date == nil {
		return allocateNatural(req, p, occ, now, today, start)
	}
	return allocateRequested(req, p, occ, now, today, floor, start)
}

func allocateNatural(req CommitRequest, p Policy, occ occupancy, now, today, start time.Time) (Allocation, error) {
	reason := ReasonNow
	if start.After(now) {
		reason = ReasonAfterParent
	}
	first := civil(start)
	full := occ.count(first) >= p.Limit
	// A forced or exempt commit does not count, so it takes no slot: it
	// keeps the real time, or one second after the commit it builds on.
	if req.Force || (first.Equal(today) && !full) {
		// The next free second may be past midnight (now is 23:59:59 and
		// taken): that is not today, so look for the next day with room.
		if at := occ.free(start); req.Force || civil(at).Equal(first) {
			return finish(req, p, occ, now, first, reason, at, full), nil
		}
	}
	if first.Equal(today) {
		first = today.AddDate(0, 0, 1)
	}
	// From here on every candidate day is after today: spread-out slots, the
	// first at or after start.
	for i, d := 0, first; i < MaxSearchDays; i, d = i+1, d.AddDate(0, 0, 1) {
		full := occ.count(d) >= p.Limit
		if full {
			continue
		}
		at, err := firstFreeSlotFrom(d, start, p, occ)
		if err != nil {
			// No slot left after the parent on its day, or fewer slots
			// than the limit (a day a DST change shortens): try the next.
			continue
		}
		reason := ReasonOverflow
		if d.Equal(civil(start)) && start.After(now) && !today.Equal(d) {
			reason = ReasonAfterParent
		}
		return finish(req, p, occ, now, d, reason, at, false), nil
	}
	return Allocation{}, ErrHorizon
}

func allocateRequested(req CommitRequest, p Policy, occ occupancy, now, today, floor, start time.Time) (Allocation, error) {
	d := civil(*req.Date)
	if d.Before(today) {
		return Allocation{}, pastDate(d, p.loc())
	}
	if !floor.IsZero() && d.Before(civil(floor)) {
		return Allocation{}, beforeParent(d, floor)
	}
	full := occ.count(d) >= p.Limit
	if full && !req.Force {
		return Allocation{}, &DayFullError{Date: d, Limit: p.Limit}
	}

	var at time.Time
	switch {
	case req.At != nil:
		var ok bool
		if at, ok = wall(p.loc(), d, *req.At); !ok {
			return Allocation{}, noSuchTime(d, *req.At, p.loc())
		}
		if at.Before(now) {
			return Allocation{}, pastTime(at)
		}
		if at.Before(floor) {
			return Allocation{}, beforeParent(at, floor)
		}
	case d.Equal(today) && d.Equal(civil(start)):
		at = occ.free(start) // today without a time: keep the real time (or the parent's)
		if !civil(at).Equal(d) {
			return Allocation{}, ErrNoSlot // no second left today
		}
	default:
		var err error
		if at, err = firstFreeSlotFrom(d, start, p, occ); err != nil {
			return Allocation{}, err
		}
	}
	reason := ReasonRequested
	if at.Equal(now) {
		reason = ReasonNow
	}
	return finish(req, p, occ, now, d, reason, at, full), nil
}

func finish(req CommitRequest, p Policy, occ occupancy, now, d time.Time, reason Reason, at time.Time, wasFull bool) Allocation {
	count := occ.count(d)
	if !req.Force {
		count++
	}
	return Allocation{
		ScheduledAt: at.In(p.loc()),
		Reason:      reason,
		Bypassed:    req.Force && wasFull,
		SetDates:    !at.Equal(now),
		Usage:       newUsage(d, count, p.Limit),
	}
}

// firstFreeSlotFrom returns the earliest spread-out slot on day d (00:00,
// then every spacing on the wall clock) that exists, is not before start and
// that no entry occupies.
func firstFreeSlotFrom(d, start time.Time, p Policy, occ occupancy) (time.Time, error) {
	step := p.spacing()
	for tod := time.Duration(0); tod < day; tod += step {
		t, ok := wall(p.loc(), d, tod)
		if !ok || t.Before(start) {
			continue
		}
		if _, taken := occ.used[t.Unix()]; !taken {
			return t, nil
		}
	}
	return time.Time{}, ErrNoSlot
}

// ceilSecond rounds t up to a whole second (zero stays zero).
func ceilSecond(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	if r := t.Truncate(time.Second); r.Before(t) {
		return r.Add(time.Second)
	}
	return t
}

// spacing is the configured gap, shortened so that Limit commits fit in a day,
// in whole seconds and never below one second.
func (p Policy) spacing() time.Duration {
	step := p.Spacing
	if step == 0 {
		step = DefaultSpacing
	}
	if fit := day / time.Duration(p.Limit); fit < step {
		step = fit
	}
	step = step.Truncate(time.Second)
	if step < time.Second {
		step = time.Second
	}
	return step
}

func validate(req CommitRequest, p Policy) error {
	switch {
	case req.Now.IsZero():
		return invalid("current time is required")
	case req.RepositoryID == "":
		return invalid("repository ID is required")
	case req.Date != nil && req.Date.IsZero():
		return invalid("requested date is zero")
	case req.At != nil && req.Date == nil:
		return invalid("a time of day needs a date")
	case req.At != nil && (*req.At < 0 || *req.At >= day):
		return invalid("time of day %s is outside 00:00 to 23:59:59", *req.At)
	case p.Limit < 1:
		return invalid("daily limit must be positive, got %d", p.Limit)
	case p.Spacing < 0:
		return invalid("spacing must not be negative, got %s", p.Spacing)
	}
	return nil
}
