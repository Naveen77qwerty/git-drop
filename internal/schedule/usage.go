package schedule

import "time"

// DailyUsage returns repositoryID's cap consumption on the UTC calendar day
// containing date. Reserved, committed and recovery-required entries count;
// canceled and forced entries do not. Times are normalized to UTC, so
// 23:59:59.999999999 belongs to its day and 00:00:00 to the next. Items with a
// zero ScheduledAt cannot be placed on a day and are ignored.
func DailyUsage(items []LedgerItem, repositoryID string, date time.Time, limit int) Usage {
	d := dayStart(date)
	count := 0
	for _, it := range items {
		if countsTowardCap(it, repositoryID) && dayStart(it.ScheduledAt).Equal(d) {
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

// occupancy indexes one repository's ledger by UTC day for repeated lookups.
type occupancy struct {
	counts map[time.Time]int      // non-forced active entries per day
	used   map[time.Time]struct{} // every occupied second (forced included)
}

func newOccupancy(items []LedgerItem, repositoryID string) occupancy {
	o := occupancy{counts: map[time.Time]int{}, used: map[time.Time]struct{}{}}
	for _, it := range items {
		if it.RepositoryID != repositoryID || it.ScheduledAt.IsZero() || !it.Status.consumesCapacity() {
			continue
		}
		o.used[it.ScheduledAt.UTC().Truncate(time.Second)] = struct{}{}
		if !it.Force {
			o.counts[dayStart(it.ScheduledAt)]++
		}
	}
	return o
}

func (o occupancy) count(d time.Time) int { return o.counts[dayStart(d)] }

// free returns the first second at or after t that no entry occupies, so no
// two commits in a repository get the same author second (it is how a commit
// is found again after a crash).
func (o occupancy) free(t time.Time) time.Time {
	for {
		if _, taken := o.used[t]; !taken {
			return t
		}
		t = t.Add(time.Second)
	}
}
