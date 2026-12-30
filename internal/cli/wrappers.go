package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/gitargs"
	"github.com/Naveen77qwerty/git-drop/internal/schedule"
	"github.com/Naveen77qwerty/git-drop/internal/state"
	"github.com/spf13/cobra"
)

// cmdOpts says how a Git command reads its options (see git <command> -h).
type cmdOpts struct {
	// vals are the short options that take a value, or an optional one
	// like -S[<keyid>]: in a cluster such as -xm, the rest of the cluster
	// after one of them is its value.
	vals string
	// long are the long options that take a value, which is the next
	// argument when not given after "=" (not one whose value is optional,
	// like --gpg-sign[=<keyid>]).
	long []string
	// exact is set when Git takes no abbreviation of a long option.
	exact bool
}

var (
	mergeValues  = cmdOpts{vals: "smXFS", long: []string{"cleanup", "strategy", "strategy-option", "message", "file", "into-name"}}
	rebaseValues = cmdOpts{vals: "CsXxrS"}
	// cherry-pick and revert, whose -s is --signoff (--empty is
	// cherry-pick's). Git parses them with KEEP_UNKNOWN_OPT, so an
	// abbreviation is unknown to them.
	pickValues = cmdOpts{vals: "mXS", long: []string{"cleanup", "mainline", "strategy", "strategy-option", "empty"}, exact: true}
	pullValues = cmdOpts{vals: "rsXSjo"}
)

// hasOpt reports whether args hold the option with short letter c (0 if it
// has none) and long name long, read as lastOpt reads them.
func hasOpt(args []string, c byte, long string, o cmdOpts) bool {
	at, _, _ := lastOpt(args, c, long, o)
	return at >= 0
}

// lastOpt finds the last use in args of the option with short letter c (0 if
// it has none) and long name long, read as Git reads options: the long name
// or any prefix of it (an ambiguous prefix is an error in Git), or only the
// name if o.exact, but not its negation --no-...; and c alone or in a cluster
// such as -sn, which ends at a letter in o.vals. Nothing after "--" is an
// option. It returns the argument's index, or -1, and the value given there:
// after "=", or the rest of the cluster if c takes a value.
func lastOpt(args []string, c byte, long string, o cmdOpts) (at int, val string, hasVal bool) {
	at = -1
	for i, a := range args {
		switch {
		case a == "--":
			return at, val, hasVal
		case strings.HasPrefix(a, "--"):
			if name, v, ok := strings.Cut(a[2:], "="); name != "" && (name == long || !o.exact && strings.HasPrefix(long, name)) {
				at, val, hasVal = i, v, ok
			}
		case strings.HasPrefix(a, "-"):
			for j := 1; j < len(a); j++ {
				takesValue := strings.IndexByte(o.vals, a[j]) >= 0
				if a[j] == c {
					at, val, hasVal = i, "", false
					if takesValue {
						val, hasVal = a[j+1:], j+1 < len(a)
					}
					break
				}
				if takesValue {
					break // the rest of the cluster is this option's value
				}
			}
		}
	}
	return at, val, hasVal
}

func hasAny(args []string, opts ...string) bool {
	for _, a := range args {
		for _, o := range opts {
			if a == o || strings.HasPrefix(a, o+"=") {
				return true
			}
		}
	}
	return false
}

// wrapper builds a command that runs a Git command with gitdrop's dates.
func wrapper(opts Options, name, short, long string, run func(s *session, args []string) error) *cobra.Command {
	return &cobra.Command{
		Use:                name + " [git " + name + " options]",
		Short:              short,
		Long:               long,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if hasAny(args, "-h", "--help") {
				return cmd.Help()
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			return run(s, args)
		},
	}
}

// plain runs a Git command unchanged and resyncs the queue afterwards.
func plain(s *session, args ...string) error {
	code, err := s.rawRun(nil, args...)
	if err != nil {
		return err
	}
	if _, _, err := s.sync(); err != nil {
		return err
	}
	return ExitStatus(code)
}

