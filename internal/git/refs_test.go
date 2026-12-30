package git

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/testutil"
)

var bg = context.Background()

func TestFormatDate(t *testing.T) {
	utc := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if got := FormatDate(utc); got != "@1797933600 +0000" {
		t.Errorf("FormatDate(UTC) = %q", got)
	}
	ist := utc.In(time.FixedZone("IST", 5*3600+1800))
	if got := FormatDate(ist); got != "@1797933600 +0530" {
		t.Errorf("FormatDate(IST) = %q", got)
	}
	west := utc.In(time.FixedZone("", -(3*3600 + 30*60)))
	if got := FormatDate(west); got != "@1797933600 -0330" {
		t.Errorf("FormatDate(-0330) = %q", got)
	}
}

func TestDateEnvStampsBothDates(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	when := time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC)
	r.Write("b.txt", "b\n")
	r.Git("add", "b.txt")
	if _, err := NewRunner().RunEnv(bg, r.Dir, DateEnv(when), "commit", "-q", "-m", "dated"); err != nil {
		t.Fatal(err)
	}
	c, err := ReadCommit(bg, NewRunner(), r.Dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !c.AuthorDate.Equal(when) || !c.CommitterDate.Equal(when) || !c.Latest().Equal(when) {
		t.Errorf("dates = %v / %v", c.AuthorDate, c.CommitterDate)
	}
}

func TestLogOrderAndFields(t *testing.T) {
	r := testutil.NewRepo(t)
	first := r.CommitFile("a.txt", "a\n", "first")
	second := r.CommitFile("b.txt", "b\n", "second\n\nbody")
	got, err := Log(bg, NewRunner(), r.Dir, "--topo-order", "--reverse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != first || got[1].ID != second {
		t.Fatalf("Log = %+v", got)
	}
	if got[1].Subject != "second" || got[1].MappedEmail != "author@example.com" || got[1].Parents[0] != first {
		t.Errorf("fields = %+v", got[1])
	}
	empty, err := Log(bg, NewRunner(), r.Dir, "HEAD", "--not", "HEAD")
	if err != nil || len(empty) != 0 {
		t.Errorf("empty range = %v, %v", empty, err)
	}
	msg, err := RawMessage(bg, NewRunner(), r.Dir, second)
	if err != nil || msg != "second\n\nbody\n" {
		t.Errorf("RawMessage = %q, %v", msg, err)
	}
}

func TestMailmapAppliesToMappedEmail(t *testing.T) {
	r := testutil.NewRepo(t)
	r.Write(".mailmap", "Test Author <canonical@example.com> <author@example.com>\nTest Committer <canonical-committer@example.com> <committer@example.com>\n")
	r.Git("add", ".mailmap")
	r.Git("commit", "-q", "-m", "mailmap")
	got, err := Log(bg, NewRunner(), r.Dir, "-1")
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Author.Email != "author@example.com" || got[0].MappedEmail != "canonical@example.com" {
		t.Errorf("emails = %q / %q", got[0].Author.Email, got[0].MappedEmail)
	}
	if got[0].Committer.Email != "committer@example.com" || got[0].MappedCommitterEmail != "canonical-committer@example.com" {
		t.Errorf("committer emails = %q / %q", got[0].Committer.Email, got[0].MappedCommitterEmail)
	}
}

