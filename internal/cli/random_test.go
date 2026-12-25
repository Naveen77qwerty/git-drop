package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRandomHistories is the outside judge for gitdrop's safety rules. It runs
// the real gitdrop binary and real Git against a local remote, making random
// commits, branches, merges, rebases, pull requests, teammate pushes, resets
// and pushes while a fake clock moves forward, and after every step checks:
//
//   - leak: no remote ref reaches a commit dated after the clock;
//   - still: queue, plan, limit, doctor and push never move a local branch;
//   - cap: a gitdrop command never takes a day over its limit;
//   - stable: the queue reads the same twice in a row;
//   - push: after gitdrop push --all, nothing is left ready (unless the
//     remote has moved on and the push was refused);
//   - delivery: at the end, once everything is due and integrated, gitdrop
//     push --all leaves nothing outgoing.
//
// GITDROP_RANDOM_SEEDS (default 3) and GITDROP_RANDOM_STEPS (default 60) set
// the size; GITDROP_RANDOM_SEED runs one seed. A failure prints the seed and
// the steps that led to it, so it can be replayed.
func TestRandomHistories(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	seeds := envInt("GITDROP_RANDOM_SEEDS", 3)
	steps := envInt("GITDROP_RANDOM_STEPS", 60)
	if raceEnabled && os.Getenv("GITDROP_RANDOM_STEPS") == "" {
		seeds, steps = 1, 20 // race-instrumented binaries are slow; run the long checks without -race
	}
	first := int64(1)
	if v := os.Getenv("GITDROP_RANDOM_SEED"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		first, seeds = n, 1
	}
	for seed := first; seed < first+int64(seeds); seed++ {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			w := newWorld(t, seed)
			for i := 0; i < steps; i++ {
				w.step(i)
			}
			w.finish()
		})
	}
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

type world struct {
	t        *testing.T
	rng      *rand.Rand
	seed     int64
	zone     string         // the time zone gitdrop counts days in
	machine  *time.Location // the zone plain Git commits are dated in
	root     string
	repo     string // the user's clone
	mate     string // a teammate's clone
	remote   string // bare remote
	env      []string
	now      time.Time
	limit    int
	files    int
	log      []string // what happened, for the failure report
	branches []string
	prs      []int
	action   string
	stats    map[string]*[2]int // action -> gitdrop runs that succeeded, failed
}

func newWorld(t *testing.T, seed int64) *world {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	gitconfig := "[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n\tskippedCherryPicks = false\n[user]\n\tname = Dev\n\temail = dev@example.com\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(gitconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &world{
		t: t, rng: rand.New(rand.NewSource(seed)), seed: seed, root: root,
		repo: filepath.Join(root, "repo"), mate: filepath.Join(root, "mate"), remote: filepath.Join(root, "remote.git"),
		now:      time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC),
		limit:    3,
		branches: []string{"main"},
		stats:    map[string]*[2]int{},
	}
	// Days run in one zone while plain commits may carry another offset, so
	// the count must place each commit on the date its own offset shows.
	zones := []string{"UTC", "Asia/Kolkata", "America/New_York", "Pacific/Chatham", "America/St_Johns"}
	w.zone = zones[w.rng.Intn(len(zones))]
	machine := zones[w.rng.Intn(len(zones))]
	var err error
	if w.machine, err = time.LoadLocation(machine); err != nil {
		t.Fatal(err)
	}
	w.record("gitdrop counts days in %s; plain commits are dated in %s", w.zone, machine)
	w.env = []string{
		"HOME=" + home,
		"PATH=" + os.Getenv("PATH"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"GITDROP_CONFIG=" + filepath.Join(home, ".config", "gitdrop"),
		"GITDROP_STATE=" + filepath.Join(home, ".local", "state", "gitdrop"),
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_EDITOR=true", "GIT_PAGER=cat", "TZ=" + machine, "LC_ALL=C",
	}
	if d := os.Getenv("GOCOVERDIR"); d != "" {
		// A coverage run: without it, gitdrop warns after its JSON.
		w.env = append(w.env, "GOCOVERDIR="+d)
	}
	w.must(root, "git", "init", "-q", "--bare", w.remote)
	w.must(root, "git", "init", "-q", w.repo)
	w.writeFile(w.repo, "base.txt")
	w.must(w.repo, "git", "add", "-A")
	w.gitAt(w.repo, w.now.AddDate(0, 0, -30), "commit", "-qm", "base")
	w.must(w.repo, "git", "remote", "add", "origin", w.remote)
	w.must(w.repo, "git", "push", "-q", "-u", "origin", "main")
	w.must(root, "git", "clone", "-q", w.remote, w.mate)
	w.must(w.mate, "git", "config", "user.email", "mate@example.com")
	w.must(w.mate, "git", "config", "user.name", "Mate")
	w.must(w.repo, "gitdrop", "setup")
	w.must(w.repo, "gitdrop", "limit", strconv.Itoa(w.limit))
	w.must(w.repo, "gitdrop", "limit", "--timezone", w.zone)
	return w
}

