// Package gitargs understands just enough of Git's command lines for gitdrop
// to wrap them: which options take a value (so a message is never mistaken
// for a flag), which options change what a command means, and which options
// gitdrop itself owns. Everything else is passed to Git unchanged.
package gitargs

import (
	"fmt"
	"strings"
	"time"
)

type argKind int

const (
	noArg argKind = iota
	reqArg
	optArg // only in the attached form: --opt=value, -Xvalue
)

// commitLong is `git commit`'s long options (Git 2.56, including hidden
// ones). Git accepts any unambiguous prefix of these, and "--no-" forms.
var commitLong = map[string]argKind{
	"quiet": noArg, "verbose": noArg, "file": reqArg, "author": reqArg,
	"date": reqArg, "message": reqArg, "reedit-message": reqArg,
	"reuse-message": reqArg, "fixup": reqArg, "squash": reqArg,
	"reset-author": noArg, "trailer": reqArg, "signoff": noArg,
	"template": reqArg, "edit": noArg, "cleanup": reqArg, "status": noArg,
	"gpg-sign": optArg, "all": noArg, "include": noArg, "interactive": noArg,
	"patch": noArg, "unified": reqArg, "inter-hunk-context": reqArg,
	"only": noArg, "verify": noArg, "dry-run": noArg, "short": noArg,
	"branch": noArg, "ahead-behind": noArg, "porcelain": noArg, "long": noArg,
	"null": noArg, "amend": noArg, "post-rewrite": noArg,
	"untracked-files": optArg, "pathspec-from-file": reqArg,
	"pathspec-file-nul": noArg, "allow-empty": noArg,
	"allow-empty-message": noArg, "help": noArg,
}

// commitShort maps `git commit`'s short options to their argument kind.
var commitShort = map[byte]argKind{
	'q': noArg, 'v': noArg, 'F': reqArg, 'm': reqArg, 'c': reqArg, 'C': reqArg,
	's': noArg, 't': reqArg, 'e': noArg, 'S': optArg, 'a': noArg, 'i': noArg,
	'p': noArg, 'U': reqArg, 'o': noArg, 'n': noArg, 'z': noArg, 'u': optArg,
	'h': noArg,
}

// Commit is a parsed `gitdrop commit` command line.
type Commit struct {
	// GitArgs is what to pass to `git commit`: the input minus gitdrop's own
	// options (--date, --at).
	GitArgs []string
	// Date and At are gitdrop's scheduling options, validated: a calendar
	// date (YYYY-MM-DD) and a time of day (HH:MM or HH:MM:SS), both in
	// gitdrop's time zone.
	Date *time.Time
	At   *time.Duration

	Amend       bool // --amend
	Fixup       bool // --fixup or --squash: a commit meant to be folded in later
	Reuse       bool // -C/-c: reuse another commit's message and author
	ResetAuthor bool // --reset-author
	DryRun      bool // --dry-run (and the status-format options that imply it)
	Help        bool // -h/--help
	Message     bool // a message source was given (-m, -F, -C, -c, --fixup, --squash)
	All         bool // -a/--all: commit every tracked change
	AllowEmpty  bool // --allow-empty
	// Selects is set when the command line picks what to commit itself
	// (pathspecs, -i, -o, -p, --interactive, --pathspec-from-file), so only
	// Git can tell whether there is anything to commit.
	Selects bool

	null bool // -z/--null, which implies --porcelain
}

// ParseCommit parses the arguments of `gitdrop commit`.
func ParseCommit(args []string) (Commit, error) {
	var c Commit
	var date, at string
	// As in Git, the last of --dry-run/--no-dry-run wins, and a status
	// format (--short, --porcelain, --long; any --no-<format> clears it, but
	// not -z, which sets --porcelain after all options are read) implies a
	// dry run whatever --no-dry-run says.
	var dry, format bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			c.GitArgs = append(c.GitArgs, args[i:]...)
			c.Selects = c.Selects || i+1 < len(args)
			i = len(args)
		case a == "--at" || strings.HasPrefix(a, "--at="):
			v, next, err := value(args, i, "--at")
			if err != nil {
				return Commit{}, err
			}
			at, i = v, next
		case strings.HasPrefix(a, "--"):
			name, val, hasVal := strings.Cut(a[2:], "=")
			opt, negated, kind, ok := resolveLong(name, commitLong)
			if !ok {
				c.GitArgs = append(c.GitArgs, a) // unknown or ambiguous: Git decides
				continue
			}
			if opt == "date" {
				// gitdrop's own: --no-date takes back an earlier --date.
				// Passed to Git, it would let -C's author date through.
				if negated {
					date = ""
					continue
				}
				v, next, err := value(args, i, "--date")
				if err != nil {
					return Commit{}, err
				}
				date, i = v, next
				continue
			}
			c.GitArgs = append(c.GitArgs, a)
			if kind == reqArg && !hasVal && !negated {
				if i+1 >= len(args) {
					return Commit{}, fmt.Errorf("option --%s needs a value", opt)
				}
				i++
				val = args[i]
				c.GitArgs = append(c.GitArgs, val)
			}
			switch opt {
			case "dry-run":
				dry = !negated
			case "short", "porcelain", "long":
				format = !negated
			}
			c.noteLong(opt, negated)
		case strings.HasPrefix(a, "-") && a != "-":
			next, err := c.shortCluster(args, i)
			if err != nil {
				return Commit{}, err
			}
			c.GitArgs = append(c.GitArgs, args[i:next+1]...)
			i = next
		default:
			c.GitArgs = append(c.GitArgs, a) // pathspec
			c.Selects = true
		}
	}
	c.DryRun = dry || format || c.null
	return c, c.setSchedule(date, at)
}

