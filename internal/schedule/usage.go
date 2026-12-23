package schedule

import "time"

// DailyUsage returns repositoryID's cap consumption on the calendar date that
// date shows in its own location. Reserved, committed and recovery-required
// entries count; canceled and forced entries do not. Each item falls on the
// date its ScheduledAt shows in its own location, so 23:59:59.999999999
// belongs to its day and 00:00:00 to the next. Items with a zero ScheduledAt
// cannot be placed on a day and are ignored.
func DailyUsage(items []LedgerItem, repositoryID string, date time.Time, limit int) Usage {
	d := civil(date)
	count := 0
	for _, it := range items {
		if countsTowardCap(it, repositoryID) && civil(it.ScheduledAt).Equal(d) {
			count++
		}
	}
	return newUsage(d, count, limit)
}

func newUsage(d time.Time, count, limit int) Usage {
	remaining := limit - count
	if remaining < 0 {
		remaining = 0
	}
	return Usage{Date: d, Count: count, Limit: limit, Remaining: remaining}
}

func countsTowardCap(it LedgerItem, repositoryID string) bool {
	return it.RepositoryID == repositoryID && !it.Force && !it.ScheduledAt.IsZero() && it.Status.consumesCapacity()
}

// occupancy indexes one repository's ledger by calendar date for repeated
// lookups.
type occupancy struct {
	counts map[time.Time]int  // non-forced active entries per date
	used   map[int64]struct{} // every occupied second, as Unix time (forced included)
}

func newOccupancy(items []LedgerItem, repositoryID string) occupancy {
	o := occupancy{counts: map[time.Time]int{}, used: map[int64]struct{}{}}
	for _, it := range items {
		if it.RepositoryID != repositoryID || it.ScheduledAt.IsZero() || !it.Status.consumesCapacity() {
			continue
		}
		o.used[it.ScheduledAt.Unix()] = struct{}{}
		if !it.Force {
			o.counts[civil(it.ScheduledAt)]++
		}
	}
	return o
}

func (o occupancy) count(d time.Time) int { return o.counts[civil(d)] }

// free returns the first second at or after t that no entry occupies, so no
// two commits in a repository get the same author second (it is how a commit
// is found again after a crash).
func (o occupancy) free(t time.Time) time.Time {
	for {
		if _, taken := o.used[t.Unix()]; !taken {
			return t
		}
		t = t.Add(time.Second)
	}
}