// step runs one random action and checks the rules.
func (w *world) step(i int) {
	actions := []struct {
		weight int
		name   string
		run    func()
	}{
		{14, "commit", w.actCommit},
		{3, "commit --date", w.actCommitDate},
		{2, "fixup", w.actFixup},
		{1, "force", w.actForce},
		{2, "amend", w.actAmend},
		{2, "plain commit", w.actPlainCommit},
		{8, "advance clock", w.actAdvance},
		{6, "gitdrop push", w.actPush},
		{3, "push --rebase/--merge/--keep-remote", w.actResolve},
		{3, "git push", w.actGitPush},
		{3, "branch", w.actBranch},
		{4, "switch", w.actSwitch},
		{3, "merge", w.actMerge},
		{2, "rebase", w.actRebase},
		{2, "cherry-pick", w.actCherryPick},
		{2, "revert", w.actRevert},
		{3, "teammate push", w.actTeammate},
		{3, "pull", w.actPull},
		{2, "pr create", w.actPRCreate},
		{2, "pr merge", w.actPRMerge},
		{1, "reset", w.actReset},
		{1, "tag push", w.actTagPush},
	}
	total := 0
	for _, a := range actions {
		total += a.weight
	}
	n := w.rng.Intn(total)
	for _, a := range actions {
		if n < a.weight {
			w.record("step %d at %s: %s", i, w.now.Format(time.RFC3339), a.name)
			w.action = a.name
			a.run()
			w.action = "checks"
			break
		}
		n -= a.weight
	}
	w.cleanup()
	w.checkLeak()
	w.checkStable()
}

// ---- actions ----

func (w *world) actCommit() {
	w.newChange()
	w.gitdropCounted("commit", "-q", "-m", w.subject("c"))
}

func (w *world) actCommitDate() {
	w.newChange()
	d := w.now.AddDate(0, 0, 1+w.rng.Intn(4))
	args := []string{"commit", "-q", "--date", d.Format("2006-01-02")}
	if w.rng.Intn(2) == 0 {
		args = append(args, "--at", fmt.Sprintf("%02d:%02d", w.rng.Intn(24), w.rng.Intn(60)))
	}
	w.gitdropCounted(append(args, "-m", w.subject("d"))...)
}

func (w *world) actFixup() {
	w.newChange()
	w.run(w.repo, "gitdrop", "commit", "-q", "--fixup=HEAD")
}

func (w *world) actForce() {
	w.newChange()
	w.run(w.repo, "gitdrop", "force", "-q", "-m", w.subject("f"))
}

func (w *world) actAmend() {
	w.newChange()
	if w.rng.Intn(3) == 0 {
		d := w.now.AddDate(0, 0, 1+w.rng.Intn(3))
		w.gitdropCounted("commit", "-q", "--amend", "--no-edit", "--date", d.Format("2006-01-02"))
		return
	}
	w.gitdropCounted("commit", "-q", "--amend", "--no-edit")
}

func (w *world) actPlainCommit() {
	w.newChange()
	w.gitAt(w.repo, w.now, "commit", "-qm", w.subject("p"))
}

