package git

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/testutil"
)

func read(t *testing.T, dir, rev string) Commit {
	t.Helper()
	c, err := ReadCommit(context.Background(), NewRunner(), dir, rev)
	if err != nil {
		t.Fatalf("ReadCommit(%q): %v", rev, err)
	}
	return c
}

func TestReadCommitFields(t *testing.T) {
	r := testutil.NewRepo(t)
	first := r.CommitFile("a.txt", "a\n", "first commit")
	second := r.CommitFile("a.txt", "b\n", "second commit")

	c := read(t, r.Dir, "HEAD")
	if c.ID != second || len(c.Parents) != 1 || c.Parents[0] != first {
		t.Errorf("ids: %+v", c)
	}
	if c.Tree != r.Git("rev-parse", "HEAD^{tree}") {
		t.Errorf("Tree = %q", c.Tree)
	}
	if c.Author != (Identity{"Test Author", "author@example.com"}) ||
		c.Committer != (Identity{"Test Committer", "committer@example.com"}) {
		t.Errorf("identities: %+v", c)
	}
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if !c.AuthorDate.Equal(want) || !c.CommitterDate.Equal(want) {
		t.Errorf("dates: %v / %v", c.AuthorDate, c.CommitterDate)
	}
	if c.Subject != "second commit" {
		t.Errorf("Subject = %q", c.Subject)
	}
}

func TestRootCommitHasNoParents(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "root")
	if c := read(t, r.Dir, "HEAD"); len(c.Parents) != 0 {
		t.Errorf("Parents = %v", c.Parents)
	}
}

func TestMergeCommitHasMultipleParents(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "base")
	r.Git("checkout", "-q", "-b", "side")
	side := r.CommitFile("side.txt", "s\n", "side")
	r.Git("checkout", "-q", "main")
	main := r.CommitFile("main.txt", "m\n", "main")
	r.Git("merge", "-q", "--no-ff", "-m", "merge side", "side")

	c := read(t, r.Dir, "HEAD")
	if len(c.Parents) != 2 || c.Parents[0] != main || c.Parents[1] != side {
		t.Errorf("Parents = %v, want [%s %s]", c.Parents, main, side)
	}
	if c.Subject != "merge side" {
		t.Errorf("Subject = %q", c.Subject)
	}
}

func TestUnicodeIdentitiesAndSubject(t *testing.T) {
	r := testutil.NewRepo(t)
	t.Setenv("GIT_AUTHOR_NAME", "Zoë Müller 田中")
	t.Setenv("GIT_AUTHOR_EMAIL", "zoe+tag@exämple.org")
	t.Setenv("GIT_COMMITTER_NAME", "Ünï Çømmitter")
	r.CommitFile("a.txt", "a\n", "fix: handle ünïcode and emoji 🚀 — ok")

	c := read(t, r.Dir, "HEAD")
	if c.Author.Name != "Zoë Müller 田中" || c.Author.Email != "zoe+tag@exämple.org" ||
		c.Committer.Name != "Ünï Çømmitter" {
		t.Errorf("identities: %+v", c)
	}
	if c.Subject != "fix: handle ünïcode and emoji 🚀 — ok" {
		t.Errorf("Subject = %q", c.Subject)
	}
}

func TestUnusualWhitespaceDoesNotBreakParsing(t *testing.T) {
	r := testutil.NewRepo(t)
	t.Setenv("GIT_AUTHOR_NAME", "A  B\tC")
	r.Write("a.txt", "a\n")
	r.Git("add", "a.txt")
	r.Git("commit", "-q", "--cleanup=verbatim", "-m", "tab\there  and  spaces\n\nbody line one\nbody\twith tab\n\n\n")

	c := read(t, r.Dir, "HEAD")
	if c.Author.Name != "A  B\tC" {
		t.Errorf("Author.Name = %q", c.Author.Name)
	}
	if c.Subject != "tab\there  and  spaces" {
		t.Errorf("Subject = %q", c.Subject)
	}
	if len(c.Parents) != 0 || c.Tree == "" {
		t.Errorf("fields shifted: %+v", c)
	}
}

