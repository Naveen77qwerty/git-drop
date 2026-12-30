package schedule

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var (
	now    = utc(2026, 12, 24, 15, 30, 45)
	policy = Policy{Limit: 20}
)

func req(opts ...func(*CommitRequest)) CommitRequest {
	r := CommitRequest{RepositoryID: "r", Now: now}
	for _, o := range opts {
		o(&r)
	}
	return r
}

func onDate(t time.Time) func(*CommitRequest) { return func(r *CommitRequest) { r.Date = &t } }
func atTime(d time.Duration) func(*CommitRequest) {
	return func(r *CommitRequest) { r.At = &d }
}
func forced(r *CommitRequest) { r.Force = true }

// fill returns n active entries for repo "r" at time at.
func fill(n int, at time.Time) []LedgerItem {
	items := make([]LedgerItem, n)
	for i := range items {
		items[i] = item("r", at, StatusCommitted)
	}
	return items
}

func mustAllocate(t *testing.T, r CommitRequest, items []LedgerItem, p Policy) Allocation {
	t.Helper()
	a, err := Allocate(r, items, p)
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	return a
}

func TestWithCapacityTodayKeepsTheCurrentTime(t *testing.T) {
	a := mustAllocate(t, req(), fill(19, now.Add(-time.Hour)), policy)
	if !a.ScheduledAt.Equal(now) || a.Reason != ReasonNow || a.SetDates || a.Bypassed {
		t.Errorf("allocation = %+v", a)
	}
	if a.Usage.Count != 20 || a.Usage.Remaining != 0 {
		t.Errorf("usage = %+v", a.Usage)
	}
}

func TestSubSecondNowIsTruncatedToTheSecond(t *testing.T) {
	r := req()
	r.Now = time.Date(2026, 12, 24, 15, 30, 45, 987_654_321, time.UTC)
	if a := mustAllocate(t, r, nil, policy); !a.ScheduledAt.Equal(now) || a.SetDates {
		t.Errorf("allocation = %+v", a)
	}
}

func TestFullTodayOverflowsToTomorrowAtMidnight(t *testing.T) {
	a := mustAllocate(t, req(), fill(20, now), policy)
	if want := utc(2026, 12, 25, 0, 0, 0); !a.ScheduledAt.Equal(want) {
		t.Errorf("ScheduledAt = %v, want %v", a.ScheduledAt, want)
	}
	if a.Reason != ReasonOverflow || !a.SetDates || a.Bypassed || a.Usage.Count != 1 {
		t.Errorf("allocation = %+v", a)
	}
}

func TestOverflowCommitsAreSpacedOneHourApart(t *testing.T) {
	items := fill(20, now)
	for i := 0; i < 5; i++ {
		a := mustAllocate(t, req(), items, policy)
		if want := utc(2026, 12, 25, i, 0, 0); !a.ScheduledAt.Equal(want) {
			t.Fatalf("commit %d at %v, want %v", i, a.ScheduledAt, want)
		}
		items = append(items, item("r", a.ScheduledAt, StatusReserved))
	}
}

func TestFullTomorrowShiftsToTheDayAfter(t *testing.T) {
	items := append(fill(20, now), fill(20, utc(2026, 12, 25, 6, 0, 0))...)
	a := mustAllocate(t, req(), items, policy)
	if want := utc(2026, 12, 26, 0, 0, 0); !a.ScheduledAt.Equal(want) || a.Reason != ReasonOverflow {
		t.Errorf("allocation = %+v, want %v", a, want)
	}
}

func TestSeventyCommitsFillThreeDaysInOrder(t *testing.T) {
	var items []LedgerItem
	perDay := map[time.Time]int{}
	for i := 0; i < 70; i++ {
		a := mustAllocate(t, req(), items, policy)
		items = append(items, item("r", a.ScheduledAt, StatusCommitted))
		perDay[dayStart(a.ScheduledAt)]++
	}
	want := map[time.Time]int{
		utc(2026, 12, 24, 0, 0, 0): 20, utc(2026, 12, 25, 0, 0, 0): 20,
		utc(2026, 12, 26, 0, 0, 0): 20, utc(2026, 12, 27, 0, 0, 0): 10,
	}
	if !reflect.DeepEqual(perDay, want) {
		t.Errorf("per day = %v", perDay)
	}
}

