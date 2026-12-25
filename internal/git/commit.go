package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrUnknownRevision is returned when a revision does not name a commit.
var ErrUnknownRevision = errors.New("unknown revision")

// Identity is a Git name and email.
type Identity struct {
	Name  string
	Email string
}

// Commit is the metadata of one commit object, exactly as stored.
type Commit struct {
	ID            string
	Parents       []string // empty for a root commit, two or more for a merge
	Tree          string
	Author        Identity
	AuthorDate    time.Time // keeps the commit's recorded UTC offset
	Committer     Identity
	CommitterDate time.Time // keeps the commit's recorded UTC offset
	Subject       string
	// MappedEmail is the author email after .mailmap (%aE), used to decide
	// whether a commit is the current user's.
	MappedEmail string
	// MappedCommitterEmail is the committer email after .mailmap (%cE).
	MappedCommitterEmail string
}

// Latest returns the later of the author and committer dates: the moment from
// which the commit may be pushed.
func (c Commit) Latest() time.Time {
	if c.CommitterDate.After(c.AuthorDate) {
		return c.CommitterDate
	}
	return c.AuthorDate
}

// commitFormat is NUL-delimited so no field value can be confused with a
// separator. Raw dates ("<unix-seconds> <+hhmm>") reproduce the stored
// timestamp and offset exactly. %an/%ae are the stored identities; %aE and
// %cE are the author and committer emails after .mailmap.
const commitFormat = "%H%x00%P%x00%T%x00%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%cd%x00%s%x00%aE%x00%cE"

// commitFields is the number of NUL-separated fields commitFormat produces.
const commitFields = 12

// ReadCommit returns the metadata of the commit named by rev (a commit ID,
// branch, tag or other revision). A value that could be read as an option is
// rejected as an unknown revision.
func ReadCommit(ctx context.Context, runner *Runner, dir, rev string) (Commit, error) {
	if invalidRevision(rev) {
		return Commit{}, fmt.Errorf("%w: %q", ErrUnknownRevision, rev)
	}
	res, err := runner.Run(ctx, dir, "log", "-1", "--date=raw", "--format="+commitFormat, "--end-of-options", rev)
	if err != nil {
		if isUnknownRevision(err) {
			return Commit{}, fmt.Errorf("%w: %s", ErrUnknownRevision, rev)
		}
		return Commit{}, err
	}
	return parseCommit(strings.TrimSuffix(string(res.Stdout), "\n"))
}

// ResolveCommit returns the commit ID that rev names, without reading its
// metadata. It returns ErrUnknownRevision if rev does not name a commit.
func ResolveCommit(ctx context.Context, runner *Runner, dir, rev string) (string, error) {
	if invalidRevision(rev) {
		return "", fmt.Errorf("%w: %q", ErrUnknownRevision, rev)
	}
	res, err := runner.Run(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		if exitCode(err) == 1 {
			return "", fmt.Errorf("%w: %s", ErrUnknownRevision, rev)
		}
		return "", err
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// invalidRevision rejects values that cannot name a commit and could be read
// as options: refs cannot be empty or start with "-".
func invalidRevision(rev string) bool { return rev == "" || strings.HasPrefix(rev, "-") }

func isUnknownRevision(err error) bool {
	var ce *CommandError
	if !errors.As(err, &ce) || ce.ExitCode != 128 {
		return false
	}
	return strings.Contains(ce.Stderr, "unknown revision") ||
		strings.Contains(ce.Stderr, "bad revision") ||
		strings.Contains(ce.Stderr, "ambiguous argument") ||
		strings.Contains(ce.Stderr, "bad object")
}

func parseCommit(out string) (Commit, error) {
	return parseFields(strings.Split(out, "\x00"))
}

func parseFields(f []string) (Commit, error) {
	if len(f) != commitFields {
		return Commit{}, fmt.Errorf("git log: unexpected commit format (%d fields)", len(f))
	}
	authorDate, err := parseRawDate(f[5])
	if err != nil {
		return Commit{}, fmt.Errorf("commit %s author date: %w", f[0], err)
	}
	committerDate, err := parseRawDate(f[8])
	if err != nil {
		return Commit{}, fmt.Errorf("commit %s committer date: %w", f[0], err)
	}
	c := Commit{
		ID:                   f[0],
		Tree:                 f[2],
		Author:               Identity{Name: f[3], Email: f[4]},
		AuthorDate:           authorDate,
		Committer:            Identity{Name: f[6], Email: f[7]},
		CommitterDate:        committerDate,
		Subject:              f[9],
		MappedEmail:          f[10],
		MappedCommitterEmail: f[11],
	}
	if f[1] != "" {
		c.Parents = strings.Split(f[1], " ")
	}
	return c, nil
}

// parseRawDate parses "<unix-seconds> <+|-hhmm>" into a time carrying that offset.
func parseRawDate(s string) (time.Time, error) {
	secs, tz, ok := strings.Cut(s, " ")
	if !ok || len(tz) != 5 || (tz[0] != '+' && tz[0] != '-') {
		return time.Time{}, fmt.Errorf("malformed date %q", s)
	}
	sec, err := strconv.ParseInt(secs, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("malformed date %q", s)
	}
	hh, err1 := strconv.Atoi(tz[1:3])
	mm, err2 := strconv.Atoi(tz[3:5])
	if err1 != nil || err2 != nil || mm > 59 {
		return time.Time{}, fmt.Errorf("malformed date %q", s)
	}
	offset := hh*3600 + mm*60
	if tz[0] == '-' {
		offset = -offset
	}
	return time.Unix(sec, 0).In(time.FixedZone("", offset)), nil
}