func newMergeCommand(opts Options) *cobra.Command {
	return wrapper(opts, "merge", "Merge, dating the merge commit after both sides",
		`Run git merge. A merge commit is dated now, or just after the later of the
two sides if either is scheduled for later, so the branch stays in order.
Merge commits never count toward the daily limit. If the merge stops on a
conflict, resolve it and finish with gitdrop commit (or gitdrop merge
--continue).`,
		func(s *session, args []string) error {
			if hasOpt(args, 0, "abort", mergeValues) || hasOpt(args, 0, "quit", mergeValues) {
				return plain(s, append([]string{"merge"}, args...)...)
			}
			_, sides := splitRevs(args, mergeValues)
			revs := append([]string{"HEAD"}, sides...)
			revs = previousBranch(revs) // git merge - merges the previous branch
			switch {
			case hasOpt(args, 0, "continue", mergeValues):
				revs = append(revs, "MERGE_HEAD")
			case len(revs) == 1:
				revs = append(revs, "@{upstream}") // a bare git merge merges the upstream
			}
			when := later(s.now, s.floorAfter(revs...))
			return runRecorded(s, state.KindMerge, "gitdrop merge", git.DateEnv(when), append([]string{"merge"}, args...)...)
		})
}

func newRebaseCommand(opts Options) *cobra.Command {
	return wrapper(opts, "rebase", "Rebase, keeping each commit's scheduled time",
		`Run git rebase with --committer-date-is-author-date, so every replayed commit
keeps its scheduled time instead of taking "now". Queue entries follow their
commits to the new IDs (the author, time and subject identify them). A rebase
with nothing to do leaves the commits alone. --ignore-date is refused.`,
		func(s *session, args []string) error {
			if hasOpt(args, 0, "ignore-date", rebaseValues) || hasOpt(args, 0, "reset-author-date", rebaseValues) {
				return WithHint(UnsupportedError("--ignore-date would date every replayed commit now, skipping the schedule"),
					"gitdrop rebase keeps each commit's scheduled time; to move one commit, use gitdrop commit --amend --date YYYY-MM-DD (plain Git: `gitdrop git rebase`)")
			}
			control := slices.ContainsFunc([]string{"continue", "abort", "skip", "quit", "edit-todo", "show-current-patch"},
				func(o string) bool { return hasOpt(args, 0, o, rebaseValues) })
			gitArgs := []string{"rebase"}
			if !control && !rebaseIsNoop(s, args) {
				gitArgs = append(gitArgs, "--committer-date-is-author-date")
			}
			return plain(s, append(gitArgs, args...)...)
		})
}

// noopRebaseOptions are the rebase options that take no value and change
// neither which commits are replayed nor how.
var noopRebaseOptions = map[string]bool{
	"-q": true, "--quiet": true, "-v": true, "--verbose": true,
	"-n": true, "--no-stat": true, "--stat": true,
	"-m": true, "--merge": true, "--apply": true,
	"--verify": true, "--no-verify": true, "--autostash": true, "--no-autostash": true,
}

// rebaseIsNoop reports whether git rebase with args would only say "Current
// branch is up to date": a plain rebase onto a commit the branch already
// contains. --committer-date-is-author-date implies --force-rebase, which
// would then rewrite every commit for nothing (new IDs, so a pushed branch
// would need a force push), so gitdrop leaves the flag out. Any option
// outside noopRebaseOptions (an abbreviation, a cluster, one that takes a
// value, "-" for the previous branch) counts as work, so a rebase that
// replays commits is never taken for a no-op and dated now.
func rebaseIsNoop(s *session, args []string) bool {
	var revs []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			revs = append(revs, a)
		} else if !noopRebaseOptions[a] {
			return false
		}
	}
	upstream, branch := "@{upstream}", "HEAD"
	if len(revs) > 0 {
		upstream = revs[0]
		if len(revs) > 1 {
			branch = revs[1]
		}
	}
	ok, err := git.IsAncestor(s.ctx, s.opts.Git, s.repo.Root, upstream, branch)
	return err == nil && ok
}

