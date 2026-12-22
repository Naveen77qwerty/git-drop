package state

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	lockName     = "lock"
	registryName = "registry.json"
	reposDir     = "repos"
	queueName    = "queue.json"
	prsName      = "prs.json"
	fileMode     = 0o600
	dirMode      = 0o700
)

// ErrUnsupportedSchema is returned for a state file written by a newer
// gitdrop. Such files are never modified.
var ErrUnsupportedSchema = errors.New("unsupported state schema")

// Store reads and writes the state documents in one state directory. It is
// only handed out by WithLock, so every read-modify-write happens while the
// cross-process lock is held.
type Store struct{ dir string }

// WithLock waits for the exclusive lock on stateDir (creating the directory
// with private permissions if needed), runs fn, and releases the lock when fn
// returns, errors or panics. Waiting stops when ctx is done and fn is not run.
func WithLock(ctx context.Context, stateDir string, fn func(*Store) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("wait for state lock %s: %w", stateDir, err)
	}
	if err := os.MkdirAll(stateDir, dirMode); err != nil {
		return fmt.Errorf("create state directory %s: %w", stateDir, err)
	}
	release, err := acquireLock(ctx, filepath.Join(stateDir, lockName))
	if err != nil {
		return err
	}
	defer release()
	return fn(&Store{dir: stateDir})
}

// LoadRegistry returns the repository registry, or an empty one.
func (s *Store) LoadRegistry() (Registry, error) {
	r := NewRegistry()
	if err := s.load(registryName, &r); err != nil {
		return Registry{}, err
	}
	return r, r.validate()
}

// SaveRegistry validates and atomically replaces the registry.
func (s *Store) SaveRegistry(r Registry) error {
	if r.Repositories == nil {
		r.Repositories = []Repository{}
	}
	if err := r.validate(); err != nil {
		return fmt.Errorf("refusing to save invalid registry: %w", err)
	}
	return s.save(registryName, r)
}

// LoadQueue returns repository id's commit queue, or an empty one.
func (s *Store) LoadQueue(id string) (Queue, error) {
	name, err := repoFile(id, queueName)
	if err != nil {
		return Queue{}, err
	}
	q := NewQueue()
	if err := s.load(name, &q); err != nil {
		return Queue{}, err
	}
	return q, q.validate()
}

// SaveQueue validates and atomically replaces repository id's queue.
func (s *Store) SaveQueue(id string, q Queue) error {
	name, err := repoFile(id, queueName)
	if err != nil {
		return err
	}
	if q.Entries == nil {
		q.Entries = []Entry{}
	}
	if err := q.validate(); err != nil {
		return fmt.Errorf("refusing to save invalid queue: %w", err)
	}
	return s.save(name, q)
}

// LoadPRs returns repository id's local pull requests, or an empty document.
func (s *Store) LoadPRs(id string) (PRs, error) {
	name, err := repoFile(id, prsName)
	if err != nil {
		return PRs{}, err
	}
	p := NewPRs()
	if err := s.load(name, &p); err != nil {
		return PRs{}, err
	}
	return p, p.validate()
}

// SavePRs validates and atomically replaces repository id's pull requests.
func (s *Store) SavePRs(id string, p PRs) error {
	name, err := repoFile(id, prsName)
	if err != nil {
		return err
	}
	if p.PRs == nil {
		p.PRs = []PR{}
	}
	if err := p.validate(); err != nil {
		return fmt.Errorf("refusing to save invalid pull requests: %w", err)
	}
	return s.save(name, p)
}

// RemoveRepo deletes repository id's queue and pull requests.
func (s *Store) RemoveRepo(id string) error {
	if !ValidRepoID(id) {
		return fmt.Errorf("invalid repository id %q", id)
	}
	return os.RemoveAll(filepath.Join(s.dir, reposDir, id))
}

func repoFile(id, name string) (string, error) {
	if !ValidRepoID(id) {
		return "", fmt.Errorf("invalid repository id %q", id)
	}
	return filepath.Join(reposDir, id, name), nil
}

// load decodes the named document into dst, which must be pre-set to the
// empty document. A missing file leaves dst unchanged. A newer schema is
// reported before any other decoding problem.
func (s *Store) load(name string, dst any) error {
	path := filepath.Join(s.dir, name)
	version, err := readVersion(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkVersion(version); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return ReadJSON(path, dst)
}

// save replaces the named document, but never overwrites a file that is from
// a newer version or that cannot be parsed: silently resetting state would
// lose the user's history of scheduled commits.
func (s *Store) save(name string, doc any) error {
	path := filepath.Join(s.dir, name)
	version, err := readVersion(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("refusing to overwrite unreadable state file (move it aside to start fresh): %w", err)
	default:
		if err := checkVersion(version); err != nil {
			return fmt.Errorf("refusing to overwrite %s: %w", path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return fmt.Errorf("create state directory %s: %w", filepath.Dir(path), err)
	}
	return WriteJSONAtomic(path, doc, fileMode)
}

func readVersion(path string) (int, error) {
	var head struct {
		SchemaVersion int `json:"schema_version"`
	}
	if err := ReadJSON(path, &head); err != nil {
		return 0, err
	}
	return head.SchemaVersion, nil
}

func checkVersion(v int) error {
	switch {
	case v > SchemaVersion:
		return fmt.Errorf("%w: schema_version %d is newer than supported version %d; upgrade gitdrop",
			ErrUnsupportedSchema, v, SchemaVersion)
	case v < SchemaVersion:
		return fmt.Errorf("%w: schema_version %d is not valid", ErrUnsupportedSchema, v)
	}
	return nil
}