func TestConfigHelpers(t *testing.T) {
	r := testutil.NewRepo(t)
	run := NewRunner()
	if _, ok, err := ConfigGet(bg, run, r.Dir, "gitdrop.id"); ok || err != nil {
		t.Fatalf("unset key: ok=%v err=%v", ok, err)
	}
	if err := ConfigSetLocal(bg, run, r.Dir, "gitdrop.id", "abc"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := ConfigGet(bg, run, r.Dir, "gitdrop.id"); v != "abc" || !ok || err != nil {
		t.Errorf("ConfigGet = %q %v %v", v, ok, err)
	}
	r.Git("config", "alias.ci", "commit -v")
	m, err := ConfigMatching(bg, run, r.Dir, `^alias\.`)
	if err != nil || m["alias.ci"] != "commit -v" {
		t.Errorf("ConfigMatching = %v, %v", m, err)
	}
	if none, err := ConfigMatching(bg, run, r.Dir, `^nothing\.`); err != nil || len(none) != 0 {
		t.Errorf("no match = %v, %v", none, err)
	}
	if err := ConfigUnsetLocal(bg, run, r.Dir, "gitdrop.id"); err != nil {
		t.Fatal(err)
	}
	if err := ConfigUnsetLocal(bg, run, r.Dir, "gitdrop.id"); err != nil {
		t.Errorf("unsetting a missing key: %v", err)
	}
}

func TestAuthorIdentity(t *testing.T) {
	r := testutil.NewRepo(t)
	id, err := AuthorIdentity(bg, NewRunner(), r.Dir)
	if err != nil || id != (Identity{Name: "Test Author", Email: "author@example.com"}) {
		t.Errorf("AuthorIdentity = %+v, %v", id, err)
	}
}

func TestBranchesAndContainment(t *testing.T) {
	r, _ := withBareRemote(t)
	pushed := r.Git("rev-parse", "HEAD")
	local := r.CommitFile("b.txt", "b\n", "local only")
	r.Git("branch", "side")

	got, err := Branches(bg, NewRunner(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []Branch{
		{Name: "main", Tip: local, TrackingRef: "refs/remotes/origin/main", Remote: "origin", RemoteRef: "refs/heads/main", TrackingID: pushed, PushRemote: "origin"},
		{Name: "side", Tip: local},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Branches =\n%+v\nwant\n%+v", got, want)
	}
	// remote.pushDefault sends every branch's pushes there, as git push does.
	r.Git("config", "remote.pushDefault", "origin")
	if got, err := Branches(bg, NewRunner(), r.Dir); err != nil || got[1].PushRemote != "origin" {
		t.Errorf("with remote.pushDefault, side pushes to %q (%v), want origin", got[1].PushRemote, err)
	}

	// A tag with a branch's name makes %(refname:short) say heads/side;
	// the branch is still side.
	r.Git("tag", "side")
	if got, err := Branches(bg, NewRunner(), r.Dir); err != nil || got[1].Name != "side" {
		t.Errorf("with a tag named side, the branch is named %q (%v), want side", got[1].Name, err)
	}

	if ok, err := IsAncestor(bg, NewRunner(), r.Dir, pushed, local); !ok || err != nil {
		t.Errorf("IsAncestor(pushed, local) = %v, %v", ok, err)
	}
	if ok, err := IsAncestor(bg, NewRunner(), r.Dir, local, pushed); ok || err != nil {
		t.Errorf("IsAncestor(local, pushed) = %v, %v", ok, err)
	}
	if refs, err := RefsContaining(bg, NewRunner(), r.Dir, pushed, "refs/remotes/"); err != nil || len(refs) != 1 {
		t.Errorf("pushed commit on remotes: %v, %v", refs, err)
	}
	if refs, err := RefsContaining(bg, NewRunner(), r.Dir, local, "refs/remotes/"); err != nil || len(refs) != 0 {
		t.Errorf("local commit on remotes: %v, %v", refs, err)
	}
}

func TestMergeTreeCommitTree(t *testing.T) {
	r := testutil.NewRepo(t)
	run := NewRunner()
	base := r.CommitFile("a.txt", "a\n", "base")
	r.Git("switch", "-q", "-c", "feature")
	feature := r.CommitFile("f.txt", "f\n", "feature work")
	r.Git("switch", "-q", "main")
	mainTip := r.CommitFile("m.txt", "m\n", "main work")

	res, err := MergeTree(bg, run, r.Dir, "", mainTip, feature)
	if err != nil || !res.Clean || len(res.Conflicts) != 0 || res.Tree == "" {
		t.Fatalf("clean merge = %+v, %v", res, err)
	}
	when := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	merge, err := CommitTree(bg, run, r.Dir, res.Tree, []string{mainTip, feature}, "Merge feature", DateEnv(when))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := ReadCommit(bg, run, r.Dir, merge)
	if len(c.Parents) != 2 || !c.AuthorDate.Equal(when) || c.Subject != "Merge feature" {
		t.Errorf("merge commit = %+v", c)
	}

	// A conflicting merge reports its paths and is not clean.
	r.Git("switch", "-q", "-c", "left", base)
	left := r.CommitFile("a.txt", "left\n", "left")
	r.Git("switch", "-q", "-c", "right", base)
	right := r.CommitFile("a.txt", "right\n", "right")
	res, err = MergeTree(bg, run, r.Dir, "", left, right)
	if err != nil || res.Clean || !reflect.DeepEqual(res.Conflicts, []string{"a.txt"}) {
		t.Errorf("conflict = %+v, %v", res, err)
	}
	// An explicit merge base replays one commit onto another tip.
	res, err = MergeTree(bg, run, r.Dir, base, mainTip, right)
	if err != nil || !res.Clean {
		t.Errorf("replay = %+v, %v", res, err)
	}
}

func TestWorktreesAndDefaultBranch(t *testing.T) {
	r, _ := withBareRemote(t)
	run := NewRunner()
	linked := filepath.Join(t.TempDir(), "linked")
	r.Git("worktree", "add", "-q", "-b", "wt", linked)
	got, err := Worktrees(bg, run, r.Dir)
	if err != nil || len(got) != 2 {
		t.Fatalf("Worktrees = %+v, %v", got, err)
	}
	if got[0].Path != r.Dir || got[0].Branch != "main" || got[1].Branch != "wt" || !strings.HasSuffix(got[1].Path, "linked") {
		t.Errorf("Worktrees = %+v", got)
	}
	if got := DefaultBranch(bg, run, r.Dir, "origin", "x"); got != "main" {
		t.Errorf("DefaultBranch = %q", got)
	}
	r.Git("remote", "set-head", "origin", "main")
	if got := DefaultBranch(bg, run, r.Dir, "origin", "x"); got != "main" {
		t.Errorf("DefaultBranch via origin/HEAD = %q", got)
	}
	r.Git("branch", "-m", "main", "trunk")
	r.Git("remote", "set-head", "origin", "-d")
	if got := DefaultBranch(bg, run, r.Dir, "", "fallback"); got != "fallback" {
		t.Errorf("DefaultBranch without candidates = %q", got)
	}
}

// FetchDests says where a remote branch is fetched to; gitdrop needs
// refs/remotes/<remote>/<branch> among them.
func TestFetchDests(t *testing.T) {
	r, _ := withBareRemote(t)
	cases := []struct {
		specs []string
		ref   string
		want  []string
	}{
		{[]string{"+refs/heads/*:refs/remotes/origin/*"}, "refs/heads/main", []string{"refs/remotes/origin/main"}},
		{[]string{"+refs/heads/main:refs/remotes/origin/main"}, "refs/heads/feat", nil},
		{[]string{"+refs/heads/*:refs/remotes/myorigin/*"}, "refs/heads/main", []string{"refs/remotes/myorigin/main"}},
		{[]string{"+refs/heads/main:refs/remotes/origin/other"}, "refs/heads/main", []string{"refs/remotes/origin/other"}},
		{[]string{"+refs/heads/feat/*:refs/remotes/origin/feat/*"}, "refs/heads/feat/x", []string{"refs/remotes/origin/feat/x"}},
		{[]string{"refs/heads/main"}, "refs/heads/main", nil}, // FETCH_HEAD only
	}
	for _, tc := range cases {
		r.Git("config", "--unset-all", "remote.origin.fetch")
		for _, sp := range tc.specs {
			r.Git("config", "--add", "remote.origin.fetch", sp)
		}
		if got, err := FetchDests(bg, NewRunner(), r.Dir, "origin", tc.ref); !reflect.DeepEqual(got, tc.want) || err != nil {
			t.Errorf("FetchDests(%v, %s) = %v, %v; want %v", tc.specs, tc.ref, got, err, tc.want)
		}
	}
}