func TestSpacingShrinksSoTheLimitFitsInADay(t *testing.T) {
	cases := []struct {
		limit   int
		second  time.Duration // expected second slot offset
		spacing time.Duration
	}{
		{limit: 1, second: 24 * time.Hour}, // one a day: the next commit is the next day
		{limit: 20, second: time.Hour},
		{limit: 24, second: time.Hour},
		{limit: 30, second: 48 * time.Minute},
		{limit: 48, second: 30 * time.Minute},
		{limit: 100000, second: time.Second},
		{limit: 20, spacing: 30 * time.Minute, second: 30 * time.Minute},
		{limit: 20, spacing: 2 * time.Hour, second: 72 * time.Minute}, // 24h/20 is the longest that fits
	}
	for _, tc := range cases {
		p := Policy{Limit: tc.limit, Spacing: tc.spacing}
		items := fill(tc.limit, now)
		first := mustAllocate(t, req(), items, p)
		items = append(items, item("r", first.ScheduledAt, StatusReserved))
		second := mustAllocate(t, req(), items, p)
		if got := second.ScheduledAt.Sub(first.ScheduledAt); got != tc.second {
			t.Errorf("limit %d spacing %v: gap = %v, want %v", tc.limit, tc.spacing, got, tc.second)
		}
	}
}

func TestEverySlotStaysOnTheChosenDay(t *testing.T) {
	for _, limit := range []int{1, 7, 20, 24, 25, 40, 97} {
		p := Policy{Limit: limit}
		items := fill(limit, now)
		for i := 0; i < limit; i++ {
			a := mustAllocate(t, req(), items, p)
			if !dayStart(a.ScheduledAt).Equal(utc(2026, 12, 25, 0, 0, 0)) {
				t.Fatalf("limit %d commit %d landed on %v", limit, i, a.ScheduledAt)
			}
			items = append(items, item("r", a.ScheduledAt, StatusReserved))
		}
	}
}

func TestCanceledReservationFreesCapacity(t *testing.T) {
	items := fill(19, now)
	items = append(items, item("r", now, StatusCanceled))
	if a := mustAllocate(t, req(), items, policy); a.Reason != ReasonNow {
		t.Errorf("a canceled entry must not count: %+v", a)
	}
}

func TestReservedEntriesConsumeCapacity(t *testing.T) {
	items := fill(19, now)
	items = append(items, item("r", now, StatusReserved))
	if a := mustAllocate(t, req(), items, policy); a.Reason != ReasonOverflow {
		t.Errorf("a reserved entry must count: %+v", a)
	}
}

func TestForcedEntriesDoNotConsumeCapacityButOccupyTheirSlot(t *testing.T) {
	items := fill(19, now)
	f := item("r", now, StatusCommitted)
	f.Force = true
	items = append(items, f, f, f)
	if a := mustAllocate(t, req(), items, policy); a.Reason != ReasonNow {
		t.Errorf("forced entries must not count toward the cap: %+v", a)
	}

	// A forced entry sitting on tomorrow's first slot is skipped, not reused.
	slot := f
	slot.ScheduledAt = utc(2026, 12, 25, 0, 0, 0)
	a := mustAllocate(t, req(), append(fill(20, now), slot), policy)
	if want := utc(2026, 12, 25, 1, 0, 0); !a.ScheduledAt.Equal(want) {
		t.Errorf("ScheduledAt = %v, want %v", a.ScheduledAt, want)
	}
}

func TestForceOnFullDayKeepsNowAndReportsBypass(t *testing.T) {
	a := mustAllocate(t, req(forced), fill(20, now.Add(-time.Hour)), policy)
	if !a.ScheduledAt.Equal(now) || !a.Bypassed || a.SetDates || a.Usage.Count != 20 {
		t.Errorf("allocation = %+v", a)
	}
	if a := mustAllocate(t, req(forced), fill(3, now.Add(-time.Hour)), policy); a.Bypassed {
		t.Errorf("force with room is not a bypass: %+v", a)
	}
}

func TestRepositoriesHaveIndependentLimits(t *testing.T) {
	items := fill(20, now) // repo "r" is full
	other := req()
	other.RepositoryID = "other"
	if a := mustAllocate(t, other, items, policy); a.Reason != ReasonNow {
		t.Errorf("another repository must be unaffected: %+v", a)
	}
}

