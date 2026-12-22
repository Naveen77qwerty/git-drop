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

func testEntry(id string) Entry {
	return Entry{
		ID: id, RepoRoot: "/work/app", Status: StatusReserved,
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
		l, err := s.LoadLedger()
		if err != nil || l.SchemaVersion != 1 || len(l.Entries) != 0 {
			t.Errorf("ledger = %+v, %v", l, err)
		}
		r, err := s.LoadRegistry()
		if err != nil || len(r.Repositories) != 0 {
			t.Errorf("registry = %+v, %v", r, err)
		}
		rec, err := s.LoadRecovery()
		if err != nil || len(rec.Records) != 0 {
			t.Errorf("recovery = %+v, %v", rec, err)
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
		l := NewLedger()
		e := testEntry("e1")
		e.Status = StatusCommitted
		e.CommitID = "abc123"
		authored := t0.Add(-time.Hour)
		e.AuthorDate = &authored
		l.Entries = append(l.Entries, e)
		if err := s.SaveLedger(l); err != nil {
			t.Fatal(err)
		}
		reg := NewRegistry()
		reg.Repositories = []Repository{{Root: "/work/app", RegisteredAt: t0}}
		if err := s.SaveRegistry(reg); err != nil {
			t.Fatal(err)
		}
		rec := NewRecovery()
		rec.Records = []RecoveryRecord{{
			OperationID: "op1", EntryID: "e1", RepoRoot: "/work/app",
			StartedAt: t0, Transition: TransitionReserved,
		}}
		if err := s.SaveRecovery(rec); err != nil {
			t.Fatal(err)
		}
	})
	withStore(t, dir, func(s *Store) {
		l, err := s.LoadLedger()
		if err != nil || len(l.Entries) != 1 || l.Entries[0].CommitID != "abc123" ||
			l.Entries[0].AuthorDate == nil || !l.Entries[0].AuthorDate.Equal(t0.Add(-time.Hour)) {
			t.Errorf("ledger = %+v, %v", l, err)
		}
		if r, err := s.LoadRegistry(); err != nil || len(r.Repositories) != 1 {
			t.Errorf("registry = %+v, %v", r, err)
		}
		if r, err := s.LoadRecovery(); err != nil || len(r.Records) != 1 || r.Records[0].Transition != TransitionReserved {
			t.Errorf("recovery = %+v, %v", r, err)
		}
	})
	for _, name := range []string{ledgerName, registryName, recoveryName, lockName} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: want private file, got %v, %v", name, info, err)
		}
	}
}

func TestUnsetTimesAreOmittedFromJSON(t *testing.T) {
	dir := t.TempDir()
	withStore(t, dir, func(s *Store) {
		l := NewLedger()
		l.Entries = []Entry{testEntry("e1")}
		if err := s.SaveLedger(l); err != nil {
			t.Fatal(err)
		}
	})
	data, _ := os.ReadFile(filepath.Join(dir, ledgerName))
	if strings.Contains(string(data), "0001-01-01") {
		t.Errorf("zero time serialized:\n%s", data)
	}
}

func TestInvalidDocumentsAreRejectedAndNotWritten(t *testing.T) {
	bad := func(mutate func(*Entry)) Ledger {
		e := testEntry("e1")
		mutate(&e)
		l := NewLedger()
		l.Entries = []Entry{e}
		return l
	}
	cases := map[string]Ledger{
		"missing id":          bad(func(e *Entry) { e.ID = "" }),
		"relative repo":       bad(func(e *Entry) { e.RepoRoot = "app" }),
		"unknown status":      bad(func(e *Entry) { e.Status = "weird" }),
		"no scheduled time":   bad(func(e *Entry) { e.ScheduledAt = time.Time{} }),
		"committed no commit": bad(func(e *Entry) { e.Status = StatusCommitted }),
		"duplicate id": func() Ledger {
			l := NewLedger()
			l.Entries = []Entry{testEntry("x"), testEntry("x")}
			return l
		}(),
		"wrong version": {SchemaVersion: 7},
	}
	for name, l := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			withStore(t, dir, func(s *Store) {
				if err := s.SaveLedger(l); err == nil {
					t.Error("expected validation error")
				}
			})
			if _, err := os.Stat(filepath.Join(dir, ledgerName)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("invalid ledger was written: %v", err)
			}
		})
	}

	dir := t.TempDir()
	withStore(t, dir, func(s *Store) {
		reg := NewRegistry()
		reg.Repositories = []Repository{{Root: "/a", RegisteredAt: t0}, {Root: "/a", RegisteredAt: t0}}
		if err := s.SaveRegistry(reg); err == nil {
			t.Error("duplicate repository should be rejected")
		}
		rec := NewRecovery()
		rec.Records = []RecoveryRecord{{OperationID: "o", EntryID: "e", RepoRoot: "/a", StartedAt: t0, Transition: "nope"}}
		if err := s.SaveRecovery(rec); err == nil {
			t.Error("unknown transition should be rejected")
		}
	})
}

func TestNewerSchemaIsPreservedUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ledgerName)
	original := []byte(`{"schema_version": 2, "entries": "a format this build cannot read"}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	withStore(t, dir, func(s *Store) {
		if _, err := s.LoadLedger(); !errors.Is(err, ErrUnsupportedSchema) || !strings.Contains(err.Error(), "upgrade") {
			t.Errorf("load err = %v", err)
		}
		if err := s.SaveLedger(NewLedger()); !errors.Is(err, ErrUnsupportedSchema) {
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
	path := filepath.Join(dir, ledgerName)
	corrupt := []byte(`{"schema_version": 1, "entries": [`)
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	withStore(t, dir, func(s *Store) {
		if _, err := s.LoadLedger(); err == nil {
			t.Error("load should fail on corrupt ledger")
		}
		if err := s.SaveLedger(NewLedger()); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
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
		l, err := s.LoadLedger()
		if err != nil {
			return err
		}
		time.Sleep(pause) // widen the read-modify-write window
		l.Entries = append(l.Entries, testEntry(id))
		return s.SaveLedger(l)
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
		l, err := s.LoadLedger()
		if err != nil || len(l.Entries) != n {
			t.Errorf("entries = %d (want %d), err = %v", len(l.Entries), n, err)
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
	mode := os.Getenv("GIT_DROP_HELPER")
	if mode == "" {
		t.Skip("helper process only")
	}
	dir := os.Getenv("GIT_DROP_HELPER_DIR")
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
		if err := addEntry(context.Background(), dir, os.Getenv("GIT_DROP_HELPER_ID"), 20*time.Millisecond); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func helper(t *testing.T, mode, dir string, extra ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "GIT_DROP_HELPER="+mode, "GIT_DROP_HELPER_DIR="+dir)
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
		c := helper(t, "add", dir, fmt.Sprintf("GIT_DROP_HELPER_ID=p%d", i))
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
		l, err := s.LoadLedger()
		if err != nil || len(l.Entries) != n {
			t.Errorf("entries = %d (want %d), err = %v", len(l.Entries), n, err)
		}
	})
}
