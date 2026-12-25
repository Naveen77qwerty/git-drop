package cli

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// compatCase is one scenario of TestGitCompat: a bash script in which $G is
// the command under test (git on one run, gitdrop on the other).
type compatCase struct {
	name string
	// remote cases push, pull or fetch; they also run against
	// GITDROP_COMPAT_REMOTE.
	remote bool
	// refusal cases end with refuse or both_refuse: gitdrop refuses on
	// purpose, so the final states differ and are not compared.
	refusal bool
	script  string
}

// TestGitCompat uses plain Git as the judge. Each case runs twice in
// identical repositories, once with $G=git and once with $G=gitdrop, and both
// runs must end the same way: the same success or failure for every step, the
// same output for pass-through commands (`same`), and the same repository
// state: commits (trees, messages, authors, parents), refs, upstream
// tracking, index, working tree, stash, an operation in progress, and the
// remote's refs. Dates are the designed difference and are not compared.
//
// Helpers a case can use (see compatPrelude):
//
//	step ARGS          run $G ARGS; record success or failure
//	same ARGS          run $G ARGS; record exit status and output
//	look ARGS          run plain git ARGS; record exit status and output
//	refuse RE ARGS     gitdrop must refuse (stderr matches RE) and change
//	                   nothing; plain git must accept
//	both_refuse RE ARGS  both must refuse
//	probe ARGS         run $G ARGS; output goes to the report, not compared
//	ac FILE TEXT MSG   write, add and commit with a fixed date (plain git)
//	c FILE TEXT        write and add
//	mate ARGS          run ARGS in a teammate's clone of the remote
//	pr_merge HOW HEAD BASE   merge HEAD into BASE on the remote (squash,
//	                   merge or rebase), then delete HEAD there
//	pr_update HEAD BASE      GitHub's "Update branch": merge BASE into HEAD
//	pr_open HEAD BASE  open a pull request; print its number
//	protect BRANCH, unprotect BRANCH   make the remote refuse pushes to BRANCH
//	timer              gitdrop's catch-up timer (push --all-due); nothing
//	                   for plain Git, so it must change nothing Git would not
//
// The pull request helpers call GitHub's API when the remote is on GitHub,
// and otherwise do the same to the refs from a clone of the local remote.
//
// To run the remote cases against a real repository:
//
//	GITDROP_COMPAT_REMOTE=https://github.com/owner/repo go test ./internal/cli -run TestGitCompat
//
// Branch and tag names then get a unique prefix ($MAIN, $FEAT, $TAG), and the
// refs are deleted afterwards. GITDROP_COMPAT_EMAIL sets the commit email;
// GITDROP_COMPAT_REPORT=FILE writes exit-code differences and probes.
func TestGitCompat(t *testing.T) {
	remote := os.Getenv("GITDROP_COMPAT_REMOTE")
	run := strconv.FormatInt(time.Now().Unix()%1679616, 36)
	// gitdrop's clock: 10:00 UTC on 22 December 2026. GitHub dates its own
	// merges by the real clock, so against GitHub the clock runs ahead of it;
	// otherwise a commit on top of a GitHub merge would be "scheduled later".
	clock := int64(1797933600)
	if remote != "" {
		clock = max(clock, time.Now().Unix()+3600)
	}
	if remote != "" {
		t.Cleanup(func() { deleteCompatRefs(t, remote, "gdc-"+run+"-") })
	}
	var mu sync.Mutex
	var report []string
	if path := os.Getenv("GITDROP_COMPAT_REPORT"); path != "" {
		t.Cleanup(func() {
			sort.Strings(report)
			if err := os.WriteFile(path, []byte(strings.Join(report, "")), 0o644); err != nil {
				t.Error(err)
			}
		})
	}
	seen := map[string]bool{}
	for _, c := range compatCases {
		if seen[c.name] {
			t.Fatalf("duplicate case %s", c.name)
		}
		seen[c.name] = true
		if remote != "" && !c.remote {
			continue
		}
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var gp, dp string
			if remote != "" {
				gp, dp = compatPrefix(run, "g", c.name), compatPrefix(run, "d", c.name)
			}
			g := runCompatSide(t, c, "git", remote, gp, clock)
			d := runCompatSide(t, c, "gitdrop", remote, dp, clock)
			if g.transcript != d.transcript {
				t.Errorf("the steps went differently\n--- git\n%s--- gitdrop\n%s", g.transcript, d.transcript)
			}
			if !c.refusal {
				if diff := lineDiff(g.state, d.state); diff != "" {
					t.Errorf("the repositories differ (- git, + gitdrop):\n%s--- steps (git)\n%s", diff, g.transcript)
				}
			}
			notes := codeNotes(g.codes, d.codes)
			if notes != "" {
				t.Logf("exit codes differ:\n%s", notes)
			}
			if d.probes != "" {
				t.Logf("gitdrop probes:\n%s", d.probes)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, n := range strings.SplitAfter(notes, "\n") {
				if n != "" {
					report = append(report, c.name+": exit "+n)
				}
			}
			if d.probes != "" {
				report = append(report, c.name+": probes\n"+indent(d.probes)+"\n")
			}
		})
	}
}

