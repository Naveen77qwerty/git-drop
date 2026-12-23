package state

import (
	"fmt"
	"path/filepath"
	"regexp"
	"time"
)

// SchemaVersion is the version of the registry, queue and pull-request
// documents this build reads and writes. Documents with a newer version are
// never modified; the user is told to upgrade.
//
// The formats are pre-release: until the first release, fields may still
// change without a migration.
const SchemaVersion = 1

// repoIDPattern is the shape of a repository ID (see RepoID). IDs become
// directory names, so nothing else is accepted.
var repoIDPattern = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

// ValidRepoID reports whether id is a well-formed repository ID.
func ValidRepoID(id string) bool { return repoIDPattern.MatchString(id) }

// Repository is one registered local repository. ID is the random
// `gitdrop.id` stored in the repository's own Git config, so it follows the
// repository when its directory moves and is shared by its linked worktrees.
type Repository struct {
	ID           string    `json:"id"`
	Root         string    `json:"root"` // last known working tree root
	RegisteredAt time.Time `json:"registered_at"`
	HookPath     string    `json:"hook_path,omitempty"` // managed pre-push hook, if installed
	ToolVersion  string    `json:"tool_version,omitempty"`
}

// Registry is the document of registered repositories.
type Registry struct {
	SchemaVersion int          `json:"schema_version"`
	Repositories  []Repository `json:"repositories"`
}

// NewRegistry returns an empty registry at the current schema version.
func NewRegistry() Registry {
	return Registry{SchemaVersion: SchemaVersion, Repositories: []Repository{}}
}

// Find returns the index of the repository with id, or -1.
func (r Registry) Find(id string) int {
	for i, repo := range r.Repositories {
		if repo.ID == id {
			return i
		}
	}
	return -1
}

func (r Registry) validate() error {
	if err := checkVersion(r.SchemaVersion); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, repo := range r.Repositories {
		switch {
		case !ValidRepoID(repo.ID):
			return fmt.Errorf("repository %d: invalid id %q", i, repo.ID)
		case seen[repo.ID]:
			return fmt.Errorf("repository %q: registered twice", repo.ID)
		case !cleanAbs(repo.Root):
			return fmt.Errorf("repository %q: root %q must be a clean absolute path", repo.ID, repo.Root)
		case repo.RegisteredAt.IsZero():
			return fmt.Errorf("repository %q: registered_at is required", repo.ID)
		}
		seen[repo.ID] = true
	}
	return nil
}

// EntryState is where a queued commit is in its life.
type EntryState string

const (
	// EntryReserved holds a time slot while `git commit` runs.
	EntryReserved EntryState = "reserved"
	// EntryQueued is a local commit that has not reached its remote yet.
	EntryQueued EntryState = "queued"
	// EntryPushed reached the remote (through gitdrop or plain git).
	EntryPushed EntryState = "pushed"
	// EntryDropped is no longer on any branch (reset, rebased away, deleted).
	EntryDropped EntryState = "dropped"
	// EntryCanceled is a reservation released without a commit.
	EntryCanceled EntryState = "canceled"
)

func (s EntryState) valid() bool {
	switch s {
	case EntryReserved, EntryQueued, EntryPushed, EntryDropped, EntryCanceled:
		return true
	}
	return false
}

// EntryKind says how a queued commit was made.
type EntryKind string

const (
	KindCommit     EntryKind = "commit"      // gitdrop commit
	KindForce      EntryKind = "force"       // gitdrop force: past the cap
	KindFixup      EntryKind = "fixup"       // --fixup/--squash: exempt from the cap
	KindMerge      EntryKind = "merge"       // merge commit (gitdrop merge, pull, pr merge)
	KindSquash     EntryKind = "squash"      // pr merge --squash
	KindRebase     EntryKind = "rebase"      // pr merge --rebase replay
	KindCherryPick EntryKind = "cherry-pick" // gitdrop cherry-pick
	KindRevert     EntryKind = "revert"      // gitdrop revert
	KindAdopted    EntryKind = "adopted"     // made with plain git, picked up later
)

// Key identifies a commit across rewrites: amend, rebase and cherry-pick keep
// the author email, author time and subject, so a commit and its copies share
// a key even though their IDs differ.
type Key struct {
	Email      string `json:"email"`
	AuthorUnix int64  `json:"author_unix"`
	Subject    string `json:"subject"`
}

// Entry is one commit in a repository's first-in, first-out queue. Entries
// are appended in the order commits are made; a branch's commits leave (are
// pushed) in that order once their time has come.
type Entry struct {
	Seq      int64      `json:"seq"`
	Kind     EntryKind  `json:"kind"`
	State    EntryState `json:"state"`
	Branch   string     `json:"branch,omitempty"`
	CommitID string     `json:"commit_id,omitempty"`
	Key      Key        `json:"key"`

	// ScheduledAt is when the commit may leave: the later of its author and
	// committer dates.
	ScheduledAt time.Time `json:"scheduled_at"`
	Reason      string    `json:"reason,omitempty"`
	// Forced commits occupy their slot but do not count toward the daily limit.
	Forced bool `json:"forced,omitempty"`
	// Merge commits never count toward the daily limit.
	Merge bool `json:"merge,omitempty"`
	PR    int  `json:"pr,omitempty"` // local pull request that produced it
	// PID owns a reservation; a reservation whose process is gone is resolved
	// on the next run.
	PID int `json:"pid,omitempty"`

	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	PushedAt  *time.Time `json:"pushed_at,omitempty"`
}

