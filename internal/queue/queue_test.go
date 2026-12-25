package queue

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/state"
	"github.com/Naveen77qwerty/git-drop/internal/testutil"
)

var (
	bg  = context.Background()
	now = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
)

const testID = "0123456789abcdef"

func repoFor(r *testutil.Repo) Repo {
	return Repo{Runner: git.NewRunner(), Dir: r.Dir, ID: testID}
}

func mustSync(t *testing.T, r *testutil.Repo, q *state.Queue, at time.Time) Snapshot {
	t.Helper()
	snap, err := Sync(bg, repoFor(r), q, at)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// setup returns a repository whose main is pushed to a bare origin.
func setup(t *testing.T) *testutil.Repo {
	t.Helper()
	r := testutil.NewRepo(t)
	r.CommitFileAt("base.txt", "base\n", "base", now.Add(-96*time.Hour)) // outside the usage window
	r.WithBareRemote()
	return r
}

func states(q state.Queue) string {
	s := ""
	for _, e := range q.Entries {
		s += fmt.Sprintf("%d:%s:%s ", e.Seq, e.Kind, e.State)
	}
	return s
}

func TestPlainCommitsAreAdoptedInOrder(t *testing.T) {
	r := setup(t)
	a := r.CommitFileAt("a.txt", "a\n", "first", now.Add(-time.Hour))
	b := r.CommitFileAt("b.txt", "b\n", "second", now.Add(-30*time.Minute))
	q := state.NewQueue()
	snap := mustSync(t, r, &q, now)

	if got := states(q); got != "1:adopted:queued 2:adopted:queued " {
		t.Fatalf("queue = %s", got)
	}
	if q.Entries[0].CommitID != a || q.Entries[1].CommitID != b {
		t.Errorf("entries out of order: %+v", q.Entries)
	}
	lane, ok := snap.Lane("main")
	if !ok || lane.Remote != "origin" || lane.RemoteRef != "refs/heads/main" || len(lane.Commits) != 2 {
		t.Fatalf("lane = %+v", lane)
	}
	if lane.Commits[0].ID != a || lane.Commits[0].Seq != 1 || !lane.Commits[1].Ready {
		t.Errorf("lane commits = %+v", lane.Commits)
	}
	if id, n := lane.PushTarget(); id != b || n != 2 {
		t.Errorf("PushTarget = %s, %d", id, n)
	}

	// A second sync changes nothing.
	before := states(q)
	mustSync(t, r, &q, now)
	if states(q) != before || q.NextSeq != 3 {
		t.Errorf("resync changed the queue: %s (next %d)", states(q), q.NextSeq)
	}
}

func TestFutureCommitHoldsBackEverythingAfterIt(t *testing.T) {
	r := setup(t)
	due := r.CommitFileAt("a.txt", "a\n", "due", now.Add(-time.Hour))
	r.CommitFileAt("b.txt", "b\n", "tomorrow", now.Add(13*time.Hour))
	r.CommitFileAt("c.txt", "c\n", "dated now but after a future one", now.Add(-time.Minute))
	q := state.NewQueue()
	lane, _ := mustSync(t, r, &q, now).Lane("main")

	want := []struct{ due, ready bool }{{true, true}, {false, false}, {true, false}}
	for i, w := range want {
		if c := lane.Commits[i]; c.Due != w.due || c.Ready != w.ready {
			t.Errorf("commit %d (%s): due=%v ready=%v, want %+v", i, c.Subject, c.Due, c.Ready, w)
		}
	}
	if id, n := lane.PushTarget(); id != due || n != 1 {
		t.Errorf("PushTarget = %s, %d; want the one due commit", id, n)
	}
	if w := lane.Waiting(); len(w) != 2 {
		t.Errorf("Waiting = %d commits", len(w))
	}
	// Once the clock passes the future commit, the whole lane may leave.
	lane, _ = mustSync(t, r, &q, now.Add(14*time.Hour)).Lane("main")
	if id, n := lane.PushTarget(); id != r.Git("rev-parse", "HEAD") || n != 3 {
		t.Errorf("later PushTarget = %s, %d", id, n)
	}
}

func TestBranchMovesOnlyAlongItsFirstParentChain(t *testing.T) {
	r := setup(t)
	r.Git("switch", "-q", "-c", "feature")
	r.CommitFileAt("f.txt", "f\n", "feature, due", now.Add(-time.Hour))
	r.Git("switch", "-q", "main")
	r.CommitFileAt("m.txt", "m\n", "main, due", now.Add(-time.Hour))
	mergeAt := now.Add(2 * time.Hour)
	r.GitEnv([]string{"GIT_AUTHOR_DATE=" + mergeAt.Format(time.RFC3339), "GIT_COMMITTER_DATE=" + mergeAt.Format(time.RFC3339)},
		"merge", "-q", "--no-edit", "feature")
	q := state.NewQueue()
	lane, _ := mustSync(t, r, &q, now).Lane("main")

	// The feature commit is due, but main may only send "main, due": sending
	// the feature commit alone would show it on main without its merge.
	status := map[string]string{}
	for _, c := range lane.Commits {
		status[c.Subject] = fmt.Sprintf("due=%v ready=%v", c.Due, c.Ready)
	}
	want := map[string]string{
		"main, due":              "due=true ready=true",
		"feature, due":           "due=true ready=false",
		"Merge branch 'feature'": "due=false ready=false",
	}
	if !reflect.DeepEqual(status, want) {
		t.Errorf("status = %v\nwant %v", status, want)
	}
	if _, n := lane.PushTarget(); n != 1 {
		t.Errorf("PushTarget sends %d commits, want 1", n)
	}
	if got := lane.NextAt(); !got.Equal(mergeAt) {
		t.Errorf("NextAt = %v, want the merge's time %v", got, mergeAt)
	}
	lane, _ = mustSync(t, r, &q, mergeAt).Lane("main")
	if _, n := lane.PushTarget(); n != 3 || !lane.NextAt().IsZero() {
		t.Errorf("at the merge's time: PushTarget sends %d, NextAt %v", n, lane.NextAt())
	}
}

func TestPushedAndDroppedCommits(t *testing.T) {
	r := setup(t)
	r.CommitFileAt("a.txt", "a\n", "will be pushed", now.Add(-time.Hour))
	q := state.NewQueue()
	mustSync(t, r, &q, now)
	r.Git("push", "-q", "origin", "main")
	r.CommitFileAt("b.txt", "b\n", "will be reset away", now.Add(-time.Minute))
	mustSync(t, r, &q, now)
	r.Git("reset", "-q", "--hard", "HEAD~1")
	mustSync(t, r, &q, now)

	if got := states(q); got != "1:adopted:pushed 2:adopted:dropped " {
		t.Fatalf("queue = %s", got)
	}
	if q.Entries[0].PushedAt == nil || !q.Entries[0].PushedAt.Equal(now) {
		t.Errorf("PushedAt = %v", q.Entries[0].PushedAt)
	}
}

func TestAmendedAndRebasedCommitsKeepTheirEntry(t *testing.T) {
	r := setup(t)
	r.CommitFileAt("a.txt", "a\n", "work", now.Add(-time.Hour))
	q := state.NewQueue()
	mustSync(t, r, &q, now)
	q.Entries[0].Kind, q.Entries[0].Forced = state.KindForce, true

	// Amend keeps the author line and subject, so the entry follows.
	r.Write("a.txt", "a2\n")
	r.Git("add", "a.txt")
	r.Git("commit", "-q", "--amend", "--no-edit")
	amended := r.Git("rev-parse", "HEAD")
	mustSync(t, r, &q, now)
	if len(q.Entries) != 1 || q.Entries[0].CommitID != amended || q.Entries[0].Kind != state.KindForce || !q.Entries[0].Forced {
		t.Fatalf("after amend: %+v", q.Entries)
	}

	// Rebase onto new upstream work: new ID again, same entry.
	r.Git("switch", "-q", "-c", "other", "origin/main")
	r.CommitFileAt("o.txt", "o\n", "upstream work", now.Add(-2*time.Hour))
	r.Git("push", "-q", "origin", "other:main")
	r.Git("switch", "-q", "main")
	r.Git("branch", "-D", "other")
	r.Git("fetch", "-q", "origin")
	r.Git("rebase", "-q", "origin/main")
	mustSync(t, r, &q, now)
	if len(q.Entries) != 1 || q.Entries[0].CommitID != r.Git("rev-parse", "HEAD") || q.Entries[0].Seq != 1 {
		t.Errorf("after rebase: %s %+v", states(q), q.Entries)
	}
}

func TestReservationOfACrashedProcess(t *testing.T) {
	r := setup(t)
	slot := now.Add(-10 * time.Minute)
	alive := Alive
	t.Cleanup(func() { Alive = alive })
	Alive = func(int) bool { return false }

	q := state.NewQueue()
	q.Append(state.Entry{Kind: state.KindCommit, State: state.EntryReserved, PID: 4242,
		Key: state.Key{Email: "author@example.com", AuthorUnix: slot.Unix()}, ScheduledAt: slot, CreatedAt: now, UpdatedAt: now})
	q.Append(state.Entry{Kind: state.KindCommit, State: state.EntryReserved, PID: 4243,
		Key: state.Key{Email: "author@example.com", AuthorUnix: slot.Add(time.Hour).Unix()}, ScheduledAt: slot.Add(time.Hour), CreatedAt: now, UpdatedAt: now})
	// The first reservation's commit was made before the crash.
	made := r.CommitFileAt("a.txt", "a\n", "made before the crash", slot)
	mustSync(t, r, &q, now)

	if got := states(q); got != "1:commit:queued 2:commit:canceled " {
		t.Fatalf("queue = %s", got)
	}
	if q.Entries[0].CommitID != made || q.Entries[0].Key.Subject != "made before the crash" || q.Entries[0].PID != 0 {
		t.Errorf("finalized entry = %+v", q.Entries[0])
	}

	// A live reservation is left alone.
	Alive = func(int) bool { return true }
	q.Append(state.Entry{Kind: state.KindCommit, State: state.EntryReserved, PID: 1, ScheduledAt: now, CreatedAt: now, UpdatedAt: now})
	mustSync(t, r, &q, now)
	if q.Entries[2].State != state.EntryReserved {
		t.Errorf("live reservation = %+v", q.Entries[2])
	}
}

func TestNewBranchDrainsIntoTheDefaultRemote(t *testing.T) {
	r := setup(t)
	r.Git("switch", "-q", "-c", "feature")
	f := r.CommitFileAt("f.txt", "f\n", "feature work", now.Add(-time.Hour))
	q := state.NewQueue()
	snap := mustSync(t, r, &q, now)
	lane, ok := snap.Lane("feature")
	if !ok || lane.Remote != "origin" || lane.RemoteRef != "refs/heads/feature" || len(lane.Commits) != 1 || lane.Commits[0].ID != f {
		t.Fatalf("feature lane = %+v", lane)
	}
	if main, _ := snap.Lane("main"); len(main.Commits) != 0 {
		t.Errorf("main has nothing outgoing: %+v", main.Commits)
	}
}

func TestNoRemoteShowsRecentHistoryWithoutAdopting(t *testing.T) {
	r := testutil.NewRepo(t)
	for i := 0; i < maxLaneNoRemote+5; i++ {
		r.CommitFileAt("f.txt", fmt.Sprint(i), fmt.Sprint("c", i), now.Add(time.Duration(i-100)*time.Minute))
	}
	q := state.NewQueue()
	lane, _ := mustSync(t, r, &q, now).Lane("main")
	if lane.Remote != "" || !lane.Truncated || len(lane.Commits) != maxLaneNoRemote || len(q.Entries) != 0 {
		t.Errorf("lane remote=%q truncated=%v commits=%d entries=%d", lane.Remote, lane.Truncated, len(lane.Commits), len(q.Entries))
	}
	if lane.Commits[len(lane.Commits)-1].ID != r.Git("rev-parse", "HEAD") {
		t.Error("the newest commits are the ones shown")
	}
}

func TestPruneKeepsRecentHistory(t *testing.T) {
	q := state.NewQueue()
	for i := 0; i < keepFinished+10; i++ {
		q.Append(state.Entry{Kind: state.KindCommit, State: state.EntryPushed, CommitID: "x", ScheduledAt: now, CreatedAt: now})
	}
	q.Append(state.Entry{Kind: state.KindCommit, State: state.EntryQueued, CommitID: "y", ScheduledAt: now, CreatedAt: now})
	prune(&q)
	if len(q.Entries) != keepFinished+1 || q.Entries[0].Seq != 11 || q.Entries[len(q.Entries)-1].CommitID != "y" {
		t.Errorf("after prune: %d entries, first seq %d", len(q.Entries), q.Entries[0].Seq)
	}
}

func TestUsageItems(t *testing.T) {
	r := setup(t)
	r.CommitFileAt("a.txt", "a\n", "counted", now.Add(-time.Hour))
	r.CommitFileAt("b.txt", "b\n", "fixup! counted", now.Add(-50*time.Minute))
	r.CommitFileAt("c.txt", "c\n", "forced", now.Add(-40*time.Minute))
	r.Git("push", "-q", "origin", "main")
	// Rewrite the pushed history locally: origin/main keeps the old copies,
	// main has new IDs with the same keys. Each key must count once.
	r.Git("commit", "-q", "--amend", "--no-edit", "--allow-empty")
	r.GitEnv([]string{"GIT_AUTHOR_EMAIL=someone@else.example"}, "commit", "-q", "--allow-empty", "-m", "not mine")
	r.CommitFileAt("old.txt", "o\n", "too old to matter", now.Add(-96*time.Hour))

	q := state.NewQueue()
	q.Append(state.Entry{Kind: state.KindForce, State: state.EntryPushed, CommitID: "x", Forced: true,
		Key: state.Key{Email: "author@example.com", AuthorUnix: now.Add(-40 * time.Minute).Unix(), Subject: "forced"}, ScheduledAt: now, CreatedAt: now})
	q.Append(state.Entry{Kind: state.KindCommit, State: state.EntryReserved, PID: 1, ScheduledAt: now.Add(time.Hour), CreatedAt: now})

	items, err := UsageItems(bg, repoFor(r), q, "Author@Example.com", now, true)
	if err != nil {
		t.Fatal(err)
	}
	counted, exempt, reserved := 0, 0, 0
	for _, it := range items {
		switch {
		case it.Status == "reserved":
			reserved++
		case it.Force:
			exempt++
		default:
			counted++
		}
	}
	if counted != 1 || exempt != 2 || reserved != 1 {
		t.Errorf("counted=%d exempt=%d reserved=%d; items=%+v", counted, exempt, reserved, items)
	}
}

// A commit dated earlier than its parent (a plain commit, or a rebased one,
// on top of a commit scheduled for later) must not hide the parent from the
// count. Plain `git log --since` stops walking at the first commit older
// than the window, and would.
func TestUsageSeesNewerCommitsBehindOlderOnes(t *testing.T) {
	r := setup(t)
	r.CommitFileAt("a.txt", "a\n", "scheduled", now.Add(time.Hour))
	r.CommitFileAt("b.txt", "b\n", "made earlier", now.Add(-72*time.Hour))
	items, err := UsageItems(bg, repoFor(r), state.NewQueue(), "author@example.com", now, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].ScheduledAt.Equal(now.Add(time.Hour)) {
		t.Errorf("items = %+v, want only the scheduled commit", items)
	}
}

// A commit whose committer date is older than the window but whose author
// date is today still counts if the queue knows it (a scheduled commit
// rebased with plain Git gets committer date "now").
func TestUsageCountsQueuedCommitsOutsideTheCommitterWindow(t *testing.T) {
	r := setup(t)
	r.GitEnv([]string{"GIT_AUTHOR_DATE=" + now.Add(time.Hour).Format(time.RFC3339), "GIT_COMMITTER_DATE=" + now.Add(-72*time.Hour).Format(time.RFC3339)},
		"commit", "-q", "--allow-empty", "-m", "rebased")
	c, err := git.ReadCommit(bg, git.NewRunner(), r.Dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	q := state.NewQueue()
	q.Append(state.Entry{Kind: state.KindCommit, State: state.EntryPushed, CommitID: c.ID, Key: KeyOf(c), ScheduledAt: c.Latest(), CreatedAt: now})
	items, err := UsageItems(bg, repoFor(r), q, "author@example.com", now, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].ScheduledAt.Equal(now.Add(time.Hour)) || items[0].Force {
		t.Errorf("items = %+v, want the rebased commit, counted once", items)
	}
}

func TestUsageInAnEmptyRepository(t *testing.T) {
	r := testutil.NewRepo(t)
	items, err := UsageItems(bg, repoFor(r), state.NewQueue(), "author@example.com", now, false)
	if err != nil || len(items) != 0 {
		t.Errorf("items = %v, %v", items, err)
	}
}

// Git's walk of `tip --not <remote refs>` stops early when commit dates run
// backwards, as they do around scheduled commits (dated later than plain
// commits made on top of them): commits already on the remote looked
// outgoing. This is the history a random-history seed hit; main's four
// commits are all on origin/b1.
func TestLaneWithCommitDatesRunningBackwards(t *testing.T) {
	r := setup(t)
	at := func(day, h, m, s int) time.Time { return time.Date(2026, 12, day, h, m, s, 0, time.UTC) }
	commits := func(branch string, times ...time.Time) {
		for i, when := range times {
			r.CommitFileAt(branch+".txt", fmt.Sprint(i), fmt.Sprintf("%s %d", branch, i), when)
		}
	}
	commits("main", at(25, 22, 40, 0), at(25, 23, 30, 0), at(26, 0, 30, 0), at(26, 3, 30, 0))
	r.Git("switch", "-q", "-c", "b1")
	commits("b1", at(26, 4, 30, 0), at(26, 5, 30, 0), at(27, 3, 30, 0), at(27, 4, 30, 0), at(22, 10, 0, 0), at(22, 10, 0, 1))
	r.Git("switch", "-q", "-c", "b2")
	commits("b2", at(23, 18, 0, 0), at(23, 18, 0, 1), at(23, 18, 0, 2), at(24, 3, 30, 0), at(24, 4, 30, 0))
	r.Git("switch", "-q", "-c", "b3")
	commits("b3", at(25, 18, 0, 0), at(27, 5, 30, 0))
	r.Git("push", "-q", "origin", "b1", "b2", "b3")
	r.Git("switch", "-q", "main")

	q := state.NewQueue()
	snap := mustSync(t, r, &q, at(27, 20, 0, 0))
	l, _ := snap.Lane("main")
	if len(l.Commits) != 0 {
		var ids []string
		for _, c := range l.Commits {
			ids = append(ids, c.Subject)
		}
		t.Fatalf("main's lane = %q, want none: every commit is on origin/b1", ids)
	}
}

// A branch whose tip the remote already has costs no history walk: a big
// repository with many branches would pay a merge-base per branch on every
// command.
func TestPushedBranchSkipsTheWalk(t *testing.T) {
	r := setup(t)
	calls := filepath.Join(t.TempDir(), "calls")
	wrapper := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\necho \"$1\" >> '" + calls + "'\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	q := state.NewQueue()
	snap, err := Sync(bg, Repo{Runner: &git.Runner{Executable: wrapper}, Dir: r.Dir, ID: testID}, &q, now)
	if err != nil {
		t.Fatal(err)
	}
	if main, _ := snap.Lane("main"); len(main.Commits) != 0 {
		t.Fatalf("main is pushed, yet its lane holds %+v", main.Commits)
	}
	got, _ := os.ReadFile(calls)
	for _, sub := range strings.Fields(string(got)) {
		if sub == "merge-base" || sub == "log" {
			t.Errorf("a pushed branch ran git %s; ran: %s", sub, strings.Join(strings.Fields(string(got)), " "))
		}
	}
}