type compatRun struct {
	transcript, state, probes string
	codes                     []string
}

func runCompatSide(t *testing.T, c compatCase, g, remote, prefix string, clock int64) compatRun {
	t.Helper()
	root := filepath.Join(t.TempDir(), g)
	home := filepath.Join(root, ".home")
	cfg := filepath.Join(home, ".config", "gitdrop")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	email := "dev@example.com"
	if e := os.Getenv("GITDROP_COMPAT_EMAIL"); e != "" {
		email = e
	}
	gitconfig := "[init]\n\tdefaultBranch = main\n[user]\n\tname = Dev\n\temail = " + email +
		"\n[advice]\n\tdetachedHead = false\n\tskippedCherryPicks = false\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(gitconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	// A high limit keeps every gitdrop commit on its own clock tick, so
	// the schedule never moves a commit and the two runs stay comparable.
	conf := `{"schema_version": 1, "daily_limit": 1000, "timezone": "UTC"}`
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HOME=" + home, "PATH=" + os.Getenv("PATH"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"GITDROP_CONFIG=" + cfg,
		"GITDROP_STATE=" + filepath.Join(home, ".local", "state", "gitdrop"),
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_EDITOR=true", "GIT_PAGER=cat", "PAGER=cat",
		"TZ=UTC", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0",
		"G=" + g, "ROOT=" + root, "REMOTE_URL=" + remote, "CLOCK0=" + strconv.FormatInt(clock, 10),
		"PREFIX=" + prefix, "MAIN=" + prefix + "main", "FEAT=" + prefix + "feature", "TAG=" + prefix + "v1",
	}
	if d := os.Getenv("GOCOVERDIR"); d != "" {
		// A coverage run: without it, gitdrop warns on stderr and the two
		// runs differ.
		env = append(env, "GOCOVERDIR="+d)
	}
	if remote != "" {
		// Credentials for a real remote come from the caller's
		// GIT_CONFIG_COUNT/KEY/VALUE variables (a credential helper).
		env = append(env, credentialEnv()...)
	}
	cmd := exec.Command("bash", "-c", compatPrelude+compatSetup+c.script+"\n")
	cmd.Dir, cmd.Env = filepath.Dir(root), env
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s run: the scenario itself failed: %v\n%s", g, err, out)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	n := normalizer(root, remote, prefix)
	r := compatRun{
		transcript: n(read(".transcript")),
		probes:     n(read(".probes")),
		codes:      strings.Split(strings.TrimSpace(n(read(".codes"))), "\n"),
	}
	if !c.refusal {
		r.state = n(compatState(t, env, root, prefix, remote != ""))
	}
	return r
}

