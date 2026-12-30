package schedule

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestZoneDecidesTodayAndTheOverflowSlot(t *testing.T) {
	kolkata := zone(t, "Asia/Kolkata")
	// 02:00 on the 23rd in Kolkata is still the 22nd in UTC.
	at := time.Date(2026, 12, 23, 2, 0, 0, 0, kolkata)
	items := fill(2, time.Date(2026, 12, 23, 0, 30, 0, 0, kolkata))
	a := mustAllocate(t, CommitRequest{RepositoryID: "r", Now: at}, items, Policy{Limit: 2, Location: kolkata})
	want := time.Date(2026, 12, 24, 0, 0, 0, 0, kolkata)
	if !a.ScheduledAt.Equal(want) || a.Reason != ReasonOverflow {
		t.Fatalf("got %v (%s), want %v overflow", a.ScheduledAt, a.Reason, want)
	}
	if _, off := a.ScheduledAt.Zone(); off != 5*3600+1800 {
		t.Errorf("offset = %d, want +0530 so the commit shows on the 24th", off)
	}
	if !a.Usage.Date.Equal(utc(2026, 12, 24, 0, 0, 0)) {
		t.Errorf("usage date = %v, want the 24th", a.Usage.Date)
	}

	// The same commits seen from UTC fall on the 23rd too (by their own
	// offset), but UTC's today is the 22nd, which is empty.
	a = mustAllocate(t, CommitRequest{RepositoryID: "r", Now: at}, items, Policy{Limit: 2})
	if !a.ScheduledAt.Equal(at) || a.Reason != ReasonNow {
		t.Errorf("UTC: got %v (%s), want now", a.ScheduledAt, a.Reason)
	}
}

func TestCommitsFallOnTheDateTheirOwnOffsetShows(t *testing.T) {
	kolkata := zone(t, "Asia/Kolkata")
	now := time.Date(2026, 12, 23, 5, 0, 0, 0, kolkata) // 22nd 23:30 UTC
	// Made at 23:00 on the 22nd with a +0000 offset: that is 04:30 on the
	// 23rd in Kolkata, but the commit shows the 22nd.
	items := []LedgerItem{item("r", time.Date(2026, 12, 22, 23, 0, 0, 0, time.FixedZone("", 0)), StatusCommitted)}
	a := mustAllocate(t, CommitRequest{RepositoryID: "r", Now: now}, items, Policy{Limit: 1, Location: kolkata})
	if a.Reason != ReasonNow || a.Usage.Count != 1 {
		t.Errorf("got %s with count %d, want now with 1 (the +0000 commit belongs to the 22nd)", a.Reason, a.Usage.Count)
	}
}

func TestChangingTheZoneDoesNotMovePastCommits(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	items := fill(3, time.Date(2026, 12, 23, 1, 0, 0, 0, ist)) // the 22nd in UTC
	for _, name := range []string{"UTC", "Asia/Kolkata", "America/New_York", "Pacific/Kiritimati"} {
		loc := zone(t, name)
		now := time.Date(2026, 12, 23, 12, 0, 0, 0, loc)
		if got := DailyUsage(items, "r", now, 3).Count; got != 3 {
			t.Errorf("%s: the 23rd has %d, want 3", name, got)
		}
		a := mustAllocate(t, CommitRequest{RepositoryID: "r", Now: now}, items, Policy{Limit: 3, Location: loc})
		if want := time.Date(2026, 12, 24, 0, 0, 0, 0, loc); !a.ScheduledAt.Equal(want) {
			t.Errorf("%s: got %v, want %v", name, a.ScheduledAt, want)
		}
	}
}

