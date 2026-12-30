package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrNoUpstream is returned for a branch that has no upstream configured.
var ErrNoUpstream = errors.New("branch has no upstream")

// Upstream describes what a local branch tracks. Everything is read from the
// local repository; nothing here contacts the remote, so TrackingID can be
// stale or absent.
type Upstream struct {
	Remote      string // remote name, or "." for a local upstream branch
	RemoteRef   string // ref on the remote, e.g. refs/heads/main
	TrackingRef string // local remote-tracking ref, e.g. refs/remotes/origin/main
	TrackingID  string // commit the tracking ref points to; empty if it does not exist
}

// Remotes lists configured remote names. URLs are deliberately not returned:
// they can embed credentials.
func Remotes(ctx context.Context, runner *Runner, dir string) ([]string, error) {
	res, err := runner.Run(ctx, dir, "remote")
	if err != nil {
		return nil, err
	}
	return splitLines(res.Stdout), nil
}

// UpstreamOf returns the upstream of a local branch (a short name such as
// "main" or "feat/x"), or ErrNoUpstream.
func UpstreamOf(ctx context.Context, runner *Runner, dir, branch string) (Upstream, error) {
	const format = "%(refname)%00%(upstream)%00%(upstream:remotename)%00%(upstream:remoteref)"
	res, err := runner.Run(ctx, dir, "for-each-ref", "--format="+format, "refs/heads/"+branch)
	if err != nil {
		return Upstream{}, err
	}
	want := "refs/heads/" + branch
	for _, line := range splitLines(res.Stdout) {
		f := strings.Split(line, "\x00")
		if len(f) != 4 || f[0] != want {
			continue // for-each-ref matches by prefix; keep the exact branch only
		}
		if f[1] == "" {
			return Upstream{}, fmt.Errorf("%w: %s", ErrNoUpstream, branch)
		}
		up := Upstream{TrackingRef: f[1], Remote: f[2], RemoteRef: f[3]}
		id, err := ResolveCommit(ctx, runner, dir, up.TrackingRef)
		switch {
		case err == nil:
			up.TrackingID = id
		case errors.Is(err, ErrUnknownRevision): // configured but never fetched, or deleted
		default:
			return Upstream{}, err
		}
		return up, nil
	}
	return Upstream{}, fmt.Errorf("%w: %s", ErrNoUpstream, branch)
}

// TrackingRefs returns the local remote-tracking refs of one remote (all
// remotes when remote is empty) as full ref name to object ID, without
// fetching. It is empty if the remote has never been fetched. Symbolic refs
// such as refs/remotes/origin/HEAD are omitted.
func TrackingRefs(ctx context.Context, runner *Runner, dir, remote string) (map[string]string, error) {
	const format = "%(refname)%00%(objectname)%00%(symref)"
	prefix := "refs/remotes/"
	if remote != "" {
		prefix += remote + "/"
	}
	res, err := runner.Run(ctx, dir, "for-each-ref", "--format="+format, prefix)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range splitLines(res.Stdout) {
		f := strings.Split(line, "\x00")
		if len(f) != 3 || f[2] != "" {
			continue
		}
		refs[f[0]] = f[1]
	}
	return refs, nil
}

// FetchDests returns the local refs that remote's fetch refspecs
// (remote.<name>.fetch) map ref, a full ref name on the remote, to. Only for
// such a ref does git push update a remote-tracking ref: a clone made with
// --single-branch maps just its one branch. gitdrop reads
// refs/remotes/<remote>/<branch>; a ref fetched only elsewhere is one it
// never sees move. Negative refspecs (^<src>) are ignored: git push still
// updates the remote-tracking ref of a branch one excludes.
func FetchDests(ctx context.Context, runner *Runner, dir, remote, ref string) ([]string, error) {
	res, err := runner.Run(ctx, dir, "config", "--get-all", "remote."+remote+".fetch")
	if exitCode(err) == 1 {
		return nil, nil // no fetch refspecs
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, spec := range splitLines(res.Stdout) {
		src, dst, ok := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
		if !ok || dst == "" {
			continue // fetched into FETCH_HEAD only, or a negative refspec
		}
		prefix, suffix, glob := strings.Cut(src, "*")
		switch {
		case src == ref:
			out = append(out, dst)
		case glob && len(ref) >= len(prefix)+len(suffix) && strings.HasPrefix(ref, prefix) && strings.HasSuffix(ref, suffix):
			out = append(out, strings.Replace(dst, "*", ref[len(prefix):len(ref)-len(suffix)], 1))
		}
	}
	return out, nil
}

func splitLines(b []byte) []string {
	s := strings.TrimRight(string(b), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
