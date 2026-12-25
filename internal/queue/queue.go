// Package queue keeps each repository's first-in, first-out record of local
// commits and reconciles it with the repository.
//
// Git is the source of truth. The stored queue (state.Queue) adds what Git
// cannot hold: the order commits were made, why each got its time, force
// marks, links to local pull requests, and when each reached the remote. On
// every run Sync re-derives the picture from Git: commits made with plain git
// are adopted, amended or rebased commits are followed to their new IDs by
// their key, pushed commits are marked pushed, and commits that left every
// branch are marked dropped. Nothing here changes the repository.
//
// A branch's outgoing commits form its lane. A lane drains oldest first: a
// commit may leave once its time has come and every earlier commit in the
// lane may leave too.
package queue

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/state"
)

const (
	// maxLane bounds how many outgoing commits are read per branch.
	maxLane = 1000
	// maxLaneNoRemote bounds the lane of a branch with no remote to drain
	// into; its "outgoing" commits would otherwise be its whole history.
	maxLaneNoRemote = 50
	// keepFinished is how many pushed, dropped or canceled entries are kept
	// as history; older ones are pruned.
	keepFinished = 1000
)

// Alive reports whether a process exists. It is a variable so tests can
// simulate a crashed process.
var Alive = func(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Repo is the repository a queue belongs to.
type Repo struct {
	Runner *git.Runner
	Dir    string // any directory in the working tree
	ID     string // gitdrop.id
	// ReservationAlive reports whether a reservation's owner is still at
	// work. Nil judges by its process ID.
	ReservationAlive func(state.Entry) bool
	// Location is the configured time zone; nil means UTC. Counted commits
	// fall on the date their own offset shows; reservations and commits only
	// the queue remembers fall on the date they show in Location.
	Location *time.Location
}

func (r Repo) loc() *time.Location {
	if r.Location == nil {
		return time.UTC
	}
	return r.Location
}

func (r Repo) reservationAlive(e state.Entry) bool {
	if r.ReservationAlive != nil {
		return r.ReservationAlive(e)
	}
	return Alive(e.PID)
}

// Lane is one branch's outgoing commits.
type Lane struct {
	Branch    git.Branch
	Remote    string // remote the lane drains into; empty when there is none
	RemoteRef string // destination on the remote, e.g. refs/heads/main
	Commits   []LaneCommit
	Truncated bool // older outgoing commits exist but were not read
	// Gone is set when the branch's upstream is configured but its remote
	// branch is gone: deleted there (a merged pull request) and pruned here.
	Gone bool
	// Base is the remote branch's tip, as last fetched; empty for a branch
	// the remote does not have. A push must keep it (a fast-forward), so
	// only lane commits that contain it may be pushed.
	Base   string
	onBase map[string]bool
}

// pushable reports whether pushing id would fast-forward the remote branch.
func (l Lane) pushable(id string) bool { return l.Base == "" || l.onBase[id] }

// Diverged reports whether the remote branch has commits the local branch
// does not: nothing can be pushed until they are merged or rebased in.
func (l Lane) Diverged() bool { return l.Base != "" && len(l.Commits) > 0 && !l.onBase[l.Branch.Tip] }

// LaneCommit is one outgoing commit with what the queue knows about it.
type LaneCommit struct {
	git.Commit
	Seq    int64 // queue sequence number; 0 if the commit is not in the queue
	Kind   state.EntryKind
	Reason string
	Forced bool
	PR     int
	Due    bool // its time has come
	Ready  bool // due, and every earlier commit in the lane is ready

	eligible bool // due, with every lane parent eligible (fast-forward or not)
}

// Snapshot is a repository's lanes at one moment.
type Snapshot struct {
	Now   time.Time
	Lanes []Lane
}

// Lane returns the lane of branch, if it has one.
func (s Snapshot) Lane(branch string) (Lane, bool) {
	for _, l := range s.Lanes {
		if l.Branch.Name == branch {
			return l, true
		}
	}
	return Lane{}, false
}

// KeyOf returns the key that identifies c across rewrites.
func KeyOf(c git.Commit) state.Key {
	return state.Key{Email: strings.ToLower(c.MappedEmail), AuthorUnix: c.AuthorDate.Unix(), Subject: c.Subject}
}

// DefaultRemote is the remote new branches drain into: "origin" if it
// exists, else the only remote, else "".
func DefaultRemote(remotes []string) string {
	for _, r := range remotes {
		if r == "origin" {
			return r
		}
	}
	if len(remotes) == 1 {
		return remotes[0]
	}
	return ""
}

// Sync reconciles q with the repository (changing q in place) and returns the
// lanes. Callers hold the state lock and save q afterwards.
func Sync(ctx context.Context, r Repo, q *state.Queue, now time.Time) (Snapshot, error) {
	branches, err := git.Branches(ctx, r.Runner, r.Dir)
	if err != nil {
		return Snapshot{}, err
	}
	remotes, err := git.Remotes(ctx, r.Runner, r.Dir)
	if err != nil {
		return Snapshot{}, err
	}
	def := DefaultRemote(remotes)
	tracking, err := git.TrackingRefs(ctx, r.Runner, r.Dir, "")
	if err != nil {
		return Snapshot{}, err
	}

	snap := Snapshot{Now: now}
	outgoing := map[string]git.Commit{}
	for _, b := range branches {
		lane := Lane{Branch: b, Remote: b.Remote, RemoteRef: b.RemoteRef}
		if p := b.PushRemote; p != b.Remote && p != "" && p != "." {
			// git push sends the branch elsewhere (a fork), under its own
			// name. A push remote that is not a configured remote (a typo,
			// a URL) has no tracking refs to measure against: no remote.
			lane.Remote, lane.RemoteRef = "", ""
			if slices.Contains(remotes, p) {
				lane.Remote = p
			}
		} else if lane.Remote == "" || lane.Remote == "." {
			lane.Remote, lane.RemoteRef = def, ""
		}
		if lane.Remote != "" && lane.RemoteRef == "" {
			lane.RemoteRef = "refs/heads/" + b.Name
		}
		lane.Gone = lane.Remote == b.Remote && b.TrackingRef != "" && b.TrackingID == ""
		limit := maxLane
		args := []string{"--topo-order", "--reverse"}
		if lane.Remote == "" {
			limit = maxLaneNoRemote
		}
		args = append(args, "--max-count="+strconv.Itoa(limit+1), b.Tip)
		if lane.Remote != "" {
			// What the remote has of the branch is behind the merge bases of
			// the tip and the remote's branches. Git cuts its walk of `tip
			// --not --remotes=<remote>` short when commit dates run
			// backwards, as they do around scheduled commits, and then lists
			// commits the remote already has; merge-base walks until it is
			// sure.
			var refs []string
			for ref, id := range tracking {
				if strings.HasPrefix(ref, "refs/remotes/"+lane.Remote+"/") && !slices.Contains(refs, id) {
					refs = append(refs, id)
				}
			}
			if slices.Contains(refs, b.Tip) {
				// The remote has the tip, so nothing is outgoing; skip the
				// walks, which cost seconds across many branches of a big
				// repository.
				snap.Lanes = append(snap.Lanes, lane)
				continue
			}
			if len(refs) > 0 {
				slices.Sort(refs)
				bases, err := git.MergeBases(ctx, r.Runner, r.Dir, b.Tip, refs...)
				if err != nil {
					return Snapshot{}, err
				}
				args = append(append(args, "--not"), bases...)
			}
		}
		commits, err := git.Log(ctx, r.Runner, r.Dir, args...)
		if err != nil {
			return Snapshot{}, err
		}
		if len(commits) > limit {
			commits, lane.Truncated = commits[1:], true
		}
		for _, c := range commits {
			outgoing[c.ID] = c
			lane.Commits = append(lane.Commits, LaneCommit{Commit: c})
		}
		if lane.Remote != "" && len(lane.Commits) > 0 {
			ref := b.TrackingRef
			if ref == "" || b.Remote != lane.Remote {
				ref = "refs/remotes/" + lane.Remote + "/" + strings.TrimPrefix(lane.RemoteRef, "refs/heads/")
			}
			if lane.Base = tracking[ref]; lane.Base != "" {
				// The lane commits that contain the remote tip: descendants
				// of it, on the way to the branch tip.
				res, err := r.Runner.Run(ctx, r.Dir, "rev-list", "--ancestry-path", lane.Base+".."+b.Tip)
				if err != nil {
					return Snapshot{}, err
				}
				lane.onBase = map[string]bool{}
				for _, id := range strings.Fields(string(res.Stdout)) {
					lane.onBase[id] = true
				}
			}
		}
		snap.Lanes = append(snap.Lanes, lane)
	}

	claimed, err := reconcile(ctx, r, q, outgoing, now)
	if err != nil {
		return Snapshot{}, err
	}
	adopt(q, snap.Lanes, claimed, now)
	prune(q)
	annotate(q, snap.Lanes, now)
	return snap, nil
}

// reconcile updates the stored entries from the outgoing commits and returns
// which outgoing commit each live entry now stands for.
func reconcile(ctx context.Context, r Repo, q *state.Queue, outgoing map[string]git.Commit, now time.Time) (map[string]bool, error) {
	claimed := map[string]bool{}
	byKey := map[state.Key][]string{}
	for id, c := range outgoing {
		byKey[KeyOf(c)] = append(byKey[KeyOf(c)], id)
	}
	// First pass: entries whose commit is still outgoing under the same ID.
	for i := range q.Entries {
		e := &q.Entries[i]
		if e.State == state.EntryQueued {
			if c, ok := outgoing[e.CommitID]; ok && !claimed[e.CommitID] {
				claimed[e.CommitID] = true
				refresh(e, c, now)
			}
		}
	}
	for i := range q.Entries {
		e := &q.Entries[i]
		switch e.State {
		case state.EntryReserved:
			if r.reservationAlive(*e) {
				continue
			}
			// The process that reserved the slot is gone. Its commit, if it
			// was made, carries the reserved second as its author time.
			if id := findReserved(outgoing, claimed, e.Key); id != "" {
				claimed[id] = true
				e.State, e.PID = state.EntryQueued, 0
				refresh(e, outgoing[id], now)
				continue
			}
			e.State, e.PID, e.UpdatedAt = state.EntryCanceled, 0, now
		case state.EntryQueued:
			if claimed[e.CommitID] {
				if c, ok := outgoing[e.CommitID]; ok && KeyOf(c) == e.Key {
					continue // matched in the first pass
				}
			}
			// Rewritten (amend, rebase, cherry-pick): same key, new ID.
			if id := unclaimed(byKey[e.Key], claimed); id != "" {
				claimed[id] = true
				refresh(e, outgoing[id], now)
				continue
			}
			pushed, err := onRemote(ctx, r, e.CommitID)
			if err != nil {
				return nil, err
			}
			if pushed {
				t := now
				e.State, e.PushedAt, e.UpdatedAt = state.EntryPushed, &t, now
			} else {
				e.State, e.UpdatedAt = state.EntryDropped, now
			}
		}
	}
	return claimed, nil
}

func refresh(e *state.Entry, c git.Commit, now time.Time) {
	merge := len(c.Parents) > 1
	if e.CommitID == c.ID && e.Key == KeyOf(c) && e.ScheduledAt.Equal(c.Latest().UTC()) && e.Merge == merge {
		return
	}
	e.CommitID, e.Key, e.ScheduledAt, e.Merge, e.UpdatedAt = c.ID, KeyOf(c), c.Latest().UTC(), merge, now
}

func findReserved(outgoing map[string]git.Commit, claimed map[string]bool, k state.Key) string {
	for id, c := range outgoing {
		if !claimed[id] && strings.EqualFold(c.MappedEmail, k.Email) && c.AuthorDate.Unix() == k.AuthorUnix {
			return id
		}
	}
	return ""
}

func unclaimed(ids []string, claimed map[string]bool) string {
	for _, id := range ids {
		if !claimed[id] {
			return id
		}
	}
	return ""
}

// onRemote reports whether a remote-tracking ref contains commit. A commit
// that no longer exists (garbage collected) is not on a remote.
func onRemote(ctx context.Context, r Repo, commit string) (bool, error) {
	if commit == "" {
		return false, nil
	}
	refs, err := git.RefsContaining(ctx, r.Runner, r.Dir, commit, "refs/remotes/")
	if err != nil {
		var ce *git.CommandError
		if errors.As(err, &ce) {
			return false, nil // unknown object
		}
		return false, err
	}
	return len(refs) > 0, nil
}

// adopt appends an entry for every outgoing commit no entry stands for, in
// lane order (oldest first). Lanes without a remote are not adopted: their
// "outgoing" commits are just recent history.
func adopt(q *state.Queue, lanes []Lane, claimed map[string]bool, now time.Time) {
	for _, l := range lanes {
		if l.Remote == "" {
			continue
		}
		for _, c := range l.Commits {
			if claimed[c.ID] {
				continue
			}
			claimed[c.ID] = true
			kind := state.KindAdopted
			if len(c.Parents) > 1 {
				kind = state.KindMerge
			}
			q.Append(state.Entry{
				Kind: kind, State: state.EntryQueued, Branch: l.Branch.Name,
				CommitID: c.ID, Key: KeyOf(c.Commit), ScheduledAt: c.Latest().UTC(), Merge: len(c.Parents) > 1,
				Reason: "made outside gitdrop", CreatedAt: now, UpdatedAt: now,
			})
		}
	}
}

// prune drops the oldest finished entries beyond keepFinished.
func prune(q *state.Queue) {
	finished := 0
	for _, e := range q.Entries {
		if finishedState(e.State) {
			finished++
		}
	}
	excess := finished - keepFinished
	if excess <= 0 {
		return
	}
	kept := q.Entries[:0]
	for _, e := range q.Entries {
		if excess > 0 && finishedState(e.State) {
			excess--
			continue
		}
		kept = append(kept, e)
	}
	q.Entries = kept
}

func finishedState(s state.EntryState) bool {
	return s == state.EntryPushed || s == state.EntryDropped || s == state.EntryCanceled
}

// annotate fills in each lane commit's queue data and readiness.
func annotate(q *state.Queue, lanes []Lane, now time.Time) {
	byID := map[string]*state.Entry{}
	for i := range q.Entries {
		e := &q.Entries[i]
		if e.State == state.EntryQueued {
			byID[e.CommitID] = e
		}
	}
	for li := range lanes {
		l := &lanes[li]
		// eligible: due, with every parent in the lane eligible. Lanes are in
		// topological order, so parents come first.
		eligible := map[string]bool{}
		inLane := map[string]bool{}
		for _, c := range l.Commits {
			inLane[c.ID] = true
		}
		for ci := range l.Commits {
			c := &l.Commits[ci]
			if e := byID[c.ID]; e != nil {
				c.Seq, c.Kind, c.Reason, c.Forced, c.PR = e.Seq, e.Kind, e.Reason, e.Forced, e.PR
			}
			c.Due = !c.Latest().After(now)
			ok := c.Due
			for _, p := range c.Parents {
				if inLane[p] && !eligible[p] {
					ok = false
				}
			}
			eligible[c.ID] = ok
			c.eligible = ok
		}
		// Ready: what pushing sends now. The branch only ever moves along
		// its own (first-parent) history, so that is the newest eligible
		// commit on the tip's first-parent chain, with its history, that
		// fast-forwards the remote branch.
		chain := l.firstParentChain()
		sendable := map[string]bool{}
		for _, id := range chain {
			if eligible[id] && l.pushable(id) {
				sendable = l.ancestry(id)
				break
			}
		}
		for ci := range l.Commits {
			l.Commits[ci].Ready = sendable[l.Commits[ci].ID]
		}
	}
}

// firstParentChain returns the lane commits on the tip's first-parent chain,
// newest first.
func (l Lane) firstParentChain() []string {
	byID := l.byID()
	var chain []string
	for cur, ok := byID[l.Branch.Tip]; ok; {
		chain = append(chain, cur.ID)
		if len(cur.Parents) == 0 {
			break
		}
		cur, ok = byID[cur.Parents[0]]
	}
	return chain
}

func (l Lane) byID() map[string]LaneCommit {
	m := make(map[string]LaneCommit, len(l.Commits))
	for _, c := range l.Commits {
		m[c.ID] = c
	}
	return m
}

// ancestry returns id and its ancestors within the lane.
func (l Lane) ancestry(id string) map[string]bool {
	byID := l.byID()
	seen := map[string]bool{}
	stack := []string{id}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		c, ok := byID[cur]
		if !ok || seen[cur] {
			continue
		}
		seen[cur] = true
		stack = append(stack, c.Parents...)
	}
	return seen
}