func TestEmptyMessage(t *testing.T) {
	r := testutil.NewRepo(t)
	r.Write("a.txt", "a\n")
	r.Git("add", "a.txt")
	r.Git("commit", "-q", "--allow-empty-message", "-m", "")
	if c := read(t, r.Dir, "HEAD"); c.Subject != "" || c.Tree == "" {
		t.Errorf("commit = %+v", c)
	}
}

func TestDatesKeepTheirOffsetsAndDiffer(t *testing.T) {
	r := testutil.NewRepo(t)
	t.Setenv("GIT_AUTHOR_DATE", "2026-03-04T05:06:07+05:30")
	t.Setenv("GIT_COMMITTER_DATE", "2026-12-25T23:59:58-08:00")
	r.CommitFile("a.txt", "a\n", "dated")

	c := read(t, r.Dir, "HEAD")
	if want := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("", 5*3600+30*60)); !c.AuthorDate.Equal(want) {
		t.Errorf("AuthorDate = %v, want %v", c.AuthorDate, want)
	}
	if _, off := c.AuthorDate.Zone(); off != 19800 {
		t.Errorf("author offset = %d, want 19800", off)
	}
	if want := time.Date(2026, 12, 25, 23, 59, 58, 0, time.FixedZone("", -8*3600)); !c.CommitterDate.Equal(want) {
		t.Errorf("CommitterDate = %v, want %v", c.CommitterDate, want)
	}
	if _, off := c.CommitterDate.Zone(); off != -8*3600 {
		t.Errorf("committer offset = %d", off)
	}
}

func TestRevisionsResolveByBranchTagAndCommitID(t *testing.T) {
	r := testutil.NewRepo(t)
	first := r.CommitFile("a.txt", "a\n", "first")
	r.Git("tag", "v1")
	r.CommitFile("a.txt", "b\n", "second")
	r.Git("branch", "side", first)

	for _, rev := range []string{first, first[:10], "v1", "side", "HEAD~1", "main~1"} {
		if c := read(t, r.Dir, rev); c.ID != first {
			t.Errorf("ReadCommit(%q).ID = %s, want %s", rev, c.ID, first)
		}
		id, err := ResolveCommit(context.Background(), NewRunner(), r.Dir, rev)
		if err != nil || id != first {
			t.Errorf("ResolveCommit(%q) = %q, %v", rev, id, err)
		}
	}
}

func TestUnknownRevisions(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	for _, rev := range []string{"no-such-branch", "deadbeef", "HEAD~5", "--all", "-n1", ""} {
		if _, err := ReadCommit(context.Background(), NewRunner(), r.Dir, rev); !errors.Is(err, ErrUnknownRevision) {
			t.Errorf("ReadCommit(%q) err = %v, want ErrUnknownRevision", rev, err)
		}
		if _, err := ResolveCommit(context.Background(), NewRunner(), r.Dir, rev); !errors.Is(err, ErrUnknownRevision) {
			t.Errorf("ResolveCommit(%q) err = %v, want ErrUnknownRevision", rev, err)
		}
	}
}

func TestRevisionOnEmptyRepository(t *testing.T) {
	r := testutil.NewRepo(t)
	if _, err := ReadCommit(context.Background(), NewRunner(), r.Dir, "HEAD"); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("err = %v, want ErrUnknownRevision", err)
	}
}

func TestParseRawDateRejectsMalformed(t *testing.T) {
	for _, s := range []string{"", "123", "abc +0000", "123 0000", "123 +00", "123 +0099", "123 +0000 extra"} {
		if _, err := parseRawDate(s); err == nil {
			t.Errorf("parseRawDate(%q) should fail", s)
		}
	}
}
