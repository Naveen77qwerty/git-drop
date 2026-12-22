package schedule

import "time"

// Allocate chooses the UTC timestamp for one new commit.
//
// Without a requested date: if today (UTC) has capacity the commit keeps the
// current time. If today is full it moves to the next UTC day with capacity —
// tomorrow, or the day after if tomorrow is full too, and so on — at the first
// free spread-out slot (midnight, then one Spacing apart).
//
// With a requested date (and optionally a time of day): the request is honored
// exactly or refused. A full day is a *DayFullError, never silently moved, and
// dates and times already past are ErrPast. Force skips the capacity check for
// that one commit and reports Bypassed when the day was already full.
func Allocate(req CommitRequest, items []LedgerItem, p Policy) (Allocation, error) {
	if err := validate(req, p); err != nil {
		return Allocation{}, err
	}
	now := req.Now.UTC().Truncate(time.Second)
	today := dayStart(now)
	occ := newOccupancy(items, req.RepositoryID)

	if req.Date == nil {
		return allocateNatural(req, p, occ, now, today)
	}
	return allocateRequested(req, p, occ, now, today)
}

func allocateNatural(req CommitRequest, p Policy, occ occupancy, now, today time.Time) (Allocation, error) {
	full := occ.count(today) >= p.Limit
	if !full || req.Force {
		return finish(req, p, occ, now, today, ReasonNow, now, full), nil
	}
	d := today
	for i := 0; i < MaxSearchDays; i++ {
		d = d.AddDate(0, 0, 1)
		if occ.count(d) >= p.Limit {
			continue
		}
		at, err := firstFreeSlot(d, p, occ)
		if err != nil {
			return Allocation{}, err
		}
		return finish(req, p, occ, now, d, ReasonOverflow, at, false), nil
	}
	return Allocation{}, ErrHorizon
}

func allocateRequested(req CommitRequest, p Policy, occ occupancy, now, today time.Time) (Allocation, error) {
	d := dayStart(*req.Date)
	if d.Before(today) {
		return Allocation{}, pastDate(d)
	}
	full := occ.count(d) >= p.Limit
	if full && !req.Force {
		return Allocation{}, &DayFullError{Date: d, Limit: p.Limit}
	}

	var at time.Time
	switch {
	case req.At != nil:
		at = d.Add(*req.At)
		if at.Before(now) {
			return Allocation{}, pastTime(at)
		}
	case d.Equal(today):
		at = now // today without a time: keep the real time
	default:
		var err error
		if at, err = firstFreeSlot(d, p, occ); err != nil {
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
		ScheduledAt: at.UTC(),
		Reason:      reason,
		Bypassed:    req.Force && wasFull,
		SetDates:    !at.Equal(now),
		Usage:       newUsage(d, count, p.Limit),
	}
}

// firstFreeSlot returns the earliest spread-out slot on day d that no entry
// occupies: d, d+spacing, d+2*spacing, ...
func firstFreeSlot(d time.Time, p Policy, occ occupancy) (time.Time, error) {
	step := p.spacing()
	for t := d; t.Before(d.Add(day)); t = t.Add(step) {
		if _, taken := occ.used[t]; !taken {
			return t, nil
		}
	}
	return time.Time{}, ErrNoSlot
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