func (w *world) actAdvance() {
	var d time.Duration
	switch w.rng.Intn(4) {
	case 0:
		d = time.Duration(1+w.rng.Intn(120)) * time.Second
	case 1:
		d = time.Duration(1+w.rng.Intn(180)) * time.Minute
	case 2:
		d = time.Duration(1+w.rng.Intn(30)) * time.Hour
	default:
		d = time.Duration(1+w.rng.Intn(4)) * 24 * time.Hour
	}
	w.now = w.now.Add(d)
}

func (w *world) actPush() {
	w.pushAll()
}

// actResolve pushes the current branch with a choice for a remote that has
// commits it lacks (a teammate's, or the old copy of an amended commit).
// Rebasing keeps author dates and merges never count, so no day may go over.
func (w *world) actResolve() {
	w.gitdropCounted("push", "-q", w.pick([]string{"--rebase", "--merge", "--keep-remote"}))
}

func (w *world) actGitPush() {
	// The hook must refuse anything scheduled for later; the leak check
	// after the step catches it if it does not.
	w.run(w.repo, "git", "push", "-q", "origin", "HEAD")
}

func (w *world) actBranch() {
	name := fmt.Sprintf("b%d", len(w.branches))
	if _, ok := w.run(w.repo, "git", "switch", "-q", "-c", name); ok {
		w.branches = append(w.branches, name)
	}
}

func (w *world) actSwitch() {
	w.run(w.repo, "git", "switch", "-q", w.pick(w.branches))
}

func (w *world) actMerge() {
	other := w.pick(w.branches)
	if other == w.current() {
		return
	}
	w.gitdropCounted("merge", "--no-edit", "-q", other)
}

func (w *world) actRebase() {
	if w.current() == "main" {
		return
	}
	w.run(w.repo, "gitdrop", "rebase", "-q", "main")
}

func (w *world) actCherryPick() {
	other := w.pick(w.branches)
	if other == w.current() {
		return
	}
	// A commit of the other branch that this one does not have yet.
	out, _ := w.run(w.repo, "git", "rev-list", "--no-merges", other, "--not", "HEAD")
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return
	}
	w.gitdropCounted("cherry-pick", w.pick(ids))
}

func (w *world) actRevert() {
	if w.rng.Intn(3) == 0 {
		w.gitdropCounted("revert", "--no-edit", "HEAD~2..HEAD")
		return
	}
	w.gitdropCounted("revert", "--no-edit", "HEAD")
}

func (w *world) actTeammate() {
	w.run(w.mate, "git", "pull", "-q", "--no-rebase", "--no-edit")
	w.writeFile(w.mate, "mate")
	w.must(w.mate, "git", "add", "-A")
	w.gitAt(w.mate, w.now, "commit", "-qm", w.subject("mate"))
	w.run(w.mate, "git", "push", "-q", "origin", "main")
}

func (w *world) actPull() {
	if w.current() != "main" {
		return
	}
	if w.rng.Intn(2) == 0 {
		w.gitdropCounted("pull", "-q", "--no-rebase", "--no-edit")
	} else {
		w.gitdropCounted("pull", "-q", "--rebase")
	}
}

func (w *world) actPRCreate() {
	head := w.current()
	if head == "main" {
		return
	}
	out, ok := w.run(w.repo, "gitdrop", "pr", "create", "--base", "main", "--title", "pr "+head)
	if !ok {
		return
	}
	if i := strings.Index(out, "#"); i >= 0 {
		end := i + 1
		for end < len(out) && out[end] >= '0' && out[end] <= '9' {
			end++
		}
		if n, err := strconv.Atoi(out[i+1 : end]); err == nil {
			w.prs = append(w.prs, n)
		}
	}
}

func (w *world) actPRMerge() {
	if len(w.prs) == 0 {
		return
	}
	n := w.prs[w.rng.Intn(len(w.prs))]
	how := []string{"--merge", "--squash", "--rebase"}[w.rng.Intn(3)]
	w.gitdropCounted("pr", "merge", strconv.Itoa(n), how)
}

func (w *world) actReset() {
	w.run(w.repo, "git", "reset", "-q", "--hard", "HEAD~1")
}