// PushTarget returns the newest commit of the lane that may leave now, with
// the number of lane commits pushing it would send: the newest ready commit on
// the tip's first-parent chain.
func (l Lane) PushTarget() (id string, count int) {
	byID := l.byID()
	for _, id := range l.firstParentChain() {
		if byID[id].Ready {
			return id, countAncestors(byID, id)
		}
	}
	return "", 0
}

// Overwriting returns the lane as seen by a push that may overwrite the
// remote branch (--force-with-lease, after an amend or rebase): the remote
// tip no longer has to be kept, so the newest eligible commit on the tip's
// first-parent chain is ready, with its history.
func (l Lane) Overwriting() Lane {
	out := l
	out.Base, out.onBase = "", nil
	out.Commits = append([]LaneCommit(nil), l.Commits...)
	byID := l.byID()
	sendable := map[string]bool{}
	for _, id := range l.firstParentChain() {
		if byID[id].eligible {
			sendable = l.ancestry(id)
			break
		}
	}
	for i := range out.Commits {
		out.Commits[i].Ready = sendable[out.Commits[i].ID]
	}
	return out
}

// NextAt returns when pushing can next send more of the lane: the moment the
// next commit up the tip's first-parent chain, and everything it needs that
// has not been sent, is due. It is zero when nothing waits.
func (l Lane) NextAt() time.Time {
	chain := l.firstParentChain()
	byID := l.byID()
	next := ""
	for _, id := range chain {
		if byID[id].Ready {
			break
		}
		if l.pushable(id) {
			next = id
		}
	}
	if next == "" {
		return time.Time{}
	}
	var at time.Time
	for id := range l.ancestry(next) {
		if c := byID[id]; !c.Ready && c.Latest().After(at) {
			at = c.Latest()
		}
	}
	return at.UTC()
}

func countAncestors(byID map[string]LaneCommit, id string) int {
	seen := map[string]bool{}
	stack := []string{id}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		c, ok := byID[cur]
		if !ok || seen[cur] {
			continue
		}
		seen[cur] = true
		stack = append(stack, c.Parents...)
	}
	return len(seen)
}

// Waiting returns the lane commits that may not leave yet, oldest first.
func (l Lane) Waiting() []LaneCommit {
	var out []LaneCommit
	for _, c := range l.Commits {
		if !c.Ready {
			out = append(out, c)
		}
	}
	return out
}