// value returns the value of a gitdrop option given as "--opt=v" or "--opt v".
func value(args []string, i int, opt string) (string, int, error) {
	if _, v, ok := strings.Cut(args[i], "="); ok {
		return v, i, nil
	}
	if i+1 >= len(args) {
		return "", i, fmt.Errorf("option %s needs a value", opt)
	}
	return args[i+1], i + 1, nil
}

func (c *Commit) noteLong(opt string, negated bool) {
	switch opt {
	case "amend":
		c.Amend = !negated
	case "fixup", "squash":
		c.Fixup, c.Message = !negated, c.Message || !negated
	case "reuse-message", "reedit-message":
		c.Reuse, c.Message = !negated, c.Message || !negated
	case "message", "file":
		c.Message = c.Message || !negated
	case "reset-author":
		c.ResetAuthor = !negated
	case "all":
		c.All = !negated
	case "allow-empty":
		c.AllowEmpty = !negated
	case "null":
		c.null = !negated
	case "include", "only", "patch", "interactive", "pathspec-from-file":
		c.Selects = c.Selects || !negated
	case "help":
		c.Help = true
	}
}

// shortCluster reads a cluster of short options starting at args[i] (for
// example "-am" followed by its message) and returns the index of the last
// argument it consumed.
func (c *Commit) shortCluster(args []string, i int) (int, error) {
	a := args[i]
	for j := 1; j < len(a); j++ {
		kind, ok := commitShort[a[j]]
		if !ok {
			return i, nil // unknown: let Git report it
		}
		switch a[j] {
		case 'C', 'c':
			c.Reuse, c.Message = true, true
		case 'm', 'F':
			c.Message = true
		case 'h':
			c.Help = true
		case 'a':
			c.All = true
		case 'z':
			c.null = true
		case 'i', 'o', 'p':
			c.Selects = true
		}
		switch kind {
		case reqArg:
			if j+1 < len(a) {
				return i, nil // the rest of the cluster is the value
			}
			if i+1 >= len(args) {
				return i, fmt.Errorf("option -%c needs a value", a[j])
			}
			return i + 1, nil
		case optArg:
			return i, nil // the rest of the cluster (if any) is the value
		}
	}
	return i, nil
}

func (c *Commit) setSchedule(date, at string) error {
	if at != "" && date == "" {
		return fmt.Errorf("--at needs --date (YYYY-MM-DD)")
	}
	if date != "" {
		d, err := time.Parse("2006-01-02", date)
		if err != nil {
			return fmt.Errorf("--date takes a calendar date as YYYY-MM-DD, got %q (gitdrop sets the commit dates; Git's own --date is not supported)", date)
		}
		c.Date = &d
	}
	if at != "" {
		d, err := ParseTimeOfDay(at)
		if err != nil {
			return err
		}
		c.At = &d
	}
	return nil
}

// ParseTimeOfDay parses "HH:MM" or "HH:MM:SS" into an offset from midnight.
func ParseTimeOfDay(s string) (time.Duration, error) {
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second, nil
		}
	}
	return 0, fmt.Errorf("--at takes a time of day as HH:MM or HH:MM:SS, got %q", s)
}

// resolveLong finds the long option name abbreviates, as Git does: an exact
// match wins, otherwise a unique prefix. "no-" negates. ok is false for an
// unknown or ambiguous name.
func resolveLong(name string, table map[string]argKind) (opt string, negated bool, kind argKind, ok bool) {
	if k, found := table[name]; found {
		return name, false, k, true
	}
	if base, isNo := strings.CutPrefix(name, "no-"); isNo {
		if k, found := table[base]; found {
			return base, true, k, true
		}
	}
	match := ""
	for candidate := range table {
		for _, form := range []string{candidate, "no-" + candidate} {
			if strings.HasPrefix(form, name) {
				if match != "" && match != form {
					return "", false, noArg, false
				}
				match = form
			}
		}
	}
	if match == "" {
		return "", false, noArg, false
	}
	if base, isNo := strings.CutPrefix(match, "no-"); isNo {
		if _, found := table[base]; found {
			return base, true, table[base], true
		}
	}
	return match, false, table[match], true
}
