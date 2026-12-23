package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConcurrentCommitsShareTheCap runs gitdrop commit in several linked
// worktrees of one repository at the same moment. They share one queue and
// one daily limit, so the state lock must serialize the scheduling: no day
// may go over the limit, and no two commits may get the same author second.
func TestConcurrentCommitsShareTheCap(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	w := newWorld(t, 1)
	const workers, rounds = 6, 3
	var trees []string
	for i := 0; i < workers; i++ {
		dir := filepath.Join(w.root, fmt.Sprintf("wt%d", i))
		w.must(w.repo, "git", "worktree", "add", "-q", "-b", fmt.Sprintf("wt%d", i), dir)
		trees = append(trees, dir)
	}
	env := append(append([]string{}, w.env...), "GITDROP_NOW="+w.now.Format(time.RFC3339))
	for round := 0; round < rounds; round++ {
		var wg sync.WaitGroup
		errs := make([]string, workers)
		for i, dir := range trees {
			wg.Add(1)
			go func(i int, dir string) {
				defer wg.Done()
				name := fmt.Sprintf("r%d-w%d", round, i)
				if err := os.WriteFile(filepath.Join(dir, name+".txt"), []byte(name), 0o644); err != nil {
					errs[i] = err.Error()
					return
				}
				for _, args := range [][]string{{"git", "add", "-A"}, {"gitdrop", "commit", "-q", "-m", name}} {
					cmd := exec.Command(args[0], args[1:]...)
					cmd.Dir, cmd.Env = dir, env
					if out, err := cmd.CombinedOutput(); err != nil {
						errs[i] = fmt.Sprintf("%s: %v\n%s", strings.Join(args, " "), err, out)
						return
					}
				}
			}(i, dir)
		}
		wg.Wait()
		for i, e := range errs {
			if e != "" {
				t.Fatalf("round %d worker %d: %s", round, i, e)
			}
		}
	}

	for day, n := range w.counts() {
		if n > w.limit {
			t.Errorf("%s has %d counted commits, limit %d", day, n, w.limit)
		}
	}
	out := w.must(w.repo, "git", "log", "--branches", "--format=%at %s", "--author=dev@example.com")
	seen := map[string]string{}
	total := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		at, subject, _ := strings.Cut(line, " ")
		if !strings.HasPrefix(subject, "r") {
			continue
		}
		total++
		if other, dup := seen[at]; dup {
			t.Errorf("%s and %s share the author second %s", other, subject, at)
		}
		seen[at] = subject
	}
	if total != workers*rounds {
		t.Errorf("found %d commits, want %d", total, workers*rounds)
	}
	queue := w.must(w.repo, "gitdrop", "queue")
	if strings.Contains(queue, "Reserved:") {
		t.Errorf("a reservation was left behind:\n%s", queue)
	}
}
