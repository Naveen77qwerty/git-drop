package state

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

const repoID = "0123456789abcdef"

func testEntry(commit string) Entry {
	return Entry{
		Kind: KindCommit, State: EntryQueued, Branch: "main", CommitID: commit,
		Key:         Key{Email: "a@example.com", AuthorUnix: t0.Unix(), Subject: "work"},
		ScheduledAt: t0, CreatedAt: t0, UpdatedAt: t0,
	}
}

func withStore(t *testing.T, dir string, fn func(*Store)) {
	t.Helper()
	err := WithLock(context.Background(), dir, func(s *Store) error { fn(s); return nil })
	if err != nil {
		t.Fatal(err)
	}
}

func TestEmptyDocumentsWhenNothingSaved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	withStore(t, dir, func(s *Store) {
		q, err := s.LoadQueue(repoID)
		if err != nil || q.SchemaVersion != 1 || q.NextSeq != 1 || len(q.Entries) != 0 {
			t.Errorf("queue = %+v, %v", q, err)
		}
		r, err := s.LoadRegistry()
		if err != nil || len(r.Repositories) != 0 {
			t.Errorf("registry = %+v, %v", r, err)
		}
		p, err := s.LoadPRs(repoID)
		if err != nil || p.Next != 1 || len(p.PRs) != 0 {
			t.Errorf("prs = %+v, %v", p, err)
		}
	})
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("state dir should be created private: %v %v", info, err)
	}
}

func TestSaveAndReloadAllDocuments(t *testing.T) {
	dir := t.TempDir()
	withStore(t, dir, func(s *Store) {
		q := NewQueue()
		first := q.Append(testEntry("abc123"))
		second := q.Append(testEntry("def456"))
		if first.Seq != 1 || second.Seq != 2 || q.NextSeq != 3 {
			t.Fatalf("Append seqs = %d, %d (next %d)", first.Seq, second.Seq, q.NextSeq)
		}
		if err := s.SaveQueue(repoID, q); err != nil {
			t.Fatal(err)
		}
		reg := NewRegistry()
		reg.Repositories = []Repository{{ID: repoID, Root: "/work/app", RegisteredAt: t0}}
		if err := s.SaveRegistry(reg); err != nil {
			t.Fatal(err)
		}
		p := NewPRs()
		p.PRs = []PR{{Number: 1, Title: "t", Head: "feat", Base: "main", State: PROpen, CreatedAt: t0, UpdatedAt: t0}}
		p.Next = 2
		if err := s.SavePRs(repoID, p); err != nil {
			t.Fatal(err)
		}
	})
	withStore(t, dir, func(s *Store) {
		q, err := s.LoadQueue(repoID)
		if err != nil || len(q.Entries) != 2 || q.Entries[1].CommitID != "def456" || !q.Entries[0].ScheduledAt.Equal(t0) {
			t.Errorf("queue = %+v, %v", q, err)
		}
		if r, err := s.LoadRegistry(); err != nil || r.Find(repoID) != 0 || r.Find("ffffffffffffffff") != -1 {
			t.Errorf("registry = %+v, %v", r, err)
		}
		if p, err := s.LoadPRs(repoID); err != nil || p.Find(1) != 0 || p.PRs[0].Head != "feat" {
			t.Errorf("prs = %+v, %v", p, err)
		}
	})
	for _, name := range []string{registryName, lockName, filepath.Join(reposDir, repoID, queueName), filepath.Join(reposDir, repoID, prsName)} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: want private file, got %v, %v", name, info, err)
		}
	}
	withStore(t, dir, func(s *Store) {
		if err := s.RemoveRepo(repoID); err != nil {
			t.Fatal(err)
		}
		if q, err := s.LoadQueue(repoID); err != nil || len(q.Entries) != 0 {
			t.Errorf("after RemoveRepo: %+v, %v", q, err)
		}
	})
}