// compatPrelude defines the helpers every case can use. Each command under
// test gets the next minute of gitdrop's clock, so every gitdrop commit is
// already due by the next step.
const compatPrelude = `set -eu
T="$ROOT/.transcript"; C="$ROOT/.codes"; P="$ROOT/.probes"; OUT="$ROOT/.out"
: > "$T"; : > "$C"; : > "$P"
CLOCK=$CLOCK0
AT=1797760800
tick() { CLOCK=$((CLOCK + 60)); GITDROP_NOW=$(date -u -d "@$CLOCK" +%Y-%m-%dT%H:%M:%SZ); export GITDROP_NOW; }
gat() { local d=$1; shift; GIT_AUTHOR_DATE="$d" GIT_COMMITTER_DATE="$d" git "$@"; }
put() { printf '%s\n' "$2" > "$1"; }
c() { put "$1" "$2"; git add "$1"; }
ac() { put "$1" "$2"; git add "$1"; AT=$((AT + 60)); gat "@$AT +0000" commit -qm "$3"; }
step() {
	tick; local code=0
	"$G" "$@" < "${IN:-/dev/null}" > "$OUT" 2>&1 || code=$?
	echo "G $* = $code" >> "$C"
	if [ "$code" = 0 ]; then printf '$ G %s -> ok\n' "$*" >> "$T"; else printf '$ G %s -> fail\n' "$*" >> "$T"; fi
}
same() {
	tick; local code=0
	"$G" "$@" < "${IN:-/dev/null}" > "$OUT" 2>&1 || code=$?
	printf '$ G %s -> %s\n' "$*" "$code" >> "$T"; cat "$OUT" >> "$T"
}
look() {
	local code=0
	git "$@" > "$OUT" 2>&1 || code=$?
	printf '$ git %s -> %s\n' "$*" "$code" >> "$T"; cat "$OUT" >> "$T"
}
probe() {
	tick; local code=0
	"$G" "$@" < "${IN:-/dev/null}" > "$OUT" 2>&1 || code=$?
	{ printf '$ %s %s -> %s\n' "$G" "$*" "$code"; cat "$OUT"; } >> "$P"
}
mate() {
	if [ ! -d "$ROOT/mate" ]; then
		git clone -q --single-branch --no-tags --branch "$MAIN" "$REMOTE" "$ROOT/mate" 2>/dev/null
		git -C "$ROOT/mate" config user.name Mate
	fi
	(cd "$ROOT/mate" && "$@")
}
statehash() {
	{
		git symbolic-ref -q HEAD || git rev-parse -q --verify HEAD || true
		git for-each-ref --format='%(refname) %(objectname)' | grep -v '^refs/gitdrop/' || true
		git status --porcelain=v1 -uall; git ls-files -s; git stash list
		for f in MERGE_HEAD CHERRY_PICK_HEAD REVERT_HEAD rebase-merge rebase-apply; do
			if [ -e "$(git rev-parse --git-path $f)" ]; then echo "$f"; fi
		done
		git ls-remote origin 2>/dev/null | grep -F "/$PREFIX" || true
	} 2>&1 | sha1sum
}
_refuse() {
	local want=$1 re=$2; shift 2; tick; local code=0
	if [ "$G" = git ]; then
		git "$@" < /dev/null > "$OUT" 2>&1 || code=$?
		if { [ "$want" = accept ] && [ "$code" = 0 ]; } || { [ "$want" = refuse ] && [ "$code" != 0 ]; }; then
			echo "refuse $*: as expected" >> "$T"
		else
			{ echo "refuse $*: git exited $code"; cat "$OUT"; } >> "$T"
		fi
	else
		local before; before=$(statehash)
		gitdrop "$@" < /dev/null > "$OUT" 2>&1 || code=$?
		{ printf '$ gitdrop %s -> %s\n' "$*" "$code"; cat "$OUT"; } >> "$P"
		if [ "$code" != 0 ] && grep -Eq -- "$re" "$OUT" && [ "$before" = "$(statehash)" ]; then
			echo "refuse $*: as expected" >> "$T"
		else
			{ echo "refuse $*: gitdrop exited $code, state $( [ "$before" = "$(statehash)" ] && echo unchanged || echo CHANGED)"; cat "$OUT"; } >> "$T"
		fi
	fi
}
refuse() { _refuse accept "$@"; }
both_refuse() { _refuse refuse "$@"; }
timer() {
	tick
	if [ "$G" = gitdrop ]; then
		local code=0; gitdrop push --all-due > "$OUT" 2>&1 || code=$?
		{ printf '$ gitdrop push --all-due -> %s\n' "$code"; cat "$OUT"; } >> "$P"
	fi
}
GH_REPO=; case "$REMOTE_URL" in https://github.com/*) GH_REPO=${REMOTE_URL#https://github.com/}; GH_REPO=${GH_REPO%.git} ;; esac
api() {
	local tok; tok=$(printf 'protocol=https\nhost=github.com\n\n' | git credential fill 2>/dev/null | sed -n 's/^password=//p')
	curl -sS --fail-with-body -X "$1" -H "Authorization: Bearer $tok" -H "Accept: application/vnd.github+json" \
		"https://api.github.com/repos/$GH_REPO$2" ${3:+--data "$3"}
}
remote_tip() { git ls-remote origin "refs/heads/$1" | cut -f1; }
pr_open() {
	if [ -n "$GH_REPO" ]; then
		local n i
		n=$(api POST /pulls "$(printf '{"title":"compat %s","head":"%s","base":"%s"}' "$1" "$1" "$2")" | jq -r .number)
		# GitHub creates refs/pull/<n>/head a moment after it answers.
		for i in $(seq 1 20); do
			if [ -n "$(git ls-remote origin "refs/pull/$n/head")" ]; then break; fi
			sleep 1
		done
		echo "$n"
	else
		local n; n=$(( $(git ls-remote origin 'refs/pull/*' | wc -l) + 1 ))
		git push -q origin "refs/heads/$1:refs/pull/$n/head" 2>/dev/null; echo "$n"
	fi
}
merger() {
	local m="$ROOT/merger"; AT=$((AT + 60))
	rm -rf "$m"; git clone -q --no-tags "$REMOTE" "$m" 2>/dev/null; git -C "$m" config user.name Merger
}
pr_merge() {
	local how=$1 head=$2 base=$3 m="$ROOT/merger" body i n
	if [ -n "$GH_REPO" ]; then
		n=$(pr_open "$head" "$base")
		body='{"merge_method":"rebase"}'
		if [ "$how" != rebase ]; then body=$(printf '{"merge_method":"%s","commit_title":"%s %s","commit_message":"done on the remote"}' "$how" "$how" "$head"); fi
		for i in 1 2 3 4 5 6 7 8 9 10; do
			if api PUT "/pulls/$n/merge" "$body" > /dev/null 2>&1; then break; fi
			if [ "$i" = 10 ]; then echo "pull request $n would not merge" >&2; return 1; fi
			sleep 3
		done
		api DELETE "/git/refs/heads/$head" > /dev/null
		return
	fi
	merger; git -C "$m" switch -q "$base"
	case $how in
	squash) git -C "$m" merge -q --squash "origin/$head" > /dev/null; gat "@$AT +0000" -C "$m" commit -q -m "$how $head" -m "done on the remote" ;;
	merge) gat "@$AT +0000" -C "$m" merge -q --no-ff -m "$how $head" -m "done on the remote" "origin/$head" ;;
	rebase) git -C "$m" switch -q -c rebased "origin/$head"; GIT_COMMITTER_DATE="@$AT +0000" git -C "$m" rebase -q --force-rebase "$base"
		git -C "$m" switch -q "$base"; git -C "$m" merge -q --ff-only rebased ;;
	esac
	git -C "$m" push -q origin "$base" ":refs/heads/$head" 2>/dev/null
}
pr_update() {
	local head=$1 base=$2 m="$ROOT/merger" n old i
	if [ -n "$GH_REPO" ]; then
		n=$(pr_open "$head" "$base"); old=$(remote_tip "$head")
		for i in 1 2 3 4 5 6 7 8 9 10; do
			if api PUT "/pulls/$n/update-branch" '{}' > /dev/null 2>&1; then break; fi
			sleep 3
		done
		for i in $(seq 1 40); do
			if [ "$(remote_tip "$head")" != "$old" ]; then return; fi
			sleep 2
		done
		echo "pull request $n was not updated" >&2; return 1
	fi
	merger; git -C "$m" switch -q "$head"
	gat "@$AT +0000" -C "$m" merge -q --no-ff -m "Merge branch '$base' into $head" "origin/$base"
	git -C "$m" push -q origin "$head" 2>/dev/null
}
protect() {
	if [ -n "$GH_REPO" ]; then
		api PUT "/branches/$1/protection" '{"required_status_checks":null,"enforce_admins":true,"required_pull_request_reviews":{"required_approving_review_count":1},"restrictions":null}' > /dev/null
	else
		printf '#!/bin/sh\nwhile read o n r; do [ "$r" = refs/heads/%s ] && { echo "protected branch hook declined" >&2; exit 1; }; done; exit 0\n' "$1" > "$ROOT/remote.git/hooks/pre-receive"
		chmod +x "$ROOT/remote.git/hooks/pre-receive"
	fi
}
unprotect() { if [ -n "$GH_REPO" ]; then api DELETE "/branches/$1/protection" > /dev/null; else rm -f "$ROOT/remote.git/hooks/pre-receive"; fi; }
`