func TestRequestedFutureDateUsesFirstFreeSlot(t *testing.T) {
	date := utc(2026, 12, 30, 17, 45, 0) // time of day is ignored
	a := mustAllocate(t, req(onDate(date)), nil, policy)
	if want := utc(2026, 12, 30, 0, 0, 0); !a.ScheduledAt.Equal(want) || a.Reason != ReasonRequested || !a.SetDates {
		t.Errorf("allocation = %+v, want %v", a, want)
	}
	items := []LedgerItem{item("r", utc(2026, 12, 30, 0, 0, 0), StatusReserved), item("r", utc(2026, 12, 30, 1, 0, 0), StatusReserved)}
	if a := mustAllocate(t, req(onDate(date)), items, policy); !a.ScheduledAt.Equal(utc(2026, 12, 30, 2, 0, 0)) {
		t.Errorf("ScheduledAt = %v, want 02:00", a.ScheduledAt)
	}
}

func TestRequestedExactTime(t *testing.T) {
	date := utc(2027, 2, 14, 0, 0, 0)
	a := mustAllocate(t, req(onDate(date), atTime(13*time.Hour+37*time.Minute)), nil, policy)
	if want := utc(2027, 2, 14, 13, 37, 0); !a.ScheduledAt.Equal(want) || a.Reason != ReasonRequested || !a.SetDates {
		t.Errorf("allocation = %+v, want %v", a, want)
	}
	// 23:59:59 is the last valid moment of the day.
	if a := mustAllocate(t, req(onDate(date), atTime(day-time.Second)), nil, policy); !a.ScheduledAt.Equal(utc(2027, 2, 14, 23, 59, 59)) {
		t.Errorf("ScheduledAt = %v", a.ScheduledAt)
	}
}

func TestRequestedFullDayIsRefusedNotMoved(t *testing.T) {
	date := utc(2026, 12, 30, 0, 0, 0)
	_, err := Allocate(req(onDate(date)), fill(20, date.Add(2*time.Hour)), policy)
	var full *DayFullError
	if !errors.As(err, &full) {
		t.Fatalf("err = %v, want *DayFullError", err)
	}
	if !full.Date.Equal(date) || full.Limit != 20 {
		t.Errorf("DayFullError = %+v", full)
	}
	if msg := err.Error(); !strings.Contains(msg, "2026-12-30") || !strings.Contains(msg, "20") {
		t.Errorf("message must name the date and limit: %q", msg)
	}
	// An exact time on a full day is refused too.
	if _, err := Allocate(req(onDate(date), atTime(time.Hour)), fill(20, date.Add(2*time.Hour)), policy); !errors.As(err, &full) {
		t.Errorf("err = %v, want *DayFullError", err)
	}
}

func TestRequestedTodayWithoutTimeIsNowOrRefused(t *testing.T) {
	today := utc(2026, 12, 24, 0, 0, 0)
	a := mustAllocate(t, req(onDate(today)), fill(5, now.Add(-time.Hour)), policy)
	if !a.ScheduledAt.Equal(now) || a.SetDates || a.Reason != ReasonNow {
		t.Errorf("allocation = %+v", a)
	}
	var full *DayFullError
	if _, err := Allocate(req(onDate(today)), fill(20, now), policy); !errors.As(err, &full) {
		t.Errorf("err = %v, want *DayFullError (an explicit date is never moved)", err)
	}
}

func TestPastDatesAndTimesAreRefused(t *testing.T) {
	cases := map[string]CommitRequest{
		"yesterday":            req(onDate(utc(2026, 12, 23, 12, 0, 0))),
		"yesterday with time":  req(onDate(utc(2026, 12, 23, 0, 0, 0)), atTime(20*time.Hour)),
		"earlier today":        req(onDate(utc(2026, 12, 24, 0, 0, 0)), atTime(15*time.Hour)),
		"a second ago":         req(onDate(utc(2026, 12, 24, 0, 0, 0)), atTime(15*time.Hour+30*time.Minute+44*time.Second)),
		"long ago, forced too": req(onDate(utc(2020, 1, 1, 0, 0, 0)), forced),
	}
	for name, r := range cases {
		if _, err := Allocate(r, nil, policy); !errors.Is(err, ErrPast) {
			t.Errorf("%s: err = %v, want ErrPast", name, err)
		}
	}
	// Exactly now is allowed.
	if a := mustAllocate(t, req(onDate(utc(2026, 12, 24, 0, 0, 0)), atTime(15*time.Hour+30*time.Minute+45*time.Second)), nil, policy); !a.ScheduledAt.Equal(now) || a.SetDates {
		t.Errorf("exactly now: %+v", a)
	}
	// Later today is allowed.
	if a := mustAllocate(t, req(onDate(utc(2026, 12, 24, 0, 0, 0)), atTime(23*time.Hour)), nil, policy); !a.ScheduledAt.Equal(utc(2026, 12, 24, 23, 0, 0)) || !a.SetDates {
		t.Errorf("later today: %+v", a)
	}
}