// Queue is one repository's FIFO record of commits.
type Queue struct {
	SchemaVersion int     `json:"schema_version"`
	NextSeq       int64   `json:"next_seq"`
	Entries       []Entry `json:"entries"`
}

// NewQueue returns an empty queue at the current schema version.
func NewQueue() Queue { return Queue{SchemaVersion: SchemaVersion, NextSeq: 1, Entries: []Entry{}} }

// Append adds e at the tail with the next sequence number and returns it.
func (q *Queue) Append(e Entry) Entry {
	if q.NextSeq < 1 {
		q.NextSeq = 1
	}
	e.Seq = q.NextSeq
	q.NextSeq++
	q.Entries = append(q.Entries, e)
	return e
}

func (q Queue) validate() error {
	if err := checkVersion(q.SchemaVersion); err != nil {
		return err
	}
	var last int64
	for i, e := range q.Entries {
		switch {
		case e.Seq <= last:
			return fmt.Errorf("entry %d: seq %d is not increasing", i, e.Seq)
		case e.Seq >= q.NextSeq:
			return fmt.Errorf("entry %d: seq %d is not below next_seq %d", i, e.Seq, q.NextSeq)
		case !e.State.valid():
			return fmt.Errorf("entry %d: unknown state %q", e.Seq, e.State)
		case e.Kind == "":
			return fmt.Errorf("entry %d: kind is required", e.Seq)
		case e.ScheduledAt.IsZero():
			return fmt.Errorf("entry %d: scheduled_at is required", e.Seq)
		case e.CreatedAt.IsZero():
			return fmt.Errorf("entry %d: created_at is required", e.Seq)
		case (e.State == EntryQueued || e.State == EntryPushed) && e.CommitID == "":
			return fmt.Errorf("entry %d: a %s entry needs commit_id", e.Seq, e.State)
		case e.State == EntryReserved && e.PID <= 0:
			return fmt.Errorf("entry %d: a reservation needs its process id", e.Seq)
		}
		last = e.Seq
	}
	return nil
}

// PRState is a local pull request's state.
type PRState string

const (
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed"
)

// Comment is one remark on a local pull request.
type Comment struct {
	Author string    `json:"author"`
	At     time.Time `json:"at"`
	Body   string    `json:"body"`
}

// PR is a local pull request: a proposal to merge branch Head into Base,
// tracked entirely on this machine.
type PR struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Head      string    `json:"head"`
	Base      string    `json:"base"`
	State     PRState   `json:"state"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	MergedAt    *time.Time `json:"merged_at,omitempty"`
	MergeMethod string     `json:"merge_method,omitempty"`
	MergeCommit string     `json:"merge_commit,omitempty"` // base tip after the merge
	BaseCommit  string     `json:"base_commit,omitempty"`  // base tip before the merge
	HeadCommit  string     `json:"head_commit,omitempty"`  // head tip when merged or closed

	Comments []Comment `json:"comments,omitempty"`
}

// PRs is one repository's local pull requests.
type PRs struct {
	SchemaVersion int  `json:"schema_version"`
	Next          int  `json:"next"`
	PRs           []PR `json:"prs"`
}

// NewPRs returns an empty pull-request document.
func NewPRs() PRs { return PRs{SchemaVersion: SchemaVersion, Next: 1, PRs: []PR{}} }

// Find returns the index of pull request number n, or -1.
func (p PRs) Find(n int) int {
	for i, pr := range p.PRs {
		if pr.Number == n {
			return i
		}
	}
	return -1
}

func (p PRs) validate() error {
	if err := checkVersion(p.SchemaVersion); err != nil {
		return err
	}
	seen := map[int]bool{}
	for _, pr := range p.PRs {
		switch {
		case pr.Number < 1 || pr.Number >= p.Next:
			return fmt.Errorf("pull request %d: number out of range (next is %d)", pr.Number, p.Next)
		case seen[pr.Number]:
			return fmt.Errorf("pull request %d: duplicate number", pr.Number)
		case pr.Head == "" || pr.Base == "":
			return fmt.Errorf("pull request %d: head and base are required", pr.Number)
		case pr.State != PROpen && pr.State != PRMerged && pr.State != PRClosed:
			return fmt.Errorf("pull request %d: unknown state %q", pr.Number, pr.State)
		case pr.CreatedAt.IsZero():
			return fmt.Errorf("pull request %d: created_at is required", pr.Number)
		}
		seen[pr.Number] = true
	}
	return nil
}

func cleanAbs(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p }