func TestDSTGapSlotsAreSkippedAndExplicitTimesRefused(t *testing.T) {
	ny := zone(t, "America/New_York")
	// 2027-03-14: the clocks go from 02:00 to 03:00.
	gap := utc(2027, 3, 14, 0, 0, 0)
	now := time.Date(2027, 3, 13, 12, 0, 0, 0, ny)
	p := Policy{Limit: 5, Location: ny}
	items := append(fill(5, time.Date(2027, 3, 13, 9, 0, 0, 0, ny)),
		item("r", time.Date(2027, 3, 14, 0, 0, 0, 0, ny), StatusReserved),
		item("r", time.Date(2027, 3, 14, 1, 0, 0, 0, ny), StatusReserved))
	a := mustAllocate(t, CommitRequest{RepositoryID: "r", Now: now}, items, p)
	if want := time.Date(2027, 3, 14, 3, 0, 0, 0, ny); !a.ScheduledAt.Equal(want) {
		t.Errorf("got %v, want %v (02:00 does not exist)", a.ScheduledAt, want)
	}
	if !a.ScheduledAt.Equal(time.Date(2027, 3, 14, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("03:00 EDT is 07:00 UTC, got %v", a.ScheduledAt.UTC())
	}

	at := 2*time.Hour + 30*time.Minute
	_, err := Allocate(CommitRequest{RepositoryID: "r", Now: now, Date: &gap, At: &at}, nil, p)
	if !errors.Is(err, ErrNoSuchTime) {
		t.Errorf("02:30 on the gap day: err = %v, want ErrNoSuchTime", err)
	}
	at = 2*time.Hour + 59*time.Minute + 59*time.Second
	_, err = Allocate(CommitRequest{RepositoryID: "r", Now: now, Date: &gap, At: &at}, nil, p)
	if err == nil || !strings.Contains(err.Error(), "2027-03-14 02:59:59 does not exist") {
		t.Errorf("02:59:59 on the gap day: err = %v, want it named with its seconds", err)
	}
}

func TestDSTOverlapTakesTheEarlierInstant(t *testing.T) {
	ny := zone(t, "America/New_York")
	// 2027-11-07: 01:00 to 02:00 happens twice (EDT, then EST).
	d := utc(2027, 11, 7, 0, 0, 0)
	now := time.Date(2027, 11, 6, 12, 0, 0, 0, ny)
	at := time.Hour + 30*time.Minute
	a := mustAllocate(t, CommitRequest{RepositoryID: "r", Now: now, Date: &d, At: &at}, nil, Policy{Limit: 5, Location: ny})
	if want := time.Date(2027, 11, 7, 5, 30, 0, 0, time.UTC); !a.ScheduledAt.Equal(want) {
		t.Errorf("got %v, want %v (01:30 EDT, the first one)", a.ScheduledAt.UTC(), want)
	}
	// A 25-hour day still gets one slot per wall-clock hour.
	var slots []time.Time
	p := Policy{Limit: 24, Location: ny}
	items := fill(24, time.Date(2027, 11, 6, 9, 0, 0, 0, ny))
	for i := 0; i < 24; i++ {
		a := mustAllocate(t, CommitRequest{RepositoryID: "r", Now: now}, items, p)
		items = append(items, item("r", a.ScheduledAt, StatusReserved))
		slots = append(slots, a.ScheduledAt)
	}
	for i, s := range slots {
		if s.Hour() != i || civil(s) != d {
			t.Fatalf("slot %d = %v, want %02d:00 on the 7th", i, s, i)
		}
	}
}

func TestDayWithoutMidnightStartsAtTheFirstRealSlot(t *testing.T) {
	santiago := zone(t, "America/Santiago")
	// 2027-09-05: the clocks go from 00:00 to 01:00, so midnight does not exist.
	d := utc(2027, 9, 5, 0, 0, 0)
	if _, ok := wall(santiago, d, 0); ok {
		t.Fatal("00:00 on 2027-09-05 should not exist in America/Santiago")
	}
	now := time.Date(2027, 9, 4, 12, 0, 0, 0, santiago)
	a := mustAllocate(t, CommitRequest{RepositoryID: "r", Now: now}, fill(1, time.Date(2027, 9, 4, 9, 0, 0, 0, santiago)), Policy{Limit: 1, Location: santiago})
	if want := time.Date(2027, 9, 5, 1, 0, 0, 0, santiago); !a.ScheduledAt.Equal(want) || civil(a.ScheduledAt) != d {
		t.Errorf("got %v, want %v", a.ScheduledAt, want)
	}
}

func TestWallRoundTripsEveryHourOfTheYear(t *testing.T) {
	for _, name := range []string{"UTC", "Asia/Kolkata", "America/New_York", "Europe/London", "Australia/Lord_Howe", "Pacific/Chatham", "America/Santiago"} {
		loc := zone(t, name)
		for d := utc(2027, 1, 1, 0, 0, 0); d.Year() == 2027; d = d.AddDate(0, 0, 1) {
			for tod := time.Duration(0); tod < day; tod += 30 * time.Minute {
				got, ok := wall(loc, d, tod)
				if !ok {
					continue
				}
				h, m, _ := got.Clock()
				if civil(got) != d || time.Duration(h)*time.Hour+time.Duration(m)*time.Minute != tod {
					t.Fatalf("%s %s +%v: got %v", name, d.Format("2006-01-02"), tod, got)
				}
				for _, back := range []time.Duration{30 * time.Minute, time.Hour} {
					e := got.Add(-back).In(loc)
					if civil(e) == d && e.Hour() == h && e.Minute() == m {
						t.Fatalf("%s %s +%v: %v is not the earlier of two instants", name, d.Format("2006-01-02"), tod, got)
					}
				}
			}
		}
	}
}