// compatSetup gives both runs the same start: a repository on $MAIN with one
// commit (a.txt = base) pushed to the remote and tracking it. gitdrop's run
// also gets `gitdrop setup` (the pre-push guard), as a gitdrop user would.
const compatSetup = `cd "$ROOT"
if [ -z "$REMOTE_URL" ]; then git init -q --bare remote.git; REMOTE="$ROOT/remote.git"; else REMOTE="$REMOTE_URL"; fi
git init -q -b "$MAIN" repo
cd repo
c a.txt base
gat 2026-12-20T09:00:00Z commit -qm base
git remote add origin "$REMOTE"
if [ -n "$REMOTE_URL" ]; then
	# The shared remote holds every case's refs; fetch only this run's own.
	git config remote.origin.fetch "+refs/heads/$PREFIX*:refs/remotes/origin/$PREFIX*"
	git config --add remote.origin.fetch "+refs/tags/$PREFIX*:refs/tags/$PREFIX*"
	git config remote.origin.tagOpt --no-tags
fi
git push -q -u origin "$MAIN" 2>/dev/null
if [ "$G" = gitdrop ]; then gitdrop setup > /dev/null; fi
`

var (
	hexRe = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	// Pull request numbers differ between the runs on GitHub.
	pullRe = regexp.MustCompile(`pull/[0-9]+/`)
)