func newCherryPickCommand(opts Options) *cobra.Command {
	return wrapper(opts, "cherry-pick", "Cherry-pick, dating the copies after the current branch tip",
		`Run git cherry-pick. A copy keeps the original's author date (so a commit and
its copy count once) and gets a committer date no earlier than the branch tip,
so the branch stays in order.`,
		func(s *session, args []string) error {
			if hasOpt(args, 0, "abort", pickValues) || hasOpt(args, 0, "quit", pickValues) {
				return plain(s, append([]string{"cherry-pick"}, args...)...)
			}
			if hasOpt(args, 'm', "mainline", pickValues) && !hasOpt(args, 'n', "no-commit", pickValues) {
				return WithHint(UnsupportedError("a copy of a merge is a new commit that would count without a slot (merges never count, so it is not a copy of a counted commit)"),
					"run `gitdrop cherry-pick -n -m 1 <merge>`, then `gitdrop commit` to give it a slot")
			}
			_, revs := splitRevs(args, pickValues)
			revs = previousBranch(revs)
			env := []string{"GIT_COMMITTER_DATE=" + git.FormatDate(pickDate(s, revs))}
			return runRecorded(s, state.KindCherryPick, "gitdrop cherry-pick", env, append([]string{"cherry-pick"}, args...)...)
		})
}

// pickDate returns the committer date for the copies git cherry-pick makes
// of revs: the later of now and the floor after HEAD, raised to the author
// date of a pick that a later pick's author date precedes. A copy keeps the
// original's author date and is dated by the later of its two dates, so the
// copies stay in order.
func pickDate(s *session, revs []string) time.Time {
	when := later(s.now, s.floorAfter("HEAD"))
	args := []string{"rev-list", "--no-walk=unsorted", "--format=%at"}
	for _, r := range revs {
		if strings.Contains(r, "..") || strings.HasPrefix(r, "^") {
			args = []string{"rev-list", "--reverse", "--format=%at"} // a range: git picks it oldest first
			break
		}
	}
	res, err := s.opts.Git.Run(s.ctx, s.repo.Root, append(append(args, revs...), "--")...)
	if err != nil {
		return when // Git says what is wrong with revs
	}
	var peak time.Time
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		sec, err := strconv.ParseInt(line, 10, 64)
		if err != nil {
			continue // a "commit <id>" line
		}
		at := time.Unix(sec, 0).In(s.zone)
		if at.Before(peak) {
			when = later(when, peak)
		}
		peak = later(peak, at)
	}
	return when
}