func TestForceOnRequestedFullDay(t *testing.T) {
	date := utc(2026, 12, 30, 0, 0, 0)
	items := fill(20, date.Add(5*time.Hour))
	a := mustAllocate(t, req(onDate(date), forced), items, policy)
	if !a.Bypassed || !a.ScheduledAt.Equal(date) || a.Usage.Count != 20 {
		t.Errorf("allocation = %+v", a)
	}
	a = mustAllocate(t, req(onDate(date), atTime(9*time.Hour), forced), items, policy)
	if !a.Bypassed || !a.ScheduledAt.Equal(date.Add(9*time.Hour)) {
		t.Errorf("allocation = %+v", a)
	}
}

func TestNoFreeSlotLeft(t *testing.T) {
	date := utc(2026, 12, 30, 0, 0, 0)
	var items []LedgerItem
	for h := 0; h < 24; h++ {
		f := item("r", date.Add(time.Duration(h)*time.Hour), StatusCommitted)
		f.Force = true
		items = append(items, f)
	}
	if _, err := Allocate(req(onDate(date)), items, policy); !errors.Is(err, ErrNoSlot) {
		t.Errorf("err = %v, want ErrNoSlot", err)
	}
	if a := mustAllocate(t, req(onDate(date), atTime(30*time.Minute)), items, policy); !a.ScheduledAt.Equal(date.Add(30 * time.Minute)) {
		t.Errorf("an explicit time still works: %+v", a)
	}
}

func TestSearchHorizon(t *testing.T) {
	var items []LedgerItem
	for i := 0; i <= MaxSearchDays+1; i++ {
		items = append(items, item("r", utc(2026, 12, 24, 12, 0, 0).AddDate(0, 0, i), StatusCommitted))
	}
	if _, err := Allocate(req(), items, Policy{Limit: 1}); !errors.Is(err, ErrHorizon) {
		t.Errorf("err = %v, want ErrHorizon", err)
	}
	// One day inside the horizon is still found.
	if a := mustAllocate(t, req(), items[:MaxSearchDays], Policy{Limit: 1}); !dayStart(a.ScheduledAt).Equal(dayStart(utc(2026, 12, 24, 0, 0, 0).AddDate(0, 0, MaxSearchDays))) {
		t.Errorf("allocation = %+v", a)
	}
}

func TestMidnightBoundaries(t *testing.T) {
	r := req()
	r.Now = time.Date(2026, 12, 24, 23, 59, 59, 999_999_999, time.UTC)
	a := mustAllocate(t, r, fill(20, utc(2026, 12, 24, 23, 59, 59)), policy)
	if !a.ScheduledAt.Equal(utc(2026, 12, 25, 0, 0, 0)) {
		t.Errorf("just before midnight, full: %v", a.ScheduledAt)
	}
	r.Now = utc(2026, 12, 25, 0, 0, 0)
	a = mustAllocate(t, r, fill(20, utc(2026, 12, 24, 23, 59, 59)), policy)
	if !a.ScheduledAt.Equal(r.Now) || a.Reason != ReasonNow {
		t.Errorf("at midnight the new day is empty: %+v", a)
	}
}

func TestNowInAnotherZoneIsNormalized(t *testing.T) {
	r := req()
	r.Now = time.Date(2026, 12, 25, 1, 0, 0, 0, time.FixedZone("IST", 5*3600+30*60)) // 12-24 19:30 UTC
	a := mustAllocate(t, r, fill(20, utc(2026, 12, 24, 10, 0, 0)), policy)
	if !a.ScheduledAt.Equal(utc(2026, 12, 25, 0, 0, 0)) || a.ScheduledAt.Location() != time.UTC {
		t.Errorf("allocation = %+v", a)
	}
}