// normalizer makes the two runs' text comparable: paths, the remote URL,
// the run's name prefix and commit IDs (which differ because dates do).
func normalizer(root, remote, prefix string) func(string) string {
	return func(s string) string {
		s = strings.ReplaceAll(s, root, "$ROOT")
		if remote != "" {
			s = strings.ReplaceAll(s, remote, "$REMOTE")
		}
		if prefix != "" {
			s = strings.ReplaceAll(s, prefix, "")
		}
		s = pullRe.ReplaceAllString(s, "pull/N/")
		return hexRe.ReplaceAllString(s, "<id>")
	}
}

type compatCommit struct {
	tree    string
	parents []string
	who     string
	msg     string
}

// compatState describes a run's end state in date-free lines. A commit is
// named by a hash of its tree, message, author, committer and parents' names,
// so the same history gets the same names in both runs. Names and object IDs
// that do not depend on dates start with a capital letter (C, T, B, W), so the
// normalizer, which hides the date-dependent commit IDs, leaves them alone.
func compatState(t *testing.T, env []string, root, prefix string, github bool) string {
	t.Helper()
	repo := filepath.Join(root, "repo")
	var lines []string
	if github {
		gitTry(env, repo, "fetch", "-q", "--no-tags", "origin",
			"+refs/heads/"+prefix+"*:refs/compat-remote/heads/*", "+refs/tags/"+prefix+"*:refs/compat-remote/tags/*")
	}
	commits := compatCommits(t, env, repo, root, prefix)
	canon := canonIDs(commits)
	lines = append(lines, refLines(t, env, repo, "", commits, canon, true)...)
	if github {
		lines = append(lines, refLines(t, env, repo, "remote ", commits, canon, false)...)
	} else {
		bare := filepath.Join(root, "remote.git")
		bc := compatCommits(t, env, bare, root, prefix)
		lines = append(lines, refLines(t, env, bare, "remote ", bc, canonIDs(bc), false)...)
	}
	return strings.Join(lines, "\n") + "\n"
}

