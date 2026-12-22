package state

import (
	"fmt"
	"path/filepath"
	"time"
)

// SchemaVersion is the version of the ledger, registry and recovery documents
// this build reads and writes. Documents with a newer version are never
// modified; the user is told to upgrade.
//
// The formats are pre-release: until the first release, later tasks (hook
// snapshots, recovery transitions) may still add fields without a migration.
const SchemaVersion = 1

// EntryStatus is the lifecycle state of a ledger entry.
type EntryStatus string

const (
	StatusReserved         EntryStatus = "reserved"
	StatusCommitted        EntryStatus = "committed"
	StatusRecoveryRequired EntryStatus = "recovery_required"
	StatusCanceled         EntryStatus = "canceled"
)

func (s EntryStatus) valid() bool {
	switch s {
	case StatusReserved, StatusCommitted, StatusRecoveryRequired, StatusCanceled:
		return true
	}
	return false
}

// Entry records one scheduled commit. git-drop creates the commit with its
// final author and committer dates (both equal to ScheduledAt), so dates are
// never rewritten afterwards and commit IDs never change. CommitID, ParentID
// and TreeID are only known once the commit exists and are empty while the
// entry is still reserved. A reserved or committed entry consumes capacity on
// its scheduled UTC day; a canceled one does not.
type Entry struct {
	ID       string `json:"id"`
	RepoRoot string `json:"repo_root"`

	CommitID string `json:"commit_id,omitempty"`
	ParentID string `json:"parent_id,omitempty"`
	TreeID   string `json:"tree_id,omitempty"`

	ScheduledAt      time.Time   `json:"scheduled_at"`
	Status           EntryStatus `json:"status"`
	AllocationReason string      `json:"allocation_reason,omitempty"`
	CapBypassed      bool        `json:"cap_bypassed,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Ledger is the document of all scheduled-commit entries.
type Ledger struct {
	SchemaVersion int     `json:"schema_version"`
	Entries       []Entry `json:"entries"`
}

// NewLedger returns an empty ledger at the current schema version.
func NewLedger() Ledger { return Ledger{SchemaVersion: SchemaVersion, Entries: []Entry{}} }

func (l Ledger) validate() error {
	if err := checkVersion(l.SchemaVersion); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, e := range l.Entries {
		switch {
		case e.ID == "":
			return fmt.Errorf("entry %d: id is required", i)
		case seen[e.ID]:
			return fmt.Errorf("entry %q: duplicate id", e.ID)
		case !cleanAbs(e.RepoRoot):
			return fmt.Errorf("entry %q: repo_root %q must be a clean absolute path", e.ID, e.RepoRoot)
		case !e.Status.valid():
			return fmt.Errorf("entry %q: unknown status %q", e.ID, e.Status)
		case e.ScheduledAt.IsZero():
			return fmt.Errorf("entry %q: scheduled_at is required", e.ID)
		case e.CreatedAt.IsZero():
			return fmt.Errorf("entry %q: created_at is required", e.ID)
		case e.Status == StatusCommitted && e.CommitID == "":
			return fmt.Errorf("entry %q: a committed entry needs commit_id", e.ID)
		}
		seen[e.ID] = true
	}
	return nil
}

// Repository is one registered local repository.
type Repository struct {
	Root         string    `json:"root"`
	RegisteredAt time.Time `json:"registered_at"`
	HookPath     string    `json:"hook_path,omitempty"`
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

func (r Registry) validate() error {
	if err := checkVersion(r.SchemaVersion); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, repo := range r.Repositories {
		switch {
		case !cleanAbs(repo.Root):
			return fmt.Errorf("repository %d: root %q must be a clean absolute path", i, repo.Root)
		case seen[repo.Root]:
			return fmt.Errorf("repository %q: registered twice", repo.Root)
		case repo.RegisteredAt.IsZero():
			return fmt.Errorf("repository %q: registered_at is required", repo.Root)
		}
		seen[repo.Root] = true
	}
	return nil
}

// Transition is how far a commit operation got before it stopped. The
// successful sequence is reserved, commit_created, finalized.
type Transition string

const (
	TransitionReserved      Transition = "reserved"
	TransitionCommitCreated Transition = "commit_created"
	TransitionFinalized     Transition = "finalized"
)

func (t Transition) valid() bool {
	switch t {
	case TransitionReserved, TransitionCommitCreated, TransitionFinalized:
		return true
	}
	return false
}

// RecoveryRecord captures an in-flight commit operation so that an
// interruption can be diagnosed and repaired from facts, not guesses.
type RecoveryRecord struct {
	OperationID string `json:"operation_id"`
	EntryID     string `json:"entry_id"`
	RepoRoot    string `json:"repo_root"`

	StartedAt  time.Time  `json:"started_at"`
	Transition Transition `json:"transition"`
	CommitMode string     `json:"commit_mode,omitempty"`

	Branch         string `json:"branch,omitempty"`
	ExpectedHead   string `json:"expected_head,omitempty"`
	ExpectedParent string `json:"expected_parent,omitempty"`
	ExpectedTree   string `json:"expected_tree,omitempty"`

	CommitID string `json:"commit_id,omitempty"`
}

// Recovery is the document of unfinished operations.
type Recovery struct {
	SchemaVersion int              `json:"schema_version"`
	Records       []RecoveryRecord `json:"records"`
}

// NewRecovery returns an empty recovery document at the current schema version.
func NewRecovery() Recovery {
	return Recovery{SchemaVersion: SchemaVersion, Records: []RecoveryRecord{}}
}

func (r Recovery) validate() error {
	if err := checkVersion(r.SchemaVersion); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, rec := range r.Records {
		switch {
		case rec.OperationID == "":
			return fmt.Errorf("record %d: operation_id is required", i)
		case seen[rec.OperationID]:
			return fmt.Errorf("record %q: duplicate operation_id", rec.OperationID)
		case rec.EntryID == "":
			return fmt.Errorf("record %q: entry_id is required", rec.OperationID)
		case !cleanAbs(rec.RepoRoot):
			return fmt.Errorf("record %q: repo_root %q must be a clean absolute path", rec.OperationID, rec.RepoRoot)
		case !rec.Transition.valid():
			return fmt.Errorf("record %q: unknown transition %q", rec.OperationID, rec.Transition)
		case rec.StartedAt.IsZero():
			return fmt.Errorf("record %q: started_at is required", rec.OperationID)
		}
		seen[rec.OperationID] = true
	}
	return nil
}

func cleanAbs(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p }