func newRevertCommand(opts Options) *cobra.Command {
	return wrapper(opts, "revert", "Revert commits, each with a time from the daily schedule",
		`Run git revert. Each revert commit takes a slot from the daily schedule, like
gitdrop commit (a full day moves it to the next day with room). Reverting
several commits makes one revert commit at a time, each scheduled in turn.
Finishing a stopped revert with --continue also takes a slot.`,
		func(s *session, args []string) error {
			if hasOpt(args, 0, "abort", pickValues) || hasOpt(args, 0, "quit", pickValues) || hasOpt(args, 0, "skip", pickValues) {
				return plain(s, append([]string{"revert"}, args...)...)
			}
			if hasOpt(args, 'n', "no-commit", pickValues) {
				// Only the index changes; the commit made afterwards takes the slot.
				return runRecorded(s, state.KindRevert, "gitdrop revert", nil, append([]string{"revert"}, args...)...)
			}
			// Each revert commit is scheduled like gitdrop commit, so the
			// same states are refused.
			if err := commitState(s.repo, gitargs.Commit{}); err != nil {
				return err
			}
			if hasOpt(args, 0, "continue", pickValues) {
				return revertOne(s, append([]string{"revert"}, args...))
			}
			flags, revs := splitRevs(args, pickValues)
			revs = previousBranch(revs)
			if len(revs) == 0 {
				// Git prints its usage, or reports an option it does not know.
				return plain(s, append([]string{"revert"}, args...)...)
			}
			commits, err := revertOrder(s, revs)
			if err != nil {
				return err
			}
			for i, c := range commits {
				err := revertOne(s, append(append([]string{"revert"}, flags...), c))
				if err != nil && i < len(commits)-1 {
					rest := make([]string, 0, len(commits)-i-1)
					for _, id := range commits[i+1:] {
						rest = append(rest, short(id))
					}
					fmt.Fprintf(s.opts.Err, "gitdrop: stopped at %s; still to revert: %s (after finishing this one, run gitdrop revert %s)\n",
						short(c), strings.Join(rest, " "), strings.Join(rest, " "))
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
}

// revertOne runs one revert that makes one commit, in a slot of its own.
func revertOne(s *session, args []string) error {
	req := schedule.CommitRequest{RepositoryID: s.id, Now: s.now, NotBefore: s.floorAfter("HEAD")}
	return scheduledCommit(s, scheduled{
		req: req, kind: state.KindRevert,
		build: func(slot time.Time) ([]string, []string) { return args, git.DateEnv(slot) },
	})
}

// splitRevs separates a command's options, with their values, from its
// other arguments, the revisions.
func splitRevs(args []string, o cmdOpts) (flags, revs []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return flags, append(revs, args[i+1:]...)
		case strings.HasPrefix(a, "-") && a != "-": // a lone "-" is a revision
			flags = append(flags, a)
			if takesNext(a, o) && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		default:
			revs = append(revs, a)
		}
	}
	return flags, revs
}

// previousBranch returns revs with "-", which merge, cherry-pick and revert
// read as the branch checked out before, spelled @{-1}.
func previousBranch(revs []string) []string {
	out := slices.Clone(revs)
	for i, r := range out {
		if r == "-" {
			out[i] = "@{-1}"
		}
	}
	return out
}

// takesNext reports whether option a takes the next argument as its value,
// as Git reads it: a long option in o.long (or a prefix of one, unless
// o.exact) with no "=", or a cluster whose first letter in o.vals is its
// last (except -S[<keyid>], whose value is optional; before the end, the
// rest of the cluster is the value).
func takesNext(a string, o cmdOpts) bool {
	if name, ok := strings.CutPrefix(a, "--"); ok {
		return !strings.Contains(name, "=") && slices.ContainsFunc(o.long, func(l string) bool {
			return l == name || !o.exact && strings.HasPrefix(l, name)
		})
	}
	for j := 1; j < len(a); j++ {
		if strings.IndexByte(o.vals, a[j]) >= 0 {
			return j == len(a)-1 && a[j] != 'S'
		}
	}
	return false
}

// revertOrder lists the commits git revert would revert, in its order: the
// commits named, in the order given, or, when a range is given, every commit
// in it, newest first.
func revertOrder(s *session, revs []string) ([]string, error) {
	args := []string{"rev-list", "--no-walk=unsorted"}
	for _, r := range revs {
		if strings.Contains(r, "..") || strings.HasPrefix(r, "^") {
			args = []string{"rev-list"} // a range: git walks it
			break
		}
	}
	res, err := s.opts.Git.Run(s.ctx, s.repo.Root, append(append(args, revs...), "--")...)
	if err != nil {
		return nil, GitError("cannot list the commits to revert", err)
	}
	ids := strings.Fields(string(res.Stdout))
	if len(ids) == 0 {
		return nil, UnsupportedError("there is nothing to revert in " + strings.Join(revs, " "))
	}
	return ids, nil
}

func newPullCommand(opts Options) *cobra.Command {
	return wrapper(opts, "pull", "Pull, dating a merge commit after both sides",
		`Run git pull. When the pull creates a merge commit it is dated no earlier than
the branch tip, so local commits scheduled for later stay in order. When the
pull rebases, replayed commits keep their author dates; the queue follows them.`,
		func(s *session, args []string) error {
			if pullRebases(s, args) {
				return plain(s, append([]string{"pull"}, args...)...)
			}
			when := later(s.now, s.floorAfter("HEAD"))
			return runRecorded(s, state.KindMerge, "gitdrop pull", git.DateEnv(when), append([]string{"pull"}, args...)...)
		})
}

// pullRebases reports whether git pull with args would rebase rather than merge.
func pullRebases(s *session, args []string) bool {
	at, val, hasVal := lastOpt(args, 'r', "rebase", pullValues)
	no, _, _ := lastOpt(args, 0, "no-rebase", pullValues)
	switch {
	case no > at:
		return false
	case at >= 0 && !hasVal:
		return true
	case at >= 0:
		// Git's false values for an option's argument; anything else
		// (true, merges, interactive, ...) rebases.
		switch strings.ToLower(val) {
		case "", "false", "no", "off", "0":
			return false
		}
		return true
	}
	for _, key := range []string{"branch." + s.repo.Branch + ".rebase", "pull.rebase"} {
		if v, ok, _ := git.ConfigGet(s.ctx, s.opts.Git, s.repo.Root, key); ok {
			switch strings.ToLower(v) {
			case "true", "merges", "m", "interactive", "i", "1", "yes", "on":
				return true
			default:
				return false
			}
		}
	}
	return false
}