func compatCommits(t *testing.T, env []string, dir, root, prefix string) map[string]compatCommit {
	t.Helper()
	out := gitMust(t, env, dir, "log", "--all", "--format=%H%x1f%T%x1f%P%x1f%an <%ae> / %cn <%ce>%x1f%B%x1e")
	commits := map[string]compatCommit{}
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) < 5 {
			continue
		}
		// Messages can name the run's own paths ("Merge branch 'main' of
		// <remote>") and, on GitHub, its prefixed branch names.
		msg := strings.ReplaceAll(f[4], root, "$ROOT")
		if prefix != "" {
			msg = strings.ReplaceAll(msg, prefix, "")
		}
		commits[f[0]] = compatCommit{tree: f[1], parents: strings.Fields(f[2]), who: f[3], msg: msg}
	}
	return commits
}

func canonIDs(commits map[string]compatCommit) map[string]string {
	ids := map[string]string{}
	var name func(h string) string
	name = func(h string) string {
		if id, ok := ids[h]; ok {
			return id
		}
		c, ok := commits[h]
		if !ok {
			return "?"
		}
		ps := make([]string, len(c.parents))
		for i, p := range c.parents {
			ps[i] = name(p)
		}
		sum := sha1.Sum([]byte(c.tree + "\x00" + strings.Join(ps, ",") + "\x00" + c.who + "\x00" + hexRe.ReplaceAllString(c.msg, "<id>")))
		ids[h] = "C" + hex.EncodeToString(sum[:])[:7]
		return ids[h]
	}
	for h := range commits {
		name(h)
	}
	return ids
}