func (w *world) actTagPush() {
	tag := fmt.Sprintf("t%d", w.files)
	w.run(w.repo, "git", "tag", tag)
	w.run(w.repo, "git", "push", "-q", "origin", tag)
}

// ---- checks ----

// gitdropCounted runs a gitdrop command that may create counted commits and
// checks that no day it touched went over the limit because of it.
func (w *world) gitdropCounted(args ...string) {
	before := w.counts()
	w.run(w.repo, append([]string{"gitdrop"}, args...)...)
	after := w.counts()
	for day, n := range after {
		if n > w.limit && n > before[day] {
			w.fail("cap: %s has %d counted commits (limit %d, %d before `gitdrop %s`)", day, n, w.limit, before[day], strings.Join(args, " "))
		}
	}
}

// counts returns the number of counted commits per day, the way the README
// defines it: non-merge commits by the user on any branch or remote ref,
// once per (email, author time, subject), minus fixup/squash/amend subjects
// and forced commits, each on the date its own offset shows.
func (w *world) counts() map[string]int {
	forced := w.forcedKeys()
	out, _ := w.run(w.repo, "git", "log", "--no-merges", "--branches", "--remotes", "HEAD", "--date=format:%Y-%m-%d", "--format=%ad%x00%aE%x00%at%x00%s")
	seen := map[string]bool{}
	days := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		day, line, _ := strings.Cut(line, "\x00")
		f := strings.SplitN(line, "\x00", 3)
		if len(f) != 3 || f[0] != "dev@example.com" {
			continue
		}
		key := line
		if seen[key] {
			continue
		}
		seen[key] = true
		if strings.HasPrefix(f[2], "fixup! ") || strings.HasPrefix(f[2], "squash! ") || strings.HasPrefix(f[2], "amend! ") || forced[key] {
			continue
		}
		days[day]++
	}
	return days
}

// forcedKeys reads the keys of forced commits from the queue file.
func (w *world) forcedKeys() map[string]bool {
	keys := map[string]bool{}
	dir := filepath.Join(w.envValue("GITDROP_STATE"), "repos")
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || filepath.Base(path) != "queue.json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var q struct {
			Entries []struct {
				Forced bool `json:"forced"`
				Key    struct {
					Email      string `json:"email"`
					AuthorUnix int64  `json:"author_unix"`
					Subject    string `json:"subject"`
				} `json:"key"`
			} `json:"entries"`
		}
		if json.Unmarshal(data, &q) == nil {
			for _, e := range q.Entries {
				if e.Forced {
					keys[fmt.Sprintf("%s\x00%d\x00%s", e.Key.Email, e.Key.AuthorUnix, e.Key.Subject)] = true
				}
			}
		}
		return nil
	})
	return keys
}

// checkLeak fails if any commit on the remote is dated after the clock.
func (w *world) checkLeak() {
	out, _ := w.run(w.remote, "git", "log", "--all", "--format=%H %at %ct %s")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.SplitN(line, " ", 4)
		if len(f) < 3 {
			continue
		}
		a, _ := strconv.ParseInt(f[1], 10, 64)
		c, _ := strconv.ParseInt(f[2], 10, 64)
		if latest := max(a, c); latest > w.now.Unix() {
			w.fail("leak: the remote has %s (%q) dated %s, after the clock %s",
				f[0][:7], strings.Join(f[3:], " "), time.Unix(latest, 0).UTC().Format(time.RFC3339), w.now.Format(time.RFC3339))
		}
	}
}

// checkStable runs the read-only commands, checks they move no local ref and
// that the queue reads the same twice.
func (w *world) checkStable() {
	refs := w.localRefs()
	q1, ok1 := w.run(w.repo, "gitdrop", "queue", "--json")
	q2, ok2 := w.run(w.repo, "gitdrop", "queue", "--json")
	if !ok1 || !ok2 {
		w.fail("stable: gitdrop queue failed:\n%s\n%s", q1, q2)
	}
	if q1 != q2 {
		w.fail("stable: gitdrop queue changed between two reads:\n%s\n---\n%s", q1, q2)
	}
	w.run(w.repo, "gitdrop", "plan", "3")
	w.run(w.repo, "gitdrop", "limit")
	w.run(w.repo, "gitdrop", "doctor")
	if after := w.localRefs(); after != refs {
		w.fail("still: a read-only command moved a local ref:\n%s\n---\n%s", refs, after)
	}
}

