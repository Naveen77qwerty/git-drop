package schedule

import (
	"testing"
	"time"
)

func utc(y int, m time.Month, d, h, min, s int) time.Time {
	return time.Date(y, m, d, h, min, s, 0, time.UTC)
}

func item(repo string, at time.Time, status Status) LedgerItem {
	return LedgerItem{RepositoryID: repo, ScheduledAt: at, Status: status}
}

func TestDailyUsageCountsOnlyCapacityConsumingEntries(t *testing.T) {
	day := utc(2026, 12, 25, 0, 0, 0)
	at := day.Add(5 * time.Hour)
	forced := item("r", at, StatusCommitted)
	forced.Force = true
	items := []LedgerItem{
		item("r", at, StatusReserved),
		item("r", at, StatusCommitted),
		item("r", at, StatusRecoveryRequired),
		item("r", at, StatusCanceled), // freed
		forced,                        // over the cap by design
		item("other", at, StatusCommitted),
		item("r", at.AddDate(0, 0, 1), StatusCommitted), // another day
		{RepositoryID: "r", Status: StatusCommitted},    // no time: ignored
	}
	got := DailyUsage(items, "r", day, 10)
	if got.Count != 3 || got.Limit != 10 || got.Remaining != 7 || !got.Date.Equal(day) {
		t.Errorf("usage = %+v", got)
	}
}

func TestDailyUsageRemainingNeverNegative(t *testing.T) {
	at := utc(2026, 12, 25, 1, 0, 0)
	items := []LedgerItem{item("r", at, StatusCommitted), item("r", at, StatusCommitted), item("r", at, StatusCommitted)}
	if got := DailyUsage(items, "r", at, 2); got.Count != 3 || got.Remaining != 0 {
		t.Errorf("usage = %+v", got)
	}
}

func TestDailyUsageMidnightBoundaries(t *testing.T) {
	lastNs := time.Date(2026, 12, 25, 23, 59, 59, 999_999_999, time.UTC)
	midnight := utc(2026, 12, 26, 0, 0, 0)
	items := []LedgerItem{item("r", lastNs, StatusCommitted), item("r", midnight, StatusCommitted)}

	if got := DailyUsage(items, "r", utc(2026, 12, 25, 12, 0, 0), 5).Count; got != 1 {
		t.Errorf("25th count = %d, want 1 (23:59:59.999999999 belongs to the 25th)", got)
	}
	if got := DailyUsage(items, "r", midnight, 5).Count; got != 1 {
		t.Errorf("26th count = %d, want 1 (00:00:00 belongs to the 26th)", got)
	}
}

func TestDailyUsageUsesEachItemsOwnDate(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+30*60)
	// 2026-12-26 01:00 IST is 2026-12-25 19:30 UTC; a commit carrying that
	// offset shows (on GitHub too) on the 26th.
	items := []LedgerItem{item("r", time.Date(2026, 12, 26, 1, 0, 0, 0, ist), StatusCommitted)}
	if got := DailyUsage(items, "r", utc(2026, 12, 25, 12, 0, 0), 5).Count; got != 0 {
		t.Errorf("25th count = %d, want 0", got)
	}
	if got := DailyUsage(items, "r", utc(2026, 12, 26, 12, 0, 0), 5).Count; got != 1 {
		t.Errorf("26th count = %d, want 1", got)
	}
	// The query date is the date it shows in its own location too.
	if got := DailyUsage(items, "r", time.Date(2026, 12, 26, 3, 0, 0, 0, ist), 5).Count; got != 1 {
		t.Errorf("query in IST on its 26th = %d, want 1", got)
	}
}

func TestDailyUsageRepositoriesAreIndependent(t *testing.T) {
	at := utc(2026, 12, 25, 1, 0, 0)
	items := []LedgerItem{item("a", at, StatusCommitted), item("a", at, StatusCommitted), item("b", at, StatusCommitted)}
	if a, b := DailyUsage(items, "a", at, 5).Count, DailyUsage(items, "b", at, 5).Count; a != 2 || b != 1 {
		t.Errorf("a=%d b=%d", a, b)
	}
}