// refLines lists refs, the commits they reach and, for a working repository
// (work), HEAD, upstream tracking, index, working tree, operations in
// progress and the stash. For "remote " lines of a real remote, the refs are
// the ones fetched into refs/compat-remote/.
func refLines(t *testing.T, env []string, dir, label string, commits map[string]compatCommit, canon map[string]string, work bool) []string {
	t.Helper()
	var refs, reach []string
	realRemote := label != "" && !strings.HasSuffix(dir, ".git")
	out := gitMust(t, env, dir, "for-each-ref", "--format=%(refname)%1f%(objectname)%1f%(objecttype)%1f%(*objectname)%1f%(contents:subject)")
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(l, "\x1f")
		if len(f) < 5 {
			continue
		}
		name := f[0]
		switch {
		case realRemote && !strings.HasPrefix(name, "refs/compat-remote/"):
			continue
		case realRemote:
			name = "refs/" + strings.TrimPrefix(name, "refs/compat-remote/")
		case strings.HasPrefix(name, "refs/gitdrop/") || strings.HasPrefix(name, "refs/compat-remote/"):
			continue
		}
		switch f[2] {
		case "commit":
			refs = append(refs, fmt.Sprintf("%sref %s = %s", label, name, canon[f[1]]))
			reach = append(reach, f[1])
		case "tag":
			refs = append(refs, fmt.Sprintf("%sref %s = tag %q -> %s", label, name, f[4], canon[f[3]]))
			reach = append(reach, f[3])
		default:
			refs = append(refs, fmt.Sprintf("%sref %s = %s", label, name, f[2]))
		}
	}
	lines := append([]string{}, refs...)
	if work {
		if head, ok := gitTry(env, dir, "symbolic-ref", "-q", "HEAD"); ok {
			lines = append(lines, "HEAD -> "+strings.TrimSpace(head))
		} else if id, ok := gitTry(env, dir, "rev-parse", "HEAD"); ok {
			lines = append(lines, "HEAD detached at "+canon[strings.TrimSpace(id)])
			reach = append(reach, strings.TrimSpace(id))
		}
	}
	// Every commit the refs reach, and copies that differ only in dates.
	if len(reach) > 0 {
		ids, _ := gitTry(env, dir, append([]string{"rev-list"}, reach...)...)
		var cl []string
		names := map[string]int{}
		for _, h := range strings.Fields(ids) {
			c := commits[h]
			ps := make([]string, len(c.parents))
			for i, p := range c.parents {
				ps[i] = canon[p]
			}
			subject, _, _ := strings.Cut(c.msg, "\n")
			cl = append(cl, fmt.Sprintf("%scommit %s <- [%s] tree T%.7s by %s: %s", label, canon[h], strings.Join(ps, " "), c.tree, c.who, subject))
			names[canon[h]]++
		}
		sort.Strings(cl)
		lines = append(lines, dedupe(cl)...)
		copies := 0
		for _, n := range names {
			copies += n - 1
		}
		if copies > 0 {
			lines = append(lines, fmt.Sprintf("%scommits that are date-only copies of another: %d", label, copies))
		}
	}
	if !work {
		return lines
	}
	track := gitMust(t, env, dir, "for-each-ref", "--format=%(refname:short)%1f%(upstream:short)%1f%(upstream:track)", "refs/heads")
	for _, l := range strings.Split(strings.TrimSpace(track), "\n") {
		f := strings.Split(l, "\x1f")
		if len(f) == 3 && f[1] != "" {
			lines = append(lines, fmt.Sprintf("track %s -> %s %s", f[0], f[1], f[2]))
		}
	}
	for _, l := range strings.Split(strings.TrimRight(gitMust(t, env, dir, "ls-files", "-s"), "\n"), "\n") {
		if l != "" {
			meta, path, _ := strings.Cut(l, "\t") // "<mode> <blob> <stage>", the path
			f := strings.Fields(meta)
			lines = append(lines, fmt.Sprintf("index %s B%s %s %s", f[0], f[1], f[2], path))
		}
	}
	for _, l := range strings.Split(strings.TrimRight(gitMust(t, env, dir, "status", "--porcelain=v1", "-uall"), "\n"), "\n") {
		if l != "" {
			lines = append(lines, "status "+l)
		}
	}
	idx := filepath.Join(t.TempDir(), "index")
	wenv := append(append([]string{}, env...), "GIT_INDEX_FILE="+idx)
	gitMust(t, wenv, dir, "add", "-A")
	lines = append(lines, "worktree W"+strings.TrimSpace(gitMust(t, wenv, dir, "write-tree")))
	for _, f := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "BISECT_LOG"} {
		p := strings.TrimSpace(gitMust(t, env, dir, "rev-parse", "--git-path", f))
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if _, err := os.Stat(p); err == nil {
			lines = append(lines, "in progress: "+f)
		}
	}
	for _, l := range strings.Split(strings.TrimRight(gitMust(t, env, dir, "stash", "list", "--format=%gs"), "\n"), "\n") {
		if l != "" {
			lines = append(lines, "stash "+l)
		}
	}
	return lines
}

func dedupe(sorted []string) []string {
	var out []string
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}
	return out
}