func TestInvalidInputs(t *testing.T) {
	d := utc(2026, 12, 30, 0, 0, 0)
	neg, tooBig := -time.Second, day
	cases := map[string]struct {
		r CommitRequest
		p Policy
	}{
		"zero now":         {CommitRequest{RepositoryID: "r"}, policy},
		"no repository":    {CommitRequest{Now: now}, policy},
		"zero date":        {func() CommitRequest { z := time.Time{}; return CommitRequest{RepositoryID: "r", Now: now, Date: &z} }(), policy},
		"time without day": {CommitRequest{RepositoryID: "r", Now: now, At: &tooBig}, policy},
		"negative time":    {CommitRequest{RepositoryID: "r", Now: now, Date: &d, At: &neg}, policy},
		"24h time":         {CommitRequest{RepositoryID: "r", Now: now, Date: &d, At: &tooBig}, policy},
		"zero limit":       {req(), Policy{}},
		"negative limit":   {req(), Policy{Limit: -1}},
		"negative spacing": {req(), Policy{Limit: 5, Spacing: -time.Hour}},
	}
	for name, tc := range cases {
		if _, err := Allocate(tc.r, nil, tc.p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestAllocationIsStableAndLeavesInputsUntouched(t *testing.T) {
	items := append(fill(20, now), fill(7, utc(2026, 12, 25, 3, 0, 0))...)
	before := append([]LedgerItem(nil), items...)
	r := req()
	first := mustAllocate(t, r, items, policy)
	for i := 0; i < 5; i++ {
		if again := mustAllocate(t, r, items, policy); !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differs: %+v vs %+v", i, again, first)
		}
	}
	if !reflect.DeepEqual(items, before) {
		t.Error("Allocate modified its input")
	}
}

func TestResultIsIndependentOfTheLocalTimezone(t *testing.T) {
	run := func() []Allocation {
		var out []Allocation
		// Around the DST changes of New York and London in 2026.
		for _, start := range []time.Time{
			utc(2026, 3, 7, 12, 0, 0), utc(2026, 3, 28, 12, 0, 0),
			utc(2026, 10, 24, 12, 0, 0), utc(2026, 10, 31, 12, 0, 0),
		} {
			r := req()
			r.Now = start
			var items []LedgerItem
			for i := 0; i < 70; i++ {
				a := mustAllocate(t, r, items, policy)
				items = append(items, item("r", a.ScheduledAt, StatusCommitted))
				out = append(out, a)
			}
		}
		return out
	}
	saved := time.Local
	defer func() { time.Local = saved }()

	time.Local = time.UTC
	want := run()
	for _, zone := range []string{"America/New_York", "Europe/London", "Asia/Kolkata", "Pacific/Auckland"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Skipf("tz database unavailable: %v", err)
		}
		time.Local = loc
		if got := run(); !reflect.DeepEqual(got, want) {
			t.Errorf("results differ when local time is %s", zone)
		}
	}
	// Spacing across a DST day is exactly one hour, never 23 or 25 hours a day.
	r := req()
	r.Now = utc(2026, 3, 7, 12, 0, 0)
	items := fill(20, r.Now)
	var prev time.Time
	for i := 0; i < 30; i++ {
		a := mustAllocate(t, r, items, policy)
		items = append(items, item("r", a.ScheduledAt, StatusCommitted))
		if i%20 != 0 && a.ScheduledAt.Sub(prev) != time.Hour {
			t.Fatalf("gap %v at commit %d", a.ScheduledAt.Sub(prev), i)
		}
		prev = a.ScheduledAt
	}
}

// After any sequence of successful allocations, no day has more non-forced
// active entries than the limit.
func TestInvariantNoDayExceedsTheLimit(t *testing.T) {
	for limit := 1; limit <= 6; limit++ {
		for _, spacing := range []time.Duration{0, 30 * time.Minute, 5 * time.Hour} {
			p := Policy{Limit: limit, Spacing: spacing}
			var items []LedgerItem
			r := req()
			for i := 0; i < 60; i++ {
				switch i % 7 {
				case 3: // a forced commit
					r.Force = true
				case 5: // an explicit date in the next few days
					d := now.AddDate(0, 0, 1+i%4)
					r.Date = &d
				default:
				}
				a, err := Allocate(r, items, p)
				r.Force, r.Date = false, nil
				if err != nil {
					var full *DayFullError
					if !errors.As(err, &full) {
						t.Fatalf("limit %d: unexpected error %v", limit, err)
					}
					continue
				}
				items = append(items, LedgerItem{RepositoryID: "r", ScheduledAt: a.ScheduledAt, Status: StatusReserved, Force: i%7 == 3})
				counts := map[time.Time]int{}
				for _, it := range items {
					if !it.Force {
						counts[dayStart(it.ScheduledAt)]++
					}
				}
				for d, c := range counts {
					if c > limit {
						t.Fatalf("limit %d spacing %v: %v has %d entries after allocation %d", limit, spacing, d, c, i)
					}
				}
			}
		}
	}
}

func notBefore(t time.Time) func(*CommitRequest) { return func(r *CommitRequest) { r.NotBefore = t } }

func TestParentLaterTodayIsTheFloor(t *testing.T) {
	parent := now.Add(2 * time.Hour)
	a := mustAllocate(t, req(notBefore(parent.Add(time.Second))), nil, policy)
	if !a.ScheduledAt.Equal(parent.Add(time.Second)) || a.Reason != ReasonAfterParent || !a.SetDates {
		t.Errorf("allocation = %+v", a)
	}
}

func TestParentInThePastChangesNothing(t *testing.T) {
	a := mustAllocate(t, req(notBefore(now.Add(-time.Hour))), nil, policy)
	if !a.ScheduledAt.Equal(now) || a.Reason != ReasonNow {
		t.Errorf("allocation = %+v", a)
	}
}

func TestParentOnALaterDayTakesTheNextSlotAfterIt(t *testing.T) {
	tomorrow := dayStart(now).AddDate(0, 0, 1)
	parent := tomorrow.Add(3 * time.Hour) // scheduled tomorrow 03:00
	items := []LedgerItem{item("r", parent, StatusCommitted)}
	a := mustAllocate(t, req(notBefore(parent.Add(time.Second))), items, policy)
	if want := tomorrow.Add(4 * time.Hour); !a.ScheduledAt.Equal(want) || a.Reason != ReasonAfterParent {
		t.Errorf("allocation = %+v, want %v", a, want)
	}
}

func TestParentLateInTheDayMovesToTheNextDay(t *testing.T) {
	tomorrow := dayStart(now).AddDate(0, 0, 1)
	parent := tomorrow.Add(23*time.Hour + 30*time.Minute)
	a := mustAllocate(t, req(notBefore(parent.Add(time.Second))), nil, policy)
	if want := tomorrow.AddDate(0, 0, 1); !a.ScheduledAt.Equal(want) || a.Reason != ReasonOverflow {
		t.Errorf("allocation = %+v, want %v", a, want)
	}
}

func TestParentOnAFullDayMovesToTheNextDayWithRoom(t *testing.T) {
	tomorrow := dayStart(now).AddDate(0, 0, 1)
	items := fill(20, tomorrow.Add(time.Hour))
	a := mustAllocate(t, req(notBefore(tomorrow.Add(time.Hour+time.Second))), items, policy)
	if want := tomorrow.AddDate(0, 0, 1); !a.ScheduledAt.Equal(want) || a.Reason != ReasonOverflow {
		t.Errorf("allocation = %+v, want %v", a, want)
	}
}

// A forced or exempt commit takes no slot: with its parent on a later (full)
// day it goes one second after the parent, not to the next hourly slot.
func TestForceGoesJustAfterAParentOnALaterDay(t *testing.T) {
	tomorrow := dayStart(now).AddDate(0, 0, 1)
	items := fill(20, tomorrow)
	floor := tomorrow.Add(3*time.Hour + time.Second)
	a := mustAllocate(t, req(forced, notBefore(floor)), items, policy)
	if !a.ScheduledAt.Equal(floor) || !a.Bypassed || a.Reason != ReasonAfterParent {
		t.Errorf("full day: allocation = %+v, want %v, bypassed", a, floor)
	}
	a = mustAllocate(t, req(forced, notBefore(floor)), nil, policy)
	if !a.ScheduledAt.Equal(floor) || a.Bypassed || a.Usage.Count != 0 {
		t.Errorf("empty day: allocation = %+v, want %v, not counted", a, floor)
	}
}

func TestRequestedBeforeTheParentIsRefused(t *testing.T) {
	tomorrow := dayStart(now).AddDate(0, 0, 1)
	floor := tomorrow.Add(5*time.Hour + time.Second)
	if _, err := Allocate(req(onDate(dayStart(now)), notBefore(floor)), nil, policy); !errors.Is(err, ErrBeforeParent) {
		t.Errorf("date before the parent's day: %v", err)
	}
	if _, err := Allocate(req(onDate(tomorrow), atTime(2*time.Hour), notBefore(floor)), nil, policy); !errors.Is(err, ErrBeforeParent) {
		t.Errorf("time before the parent: %v", err)
	}
	a := mustAllocate(t, req(onDate(tomorrow), notBefore(floor)), nil, policy)
	if want := tomorrow.Add(6 * time.Hour); !a.ScheduledAt.Equal(want) || a.Reason != ReasonRequested {
		t.Errorf("date-only on the parent's day = %+v, want %v", a, want)
	}
	a = mustAllocate(t, req(onDate(tomorrow), atTime(7*time.Hour), notBefore(floor)), nil, policy)
	if want := tomorrow.Add(7 * time.Hour); !a.ScheduledAt.Equal(want) {
		t.Errorf("exact time after the parent = %+v", a)
	}
}

func TestRequestedTodayKeepsTheParentFloor(t *testing.T) {
	floor := now.Add(10 * time.Minute)
	a := mustAllocate(t, req(onDate(dayStart(now)), notBefore(floor)), nil, policy)
	if !a.ScheduledAt.Equal(floor) {
		t.Errorf("allocation = %+v, want %v", a, floor)
	}
}

func TestSubSecondFloorRoundsUp(t *testing.T) {
	floor := now.Add(time.Hour + 300*time.Millisecond)
	a := mustAllocate(t, req(notBefore(floor)), nil, policy)
	if want := now.Add(time.Hour + time.Second); !a.ScheduledAt.Equal(want) {
		t.Errorf("allocation = %+v, want %v", a, want)
	}
}

// No two commits in a repository get the same author second: a commit made in
// the same second as another (on another branch, say) goes one second later.
func TestNoTwoCommitsShareASecond(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	items := []LedgerItem{
		{RepositoryID: "r", ScheduledAt: now, Status: StatusCommitted},
		{RepositoryID: "r", ScheduledAt: now.Add(time.Second), Status: StatusCommitted, Force: true},
	}
	for _, force := range []bool{false, true} {
		a, err := Allocate(CommitRequest{RepositoryID: "r", Now: now, Force: force}, items, Policy{Limit: 20})
		if err != nil || !a.ScheduledAt.Equal(now.Add(2*time.Second)) || !a.SetDates {
			t.Errorf("force=%v: %+v, %v; want %s", force, a, err, now.Add(2*time.Second))
		}
	}
	today := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	a, err := Allocate(CommitRequest{RepositoryID: "r", Now: now, Date: &today}, items, Policy{Limit: 20})
	if err != nil || !a.ScheduledAt.Equal(now.Add(2*time.Second)) {
		t.Errorf("today requested: %+v, %v", a, err)
	}
}

// dayStart is the UTC date of t, for tests that work in UTC.
func dayStart(t time.Time) time.Time { return civil(t.UTC()) }

// At 23:59:59 with that second taken, the next free second is tomorrow's
// midnight: it is not today. The commit goes to the next day with room (a
// full tomorrow is skipped), and a commit asked for today is refused.
func TestTodayDoesNotRollIntoTomorrow(t *testing.T) {
	last := utc(2026, 12, 24, 23, 59, 59)
	tomorrow := utc(2026, 12, 25, 0, 0, 0)
	items := []LedgerItem{item("r", last, StatusCommitted)}
	items = append(items, item("r", tomorrow, StatusCommitted), item("r", tomorrow.Add(time.Hour), StatusCommitted))
	p := Policy{Limit: 2}
	r := req()
	r.Now = last

	a := mustAllocate(t, r, items, p)
	if !a.ScheduledAt.Equal(utc(2026, 12, 26, 0, 0, 0)) || a.Usage.Count != 1 {
		t.Errorf("natural: %+v, want 2026-12-26 00:00 (12-25 is full), 1 of 2", a)
	}

	r.Date = &now
	if a, err := Allocate(r, items, p); !errors.Is(err, ErrNoSlot) {
		t.Errorf("requested today: %+v, %v; want ErrNoSlot", a, err)
	}
}