// pushAll runs gitdrop push --all and checks it left nothing ready, unless
// the remote had moved on.
func (w *world) pushAll() bool {
	refs := w.localRefs()
	out, ok := w.run(w.repo, "gitdrop", "push", "--all")
	if after := w.localRefs(); after != refs {
		w.fail("still: gitdrop push moved a local ref:\n%s\n---\n%s", refs, after)
	}
	if !ok {
		if w.diverged() {
			return false
		}
		w.fail("push: gitdrop push --all failed without the remote moving on:\n%s", out)
	}
	var q queueView
	js, _ := w.run(w.repo, "gitdrop", "queue", "--json")
	if err := json.Unmarshal([]byte(js), &q); err != nil {
		w.fail("push: cannot read the queue: %v\n%s", err, js)
	}
	for _, l := range q.Lanes {
		if l.Ready > 0 && l.Remote != "" {
			w.fail("push: %s still has %d ready after gitdrop push --all:\n%s", l.Branch, l.Ready, out)
		}
	}
	return ok
}

// diverged reports whether some branch's remote counterpart has commits the
// local branch lacks (so a push is refused as non-fast-forward).
func (w *world) diverged() bool {
	w.run(w.repo, "git", "fetch", "-q", "origin")
	out, _ := w.run(w.repo, "git", "for-each-ref", "--format=%(refname:short) %(upstream:short)", "refs/heads")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		remote := "origin/" + f[0]
		if len(f) == 2 {
			remote = f[1]
		}
		if _, ok := w.run(w.repo, "git", "rev-parse", "-q", "--verify", remote); !ok {
			continue
		}
		if n, _ := w.run(w.repo, "git", "rev-list", "--count", f[0]+".."+remote); strings.TrimSpace(n) != "0" {
			return true
		}
	}
	return false
}

// finish moves the clock past every scheduled commit, integrates the
// teammate's work, and checks that everything gets delivered.
func (w *world) finish() {
	w.record("finish")
	w.cleanup()
	w.now = w.now.AddDate(0, 0, 30)
	for _, b := range w.branches {
		if _, ok := w.run(w.repo, "git", "switch", "-q", b); !ok {
			continue
		}
		if _, ok := w.run(w.repo, "git", "rev-parse", "-q", "--verify", "origin/"+b); ok {
			// Unrelated histories: an amend of the pushed root commit
			// gives the branch a new root; bring the remote one in anyway.
			w.run(w.repo, "gitdrop", "pull", "-q", "--no-rebase", "--no-edit", "--allow-unrelated-histories", "origin", b)
			w.cleanup()
		}
	}
	w.pushAll()
	w.checkLeak()
	var q queueView
	js, _ := w.run(w.repo, "gitdrop", "queue", "--json")
	if err := json.Unmarshal([]byte(js), &q); err != nil {
		w.fail("delivery: cannot read the queue: %v", err)
	}
	for _, l := range q.Lanes {
		if l.Remote != "" && len(l.Commits) > 0 {
			w.fail("delivery: %s still has %d outgoing commits a month later:\n%s", l.Branch, len(l.Commits), js)
		}
	}
	var names []string
	for name := range w.stats {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fmt.Fprintf(&b, " %s=%d/%d", name, w.stats[name][0], w.stats[name][0]+w.stats[name][1])
	}
	w.t.Logf("seed %d: clock at %s; gitdrop runs ok/total:%s", w.seed, w.now.Format(time.RFC3339), b.String())
	if os.Getenv("GITDROP_RANDOM_LOG") == "1" {
		w.t.Log(strings.Join(w.log, "\n"))
	}
}