func gitMust(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	out, ok := gitTry(env, dir, args...)
	if !ok {
		t.Fatalf("git %s in %s: %s", strings.Join(args, " "), dir, out)
	}
	return out
}

func gitTry(env []string, dir string, args ...string) (string, bool) {
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return string(out) + string(ee.Stderr), false
		}
		return err.Error(), false
	}
	return string(out), true
}

// lineDiff lists the lines only one side has.
func lineDiff(a, b string) string {
	count := map[string]int{}
	for _, l := range strings.Split(a, "\n") {
		count[l]++
	}
	for _, l := range strings.Split(b, "\n") {
		count[l]--
	}
	var out []string
	for l, n := range count {
		for ; n > 0; n-- {
			out = append(out, "- "+l)
		}
		for ; n < 0; n++ {
			out = append(out, "+ "+l)
		}
	}
	if len(out) == 0 {
		return ""
	}
	sort.Slice(out, func(i, j int) bool { return out[i][2:] < out[j][2:] })
	return strings.Join(out, "\n") + "\n"
}

// codeNotes lists steps whose exit statuses differ while both succeed or
// both fail (a full difference already fails the transcript check).
func codeNotes(g, d []string) string {
	if len(g) != len(d) {
		return ""
	}
	var b strings.Builder
	for i := range g {
		if g[i] != d[i] {
			cmd, gc, _ := strings.Cut(g[i], " = ")
			_, dc, _ := strings.Cut(d[i], " = ")
			fmt.Fprintf(&b, "%s: git %s, gitdrop %s\n", cmd, gc, dc)
		}
	}
	return b.String()
}

// credentialEnv returns the caller's GIT_CONFIG_COUNT/KEY/VALUE variables:
// the credential helper for GITDROP_COMPAT_REMOTE.
func credentialEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_CONFIG_COUNT=") || strings.HasPrefix(kv, "GIT_CONFIG_KEY_") || strings.HasPrefix(kv, "GIT_CONFIG_VALUE_") {
			env = append(env, kv)
		}
	}
	return env
}

// compatPrefix names one side's branches and tags on a shared remote. The
// dot ends the case name: with a dash, "fetch" would also own the refs of
// "fetch-prune".
func compatPrefix(run, side, name string) string {
	return "gdc-" + run + "-" + side + "-" + name + "."
}

// TestCompatPrefixesDistinct: a case reads and fetches the remote's refs by
// its prefix, so no case's refs may fall under another case's prefix.
func TestCompatPrefixesDistinct(t *testing.T) {
	for _, a := range compatCases {
		for _, b := range compatCases {
			if a.name != b.name && strings.HasPrefix(compatPrefix("r", "d", b.name), compatPrefix("r", "d", a.name)) {
				t.Errorf("the refs of %s fall under the prefix of %s", b.name, a.name)
			}
		}
	}
}

// deleteCompatRefs removes the branches and tags a run made on a real remote.
// Like the runs, it ignores the user's own Git configuration, so only the
// credentials given for the test remote are ever offered to it.
func deleteCompatRefs(t *testing.T, remote, prefix string) {
	dir := t.TempDir()
	env := append([]string{"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}, credentialEnv()...)
	if out, ok := gitTry(env, dir, "init", "-q"); !ok {
		t.Logf("cleanup: %s", out)
		return
	}
	out, ok := gitTry(env, dir, "ls-remote", remote)
	if !ok {
		t.Logf("cleanup: %s", out)
		return
	}
	var refs []string
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && strings.Contains(f[1], "/"+prefix) && !strings.HasSuffix(f[1], "^{}") {
			refs = append(refs, f[1])
		}
	}
	for len(refs) > 0 {
		n := min(len(refs), 50)
		if out, ok := gitTry(env, dir, append([]string{"push", "-q", remote, "--delete"}, refs[:n]...)...); !ok {
			t.Logf("cleanup: %s", out)
		}
		refs = refs[n:]
	}
}
