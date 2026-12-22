package git

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/testutil"
)

func TestNoRemotes(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	got, err := Remotes(context.Background(), NewRunner(), r.Dir)
	if err != nil || len(got) != 0 {
		t.Errorf("Remotes = %v, %v", got, err)
	}
	if _, err := UpstreamOf(context.Background(), NewRunner(), r.Dir, "main"); !errors.Is(err, ErrNoUpstream) {
		t.Errorf("err = %v, want ErrNoUpstream", err)
	}
	refs, err := TrackingRefs(context.Background(), NewRunner(), r.Dir, "origin")
	if err != nil || len(refs) != 0 {
		t.Errorf("TrackingRefs = %v, %v", refs, err)
	}
}

// withBareRemote returns a repository with commits pushed to a local bare "origin".
func withBareRemote(t *testing.T) (*testutil.Repo, string) {
	t.Helper()
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	bare := filepath.Join(t.TempDir(), "origin.git")
	r.Git("init", "-q", "--bare", "-b", "main", bare)
	r.Git("remote", "add", "origin", bare)
	r.Git("push", "-q", "-u", "origin", "main")
	return r, bare
}

func TestUpstreamAndTrackingRefs(t *testing.T) {
	r, _ := withBareRemote(t)
	pushed := r.Git("rev-parse", "HEAD")
	ctx, run := context.Background(), NewRunner()

	remotes, err := Remotes(ctx, run, r.Dir)
	if err != nil || len(remotes) != 1 || remotes[0] != "origin" {
		t.Errorf("Remotes = %v, %v", remotes, err)
	}

	up, err := UpstreamOf(ctx, run, r.Dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	want := Upstream{Remote: "origin", RemoteRef: "refs/heads/main", TrackingRef: "refs/remotes/origin/main", TrackingID: pushed}
	if up != want {
		t.Errorf("Upstream = %+v, want %+v", up, want)
	}

	refs, err := TrackingRefs(ctx, run, r.Dir, "origin")
	if err != nil || refs["refs/remotes/origin/main"] != pushed || len(refs) != 1 {
		t.Errorf("TrackingRefs = %v, %v", refs, err)
	}
}

func TestTrackingRefIsReportedAsKnownLocallyNotFetched(t *testing.T) {
	r, bare := withBareRemote(t)
	pushed := r.Git("rev-parse", "HEAD")

	// Advance the remote from a second clone. This repository has not fetched,
	// so its tracking ref must stay at the old commit: inspection never fetches.
	other := filepath.Join(t.TempDir(), "other")
	r.Git("clone", "-q", bare, other)
	o := testutil.NewRepoAtExisting(t, other)
	o.CommitFile("b.txt", "b\n", "advance remote")
	o.Git("push", "-q", "origin", "main")

	up, err := UpstreamOf(context.Background(), NewRunner(), r.Dir, "main")
	if err != nil || up.TrackingID != pushed {
		t.Errorf("TrackingID = %q (%v), want stale %q", up.TrackingID, err, pushed)
	}
}

func TestUpstreamWithMissingTrackingRef(t *testing.T) {
	r, _ := withBareRemote(t)
	r.Git("update-ref", "-d", "refs/remotes/origin/main")

	up, err := UpstreamOf(context.Background(), NewRunner(), r.Dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if up.Remote != "origin" || up.TrackingRef != "refs/remotes/origin/main" || up.TrackingID != "" {
		t.Errorf("Upstream = %+v, want configured upstream with no TrackingID", up)
	}
	refs, err := TrackingRefs(context.Background(), NewRunner(), r.Dir, "origin")
	if err != nil || len(refs) != 0 {
		t.Errorf("TrackingRefs = %v, %v", refs, err)
	}
}

func TestBranchWithoutUpstreamNextToOneWithUpstream(t *testing.T) {
	r, _ := withBareRemote(t)
	r.Git("branch", "main-extra") // shares the "main" prefix but tracks nothing
	r.Git("branch", "feat/x")

	for _, b := range []string{"main-extra", "feat/x", "feat", "missing"} {
		if _, err := UpstreamOf(context.Background(), NewRunner(), r.Dir, b); !errors.Is(err, ErrNoUpstream) {
			t.Errorf("UpstreamOf(%q) err = %v, want ErrNoUpstream", b, err)
		}
	}
}

func TestSlashedBranchUpstream(t *testing.T) {
	r, _ := withBareRemote(t)
	r.Git("checkout", "-q", "-b", "feat/algo")
	r.Git("push", "-q", "-u", "origin", "feat/algo")
	up, err := UpstreamOf(context.Background(), NewRunner(), r.Dir, "feat/algo")
	if err != nil || up.TrackingRef != "refs/remotes/origin/feat/algo" || up.RemoteRef != "refs/heads/feat/algo" {
		t.Errorf("Upstream = %+v, %v", up, err)
	}
}

func TestSymbolicTrackingRefsAreOmitted(t *testing.T) {
	r, _ := withBareRemote(t)
	r.Git("remote", "set-head", "origin", "main")
	refs, err := TrackingRefs(context.Background(), NewRunner(), r.Dir, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := refs["refs/remotes/origin/HEAD"]; ok || len(refs) != 1 {
		t.Errorf("TrackingRefs = %v", refs)
	}
}

func TestInspectionMakesNoNetworkCalls(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	// An unreachable remote would hang or fail if any call tried to contact it.
	r.Git("remote", "add", "origin", "https://unreachable.invalid/repo.git")
	r.Git("config", "branch.main.remote", "origin")
	r.Git("config", "branch.main.merge", "refs/heads/main")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	run := NewRunner()
	if _, err := Remotes(ctx, run, r.Dir); err != nil {
		t.Errorf("Remotes: %v", err)
	}
	up, err := UpstreamOf(ctx, run, r.Dir, "main")
	if err != nil || up.TrackingID != "" {
		t.Errorf("UpstreamOf = %+v, %v", up, err)
	}
	if _, err := TrackingRefs(ctx, run, r.Dir, "origin"); err != nil {
		t.Errorf("TrackingRefs: %v", err)
	}
}