func TestInvalidDocumentsAreRejectedAndNotWritten(t *testing.T) {
	bad := func(mutate func(*Entry)) Queue {
		q := NewQueue()
		q.Append(testEntry("c1"))
		mutate(&q.Entries[0])
		return q
	}
	cases := map[string]Queue{
		"unknown state":      bad(func(e *Entry) { e.State = "weird" }),
		"no kind":            bad(func(e *Entry) { e.Kind = "" }),
		"no scheduled time":  bad(func(e *Entry) { e.ScheduledAt = time.Time{} }),
		"queued no commit":   bad(func(e *Entry) { e.CommitID = "" }),
		"reservation no pid": bad(func(e *Entry) { e.State = EntryReserved }),
		"seq not below next": bad(func(e *Entry) { e.Seq = 5 }),
		"seq not increasing": func() Queue {
			q := NewQueue()
			q.Append(testEntry("a"))
			q.Append(testEntry("b"))
			q.Entries[1].Seq = 1
			return q
		}(),
		"wrong version": {SchemaVersion: 7},
	}
	for name, q := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			withStore(t, dir, func(s *Store) {
				if err := s.SaveQueue(repoID, q); err == nil {
					t.Error("expected validation error")
				}
			})
			if _, err := os.Stat(filepath.Join(dir, reposDir, repoID, queueName)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("invalid queue was written: %v", err)
			}
		})
	}

	dir := t.TempDir()
	withStore(t, dir, func(s *Store) {
		reg := NewRegistry()
		reg.Repositories = []Repository{{ID: repoID, Root: "/a", RegisteredAt: t0}, {ID: repoID, Root: "/b", RegisteredAt: t0}}
		if err := s.SaveRegistry(reg); err == nil {
			t.Error("duplicate repository should be rejected")
		}
		reg.Repositories = []Repository{{ID: "../escape", Root: "/a", RegisteredAt: t0}}
		if err := s.SaveRegistry(reg); err == nil {
			t.Error("malformed id should be rejected")
		}
		p := NewPRs()
		p.PRs = []PR{{Number: 1, Head: "a", Base: "b", State: "weird", CreatedAt: t0}}
		p.Next = 2
		if err := s.SavePRs(repoID, p); err == nil {
			t.Error("unknown PR state should be rejected")
		}
		p.PRs[0].State = PROpen
		p.Next = 1
		if err := s.SavePRs(repoID, p); err == nil {
			t.Error("PR number at or above next should be rejected")
		}
		if _, err := s.LoadQueue("../../etc"); err == nil {
			t.Error("a path-like repository id must be refused")
		}
	})
}

func TestNewerSchemaIsPreservedUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, registryName)
	original := []byte(`{"schema_version": 2, "repositories": "a format this build cannot read"}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	withStore(t, dir, func(s *Store) {
		if _, err := s.LoadRegistry(); !errors.Is(err, ErrUnsupportedSchema) || !strings.Contains(err.Error(), "upgrade") {
			t.Errorf("load err = %v", err)
		}
		if err := s.SaveRegistry(NewRegistry()); !errors.Is(err, ErrUnsupportedSchema) {
			t.Errorf("save err = %v", err)
		}
	})
	after, _ := os.ReadFile(path)
	if !bytes.Equal(original, after) {
		t.Errorf("newer-schema file was modified:\n%s", after)
	}
}

func TestUnparseableFileIsNeverOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, reposDir, repoID, queueName)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte(`{"schema_version": 1, "entries": [`)
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	withStore(t, dir, func(s *Store) {
		if _, err := s.LoadQueue(repoID); err == nil {
			t.Error("load should fail on a corrupt queue")
		}
		if err := s.SaveQueue(repoID, NewQueue()); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
			t.Errorf("save err = %v", err)
		}
	})
	after, _ := os.ReadFile(path)
	if !bytes.Equal(corrupt, after) {
		t.Error("corrupt file was replaced")
	}
}

func TestLockReleasedAfterError(t *testing.T) {
	dir := t.TempDir()
	boom := errors.New("boom")
	if err := WithLock(context.Background(), dir, func(*Store) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := WithLock(ctx, dir, func(*Store) error { return nil }); err != nil {
		t.Errorf("lock was not released after an error: %v", err)
	}
}

func TestLockReleasedAfterPanic(t *testing.T) {
	dir := t.TempDir()
	func() {
		defer func() { recover() }()
		WithLock(context.Background(), dir, func(*Store) error { panic("x") })
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := WithLock(ctx, dir, func(*Store) error { return nil }); err != nil {
		t.Errorf("lock was not released after a panic: %v", err)
	}
}

func addEntry(ctx context.Context, dir, id string, pause time.Duration) error {
	return WithLock(ctx, dir, func(s *Store) error {
		q, err := s.LoadQueue(repoID)
		if err != nil {
			return err
		}
		time.Sleep(pause) // widen the read-modify-write window
		q.Append(testEntry(id))
		return s.SaveQueue(repoID, q)
	})
}

func TestGoroutinesContendingLoseNoUpdates(t *testing.T) {
	dir := t.TempDir()
	const n = 12
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- addEntry(context.Background(), dir, fmt.Sprintf("g%d", i), 5*time.Millisecond)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	withStore(t, dir, func(s *Store) {
		q, err := s.LoadQueue(repoID)
		if err != nil || len(q.Entries) != n {
			t.Errorf("entries = %d (want %d), err = %v", len(q.Entries), n, err)
		}
	})
}

func TestCancellationWhileWaiting(t *testing.T) {
	dir := t.TempDir()
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- WithLock(context.Background(), dir, func(*Store) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	ran := false
	start := time.Now()
	err := WithLock(ctx, dir, func(*Store) error { ran = true; return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
	if ran {
		t.Error("fn must not run when the lock was not acquired")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("cancellation was not prompt")
	}

	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if err := WithLock(canceled, t.TempDir(), func(*Store) error { ran = true; return nil }); !errors.Is(err, context.Canceled) || ran {
		t.Errorf("an already-canceled context must not run fn: err=%v ran=%v", err, ran)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestIndependentStateDirectoriesDoNotBlock(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	err := WithLock(context.Background(), a, func(*Store) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return WithLock(ctx, b, func(*Store) error { return nil })
	})
	if err != nil {
		t.Errorf("locks on different directories interfered: %v", err)
	}
}

// Child-process helper: the tests below re-run this test binary.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("GITDROP_HELPER")
	if mode == "" {
		t.Skip("helper process only")
	}
	dir := os.Getenv("GITDROP_HELPER_DIR")
	switch mode {
	case "hold":
		err := WithLock(context.Background(), dir, func(*Store) error {
			fmt.Println("locked")
			bufio.NewReader(os.Stdin).ReadByte() // hold until the parent closes stdin
			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "add":
		if err := addEntry(context.Background(), dir, os.Getenv("GITDROP_HELPER_ID"), 20*time.Millisecond); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func helper(t *testing.T, mode, dir string, extra ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "GITDROP_HELPER="+mode, "GITDROP_HELPER_DIR="+dir)
	cmd.Env = append(cmd.Env, extra...)
	cmd.Stderr = os.Stderr
	return cmd
}

func TestLockBlocksAnotherProcess(t *testing.T) {
	dir := t.TempDir()
	holder := helper(t, "hold", dir)
	stdin, _ := holder.StdinPipe()
	stdout, _ := holder.StdoutPipe()
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("holder did not lock: %q %v", line, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := WithLock(ctx, dir, func(*Store) error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded while another process holds the lock", err)
	}

	stdin.Close()
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if err := WithLock(ctx2, dir, func(*Store) error { return nil }); err != nil {
		t.Errorf("lock not released when the holder exited: %v", err)
	}
}

func TestProcessesContendingLoseNoUpdates(t *testing.T) {
	dir := t.TempDir()
	const n = 6
	var cmds []*exec.Cmd
	for i := 0; i < n; i++ {
		c := helper(t, "add", dir, fmt.Sprintf("GITDROP_HELPER_ID=p%d", i))
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, c)
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	withStore(t, dir, func(s *Store) {
		q, err := s.LoadQueue(repoID)
		if err != nil || len(q.Entries) != n {
			t.Errorf("entries = %d (want %d), err = %v", len(q.Entries), n, err)
		}
	})
}
