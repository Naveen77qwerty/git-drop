package git

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Log returns the commits that `git log <args>` selects, in the order Git
// prints them. args are revisions and log options chosen by gitdrop (for
// example "--topo-order", "--reverse", "main", "--not", "--remotes=origin");
// user input must never reach them unchecked.
func Log(ctx context.Context, runner *Runner, dir string, args ...string) ([]Commit, error) {
	full := append([]string{"log", "-z", "--date=raw", "--format=" + commitFormat}, args...)
	res, err := runner.Run(ctx, dir, full...)
	if err != nil {
		return nil, err
	}
	out := strings.TrimSuffix(string(res.Stdout), "\x00")
	if out == "" {
		return nil, nil
	}
	fields := strings.Split(out, "\x00")
	if len(fields)%commitFields != 0 {
		return nil, fmt.Errorf("git log: unexpected output (%d fields)", len(fields))
	}
	commits := make([]Commit, 0, len(fields)/commitFields)
	for i := 0; i < len(fields); i += commitFields {
		c, err := parseFields(fields[i : i+commitFields])
		if err != nil {
			return nil, err
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// RawMessage returns a commit's full message exactly as stored.
func RawMessage(ctx context.Context, runner *Runner, dir, id string) (string, error) {
	if invalidRevision(id) {
		return "", fmt.Errorf("%w: %q", ErrUnknownRevision, id)
	}
	res, err := runner.Run(ctx, dir, "cat-file", "commit", id)
	if err != nil {
		return "", err
	}
	_, msg, ok := strings.Cut(string(res.Stdout), "\n\n")
	if !ok {
		return "", nil
	}
	return msg, nil
}

// FormatDate renders t in Git's internal date format with an explicit epoch
// marker ("@<unix-seconds> <+hhmm>"), which Git accepts for --date,
// GIT_AUTHOR_DATE and GIT_COMMITTER_DATE without guessing.
func FormatDate(t time.Time) string {
	_, offset := t.Zone()
	sign := '+'
	if offset < 0 {
		sign, offset = '-', -offset
	}
	return fmt.Sprintf("@%d %c%02d%02d", t.Unix(), sign, offset/3600, offset%3600/60)
}

// DateEnv returns the environment that makes Git stamp a new commit with t as
// both its author and committer date.
func DateEnv(t time.Time) []string {
	d := FormatDate(t)
	return []string{"GIT_AUTHOR_DATE=" + d, "GIT_COMMITTER_DATE=" + d}
}