// cleanup ends any operation a failed command left in progress.
func (w *world) cleanup() {
	gitDir := filepath.Join(w.repo, ".git")
	for file, args := range map[string][]string{
		"MERGE_HEAD":       {"merge", "--abort"},
		"CHERRY_PICK_HEAD": {"cherry-pick", "--abort"},
		"REVERT_HEAD":      {"revert", "--abort"},
		"rebase-merge":     {"rebase", "--abort"},
		"rebase-apply":     {"rebase", "--abort"},
		"sequencer":        {"cherry-pick", "--quit"},
	} {
		if _, err := os.Stat(filepath.Join(gitDir, file)); err == nil {
			w.run(w.repo, append([]string{"git"}, args...)...)
		}
	}
	w.run(w.repo, "git", "reset", "-q", "--hard")
}

// ---- helpers ----

func (w *world) newChange() {
	w.writeFile(w.repo, "f")
	w.must(w.repo, "git", "add", "-A")
}

func (w *world) writeFile(dir, prefix string) {
	w.files++
	name := filepath.Join(dir, fmt.Sprintf("%s%d.txt", prefix, w.files))
	if err := os.WriteFile(name, []byte(fmt.Sprintf("%d\n", w.files)), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) subject(prefix string) string { return fmt.Sprintf("%s%d", prefix, w.files) }

func (w *world) pick(list []string) string { return list[w.rng.Intn(len(list))] }

func (w *world) current() string {
	out, _ := w.run(w.repo, "git", "branch", "--show-current")
	return strings.TrimSpace(out)
}

func (w *world) localRefs() string {
	out, _ := w.run(w.repo, "git", "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/tags")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func (w *world) envValue(key string) string {
	for _, kv := range w.env {
		if strings.HasPrefix(kv, key+"=") {
			return kv[len(key)+1:]
		}
	}
	return ""
}

func (w *world) gitAt(dir string, at time.Time, args ...string) {
	d := fmt.Sprintf("@%d %s", at.Unix(), at.In(w.machine).Format("-0700"))
	w.runEnv(dir, []string{"GIT_AUTHOR_DATE=" + d, "GIT_COMMITTER_DATE=" + d}, append([]string{"git"}, args...)...)
}

func (w *world) must(dir string, args ...string) string {
	out, ok := w.run(dir, args...)
	if !ok {
		w.fail("setup command failed: %s\n%s", strings.Join(args, " "), out)
	}
	return out
}

func (w *world) run(dir string, args ...string) (string, bool) {
	return w.runEnv(dir, nil, args...)
}

// runEnv runs a command with the world's environment and clock, returning
// its combined output and whether it succeeded.
func (w *world) runEnv(dir string, extra []string, args ...string) (string, bool) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(append(append([]string{}, w.env...), "GITDROP_NOW="+w.now.Format(time.RFC3339)), extra...)
	cmd.Stdin = bytes.NewReader(nil)
	out, err := cmd.CombinedOutput()
	if args[0] == "gitdrop" && w.action != "" {
		st := w.stats[w.action]
		if st == nil {
			st = &[2]int{}
			w.stats[w.action] = st
		}
		if err == nil {
			st[0]++
		} else {
			st[1]++
		}
	}
	if args[0] == "gitdrop" || err != nil {
		w.record("  $ %s  (exit %v)\n%s", strings.Join(args, " "), exitCode(err), indent(string(out)))
	}
	return string(out), err == nil
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if e, ok := err.(*exec.ExitError); ok {
		return e.ExitCode()
	}
	return -1
}

func indent(s string) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	return "      " + strings.ReplaceAll(s, "\n", "\n      ")
}

func (w *world) record(format string, args ...any) {
	w.log = append(w.log, fmt.Sprintf(format, args...))
}

func (w *world) fail(format string, args ...any) {
	w.t.Helper()
	tail := w.log
	if len(tail) > 80 && os.Getenv("GITDROP_RANDOM_LOG") != "1" {
		tail = tail[len(tail)-80:]
	}
	w.t.Fatalf("seed %d (replay: GITDROP_RANDOM_SEED=%d): %s\n\nlast steps:\n%s\n\nrepository: %s",
		w.seed, w.seed, fmt.Sprintf(format, args...), strings.Join(tail, "\n"), w.repo)
}
