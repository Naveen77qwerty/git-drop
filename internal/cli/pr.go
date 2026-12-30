package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/queue"
	"github.com/Naveen77qwerty/git-drop/internal/schedule"
	"github.com/Naveen77qwerty/git-drop/internal/state"
	"github.com/spf13/cobra"
)

func newPRCommand(opts Options) *cobra.Command {
	pr := &cobra.Command{
		Use:   "pr",
		Short: "Local pull requests: propose, review and merge branches on this machine",
		Long: `Keep pull requests locally: propose merging one branch into another, review
the commits and the diff, discuss them, and merge with a merge commit, a
squash, or a rebase. Everything stays on this machine (in gitdrop's state);
merges create commits with scheduled dates like any other gitdrop commit.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	pr.AddCommand(newPRCreate(opts), newPRList(opts), newPRView(opts), newPRDiff(opts),
		newPRCheckout(opts), newPRComment(opts), newPREdit(opts), newPRState(opts, "close"),
		newPRState(opts, "reopen"), newPRMerge(opts))
	return pr
}

func parsePRNumber(arg string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(arg, "#"))
	if err != nil || n < 1 {
		return 0, UsageError(fmt.Sprintf("not a pull request number: %q", arg))
	}
	return n, nil
}

// updatePRs loads the pull requests, runs fn and saves them, under the lock.
func updatePRs(s *session, fn func(p *state.PRs) error) error {
	return s.locked(func(st *state.Store) error {
		p, err := st.LoadPRs(s.id)
		if err != nil {
			return err
		}
		if err := fn(&p); err != nil {
			return err
		}
		return st.SavePRs(s.id, p)
	})
}

func loadPR(s *session, n int) (state.PR, error) {
	var pr state.PR
	err := s.locked(func(st *state.Store) error {
		p, err := st.LoadPRs(s.id)
		if err != nil {
			return err
		}
		i := p.Find(n)
		if i < 0 {
			return UnsupportedError(fmt.Sprintf("there is no pull request #%d", n))
		}
		pr = p.PRs[i]
		return nil
	})
	return pr, err
}

// aheadBehind returns how many commits head has that base lacks, and the reverse.
func aheadBehind(s *session, base, head string) (ahead, behind int, err error) {
	res, err := s.opts.Git.Run(s.ctx, s.repo.Root, "rev-list", "--left-right", "--count", base+"..."+head)
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(string(res.Stdout))
	if len(f) != 2 {
		return 0, 0, fmt.Errorf("git rev-list: unexpected output %q", res.Stdout)
	}
	behind, _ = strconv.Atoi(f[0])
	ahead, _ = strconv.Atoi(f[1])
	return ahead, behind, nil
}

func newPRCreate(opts Options) *cobra.Command {
	var head, base, title, body string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Propose merging a branch (default: the current one) into another",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			if head == "" {
				if head = s.repo.Branch; head == "" {
					return UnsupportedError("HEAD is detached; name the branch to propose with --head")
				}
			}
			if base == "" {
				remotes, _ := git.Remotes(s.ctx, s.opts.Git, s.repo.Root)
				base = git.DefaultBranch(s.ctx, s.opts.Git, s.repo.Root, queue.DefaultRemote(remotes), "")
				if base == "" || base == head {
					return UnsupportedError("cannot tell which branch to merge into; name it with --base")
				}
			}
			for _, b := range []string{head, base} {
				if !git.BranchExists(s.ctx, s.opts.Git, s.repo.Root, b) {
					return UnsupportedError(fmt.Sprintf("no local branch %q", b))
				}
			}
			if head == base {
				return UnsupportedError("a pull request needs two different branches")
			}
			ahead, _, err := aheadBehind(s, base, head)
			if err != nil {
				return GitError("cannot compare the branches", err)
			}
			if ahead == 0 {
				return UnsupportedError(fmt.Sprintf("%s has no commits that %s does not already have", head, base))
			}
			if title == "" {
				title = head
				if ahead == 1 {
					if c, err := git.ReadCommit(s.ctx, s.opts.Git, s.repo.Root, head); err == nil {
						title = c.Subject
					}
				}
			}
			email, err := s.email()
			if err != nil {
				return err
			}
			var created state.PR
			err = updatePRs(s, func(p *state.PRs) error {
				for _, pr := range p.PRs {
					if pr.State == state.PROpen && pr.Head == head && pr.Base == base {
						return UnsupportedError(fmt.Sprintf("pull request #%d already proposes %s -> %s", pr.Number, head, base))
					}
				}
				created = state.PR{Number: p.Next, Title: title, Body: body, Head: head, Base: base,
					State: state.PROpen, Author: email, CreatedAt: s.now, UpdatedAt: s.now}
				p.PRs = append(p.PRs, created)
				p.Next++
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created pull request #%d: %s -> %s (%s): %s\n",
				created.Number, head, base, plural(ahead, "commit", "commits"), title)
			return nil
		},
	}
	cmd.Flags().StringVar(&head, "head", "", "branch to merge (default: the current branch)")
	cmd.Flags().StringVar(&base, "base", "", "branch to merge into (default: the main branch)")
	cmd.Flags().StringVarP(&title, "title", "t", "", "title (default: the only commit's subject, or the branch name)")
	cmd.Flags().StringVarP(&body, "body", "m", "", "description")
	return cmd
}

func newPRList(opts Options) *cobra.Command {
	var which string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List pull requests",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch which {
			case "open", "merged", "closed", "all":
			default:
				return UsageError(fmt.Sprintf("--state must be open, merged, closed or all, got %q", which))
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			var all state.PRs
			if err := s.locked(func(st *state.Store) error {
				var err error
				all, err = st.LoadPRs(s.id)
				return err
			}); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			shown := 0
			for _, pr := range all.PRs {
				if which != "all" && string(pr.State) != which {
					continue
				}
				shown++
				counts := ""
				if pr.State == state.PROpen {
					if ahead, behind, err := aheadBehind(s, pr.Base, pr.Head); err == nil {
						counts = fmt.Sprintf("+%d -%d", ahead, behind)
					} else {
						counts = "(branch missing)"
					}
				}
				fmt.Fprintf(w, "#%-3d %-7s %s -> %s  %s  %s\n", pr.Number, pr.State, pr.Head, pr.Base, counts, pr.Title)
			}
			switch {
			case shown > 0:
			case which == "all":
				fmt.Fprintln(w, "No pull requests")
			default:
				fmt.Fprintf(w, "No %s pull requests\n", which)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&which, "state", "open", "open, merged, closed or all")
	return cmd
}

func newPRView(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:   "view <number>",
		Short: "Show a pull request: its commits, files, mergeability and comments",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := parsePRNumber(args[0])
			if err != nil {
				return err
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			pr, err := loadPR(s, n)
			if err != nil {
				return err
			}
			printPR(cmd.OutOrStdout(), s, pr)
			return nil
		},
	}
}

func printPR(w io.Writer, s *session, pr state.PR) {
	fmt.Fprintf(w, "#%d %s\n", pr.Number, pr.Title)
	fmt.Fprintf(w, "%s: %s -> %s, opened by %s on %s\n", pr.State, pr.Head, pr.Base, pr.Author, s.fmtTime(pr.CreatedAt))
	if pr.Body != "" {
		fmt.Fprintf(w, "\n%s\n", pr.Body)
	}
	switch pr.State {
	case state.PRMerged:
		fmt.Fprintf(w, "\nMerged into %s on %s as %s (%s)\n", pr.Base, s.fmtTime(*pr.MergedAt), short(pr.MergeCommit), pr.MergeMethod)
	case state.PROpen:
		ahead, behind, err := aheadBehind(s, pr.Base, pr.Head)
		if err != nil {
			fmt.Fprintln(w, "\nA branch of this pull request no longer exists")
			break
		}
		fmt.Fprintf(w, "\n%s ahead of %s, %s behind\n", plural(ahead, "commit", "commits"), pr.Base, plural(behind, "commit", "commits"))
		if res, err := git.MergeTree(s.ctx, s.opts.Git, s.repo.Root, "", pr.Base, pr.Head); err == nil {
			if res.Clean {
				fmt.Fprintln(w, "Merges cleanly")
			} else {
				fmt.Fprintf(w, "Conflicts in: %s\n", strings.Join(res.Conflicts, ", "))
			}
		}
		if commits, err := git.Log(s.ctx, s.opts.Git, s.repo.Root, "--topo-order", "--reverse", pr.Head, "--not", pr.Base); err == nil {
			fmt.Fprintln(w, "\nCommits:")
			for _, c := range commits {
				fmt.Fprintf(w, "  %s  %-22s %s\n", short(c.ID), s.fmtTime(c.Latest()), c.Subject)
			}
		}
		if res, err := s.opts.Git.Run(s.ctx, s.repo.Root, "diff", "--stat", pr.Base+"..."+pr.Head); err == nil && len(res.Stdout) > 0 {
			fmt.Fprintf(w, "\nFiles:\n%s", res.Stdout)
		}
	}
	if len(pr.Comments) > 0 {
		fmt.Fprintln(w, "\nComments:")
		for _, c := range pr.Comments {
			fmt.Fprintf(w, "  %s on %s:\n", c.Author, s.fmtTime(c.At))
			for _, line := range strings.Split(c.Body, "\n") {
				fmt.Fprintf(w, "    %s\n", line)
			}
		}
	}
}

func newPRDiff(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:                "diff <number> [git diff options]",
		Short:              "Show a pull request's changes (git diff base...head)",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if hasAny(args, "-h", "--help") {
				return cmd.Help()
			}
			// The number is the first argument that is not an option.
			at := -1
			for i, a := range args {
				if !strings.HasPrefix(a, "-") {
					at = i
					break
				}
			}
			if at < 0 {
				return UsageError("name the pull request: gitdrop pr diff <number>")
			}
			n, err := parsePRNumber(args[at])
			if err != nil {
				return err
			}
			args = append(append([]string{}, args[:at]...), args[at+1:]...)
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			pr, err := loadPR(s, n)
			if err != nil {
				return err
			}
			rng := []string{pr.Base + "..." + pr.Head}
			if pr.State == state.PRMerged {
				rng = mergedRange(pr)
			}
			// The range goes first, as in git diff base...head <args>, so a
			// path after it needs no "--" and is never read as a revision.
			code, err := s.rawRun(nil, append(append([]string{"diff"}, rng...), args...)...)
			if err != nil {
				return err
			}
			return ExitStatus(code)
		},
	}
}

// mergedRange is what a merged pull request changed in its base.
func mergedRange(pr state.PR) []string {
	if pr.BaseCommit != "" {
		return []string{pr.BaseCommit, pr.MergeCommit}
	}
	return []string{pr.MergeCommit + "^", pr.MergeCommit}
}

func newPRCheckout(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:   "checkout <number>",
		Short: "Switch to a pull request's branch",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := parsePRNumber(args[0])
			if err != nil {
				return err
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			pr, err := loadPR(s, n)
			if err != nil {
				return err
			}
			code, err := s.rawRun(nil, "switch", pr.Head)
			if err != nil {
				return err
			}
			return ExitStatus(code)
		},
	}
}

func newPRComment(opts Options) *cobra.Command {
	var body string
	cmd := &cobra.Command{
		Use:   "comment <number> -m <text>",
		Short: "Add a comment to a pull request",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(body) == "" {
				return UsageError("give the comment with -m")
			}
			n, err := parsePRNumber(args[0])
			if err != nil {
				return err
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			email, err := s.email()
			if err != nil {
				return err
			}
			err = updatePRs(s, func(p *state.PRs) error {
				i := p.Find(n)
				if i < 0 {
					return UnsupportedError(fmt.Sprintf("there is no pull request #%d", n))
				}
				p.PRs[i].Comments = append(p.PRs[i].Comments, state.Comment{Author: email, At: s.now, Body: body})
				p.PRs[i].UpdatedAt = s.now
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Commented on pull request #%d\n", n)
			return nil
		},
	}
	cmd.Flags().StringVarP(&body, "message", "m", "", "comment text")
	return cmd
}

func newPREdit(opts Options) *cobra.Command {
	var title, body, base string
	cmd := &cobra.Command{
		Use:   "edit <number>",
		Short: "Change a pull request's title, description or base branch",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := parsePRNumber(args[0])
			if err != nil {
				return err
			}
			if title == "" && body == "" && base == "" && !cmd.Flags().Changed("body") {
				return UsageError("nothing to change: give --title, --body or --base")
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			if base != "" && !git.BranchExists(s.ctx, s.opts.Git, s.repo.Root, base) {
				return UnsupportedError(fmt.Sprintf("no local branch %q", base))
			}
			err = updatePRs(s, func(p *state.PRs) error {
				i := p.Find(n)
				if i < 0 {
					return UnsupportedError(fmt.Sprintf("there is no pull request #%d", n))
				}
				pr := &p.PRs[i]
				if pr.State != state.PROpen {
					return UnsupportedError(fmt.Sprintf("pull request #%d is %s", n, pr.State))
				}
				if title != "" {
					pr.Title = title
				}
				if cmd.Flags().Changed("body") {
					pr.Body = body
				}
				if base != "" {
					if base == pr.Head {
						return UnsupportedError("the base cannot be the pull request's own branch")
					}
					pr.Base = base
				}
				pr.UpdatedAt = s.now
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated pull request #%d\n", n)
			return nil
		},
	}
	cmd.Flags().StringVarP(&title, "title", "t", "", "new title")
	cmd.Flags().StringVarP(&body, "body", "m", "", "new description")
	cmd.Flags().StringVar(&base, "base", "", "new base branch")
	return cmd
}

func newPRState(opts Options, verb string) *cobra.Command {
	short := "Close a pull request without merging it"
	if verb == "reopen" {
		short = "Reopen a closed pull request"
	}
	return &cobra.Command{
		Use:   verb + " <number>",
		Short: short,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := parsePRNumber(args[0])
			if err != nil {
				return err
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			err = updatePRs(s, func(p *state.PRs) error {
				i := p.Find(n)
				if i < 0 {
					return UnsupportedError(fmt.Sprintf("there is no pull request #%d", n))
				}
				pr := &p.PRs[i]
				switch {
				case verb == "close" && pr.State != state.PROpen:
					return UnsupportedError(fmt.Sprintf("pull request #%d is %s, not open", n, pr.State))
				case verb == "close":
					pr.State = state.PRClosed
					pr.HeadCommit, _ = git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, pr.Head)
				case pr.State != state.PRClosed:
					return UnsupportedError(fmt.Sprintf("pull request #%d is %s, not closed", n, pr.State))
				case !git.BranchExists(s.ctx, s.opts.Git, s.repo.Root, pr.Head):
					return UnsupportedError(fmt.Sprintf("branch %s no longer exists", pr.Head))
				default:
					pr.State = state.PROpen
				}
				pr.UpdatedAt = s.now
				return nil
			})
			if err != nil {
				return err
			}
			past := map[string]string{"close": "Closed", "reopen": "Reopened"}[verb]
			fmt.Fprintf(cmd.OutOrStdout(), "%s pull request #%d\n", past, n)
			return nil
		},
	}
}

func newPRMerge(opts Options) *cobra.Command {
	var squash, rebase, mergeCommit, deleteBranch bool
	var message string
	cmd := &cobra.Command{
		Use:   "merge <number> [--merge | --squash | --rebase]",
		Short: "Merge a pull request into its base branch",
		Long: `Merge a pull request without checking anything out, the way a hosting service
does on its server: the result is computed in Git's object store and the base
branch is moved to it (fast-forwarded in place if it is checked out).

  --merge   a merge commit (default); merge commits never count
  --squash  one commit with all the changes; takes a slot from the schedule
  --rebase  the commits replayed onto the base, keeping their scheduled times

A pull request with conflicts is refused; nothing changes.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := parsePRNumber(args[0])
			if err != nil {
				return err
			}
			method := "merge"
			switch {
			case boolCount(squash, rebase, mergeCommit) > 1:
				return UsageError("choose one of --merge, --squash and --rebase")
			case squash:
				method = "squash"
			case rebase:
				method = "rebase"
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			return mergePR(cmd.OutOrStdout(), s, n, method, message, deleteBranch)
		},
	}
	cmd.Flags().BoolVar(&mergeCommit, "merge", false, "create a merge commit (default)")
	cmd.Flags().BoolVar(&squash, "squash", false, "squash into one commit")
	cmd.Flags().BoolVar(&rebase, "rebase", false, "replay the commits onto the base")
	cmd.Flags().BoolVarP(&deleteBranch, "delete-branch", "d", false, "delete the head branch after merging")
	cmd.Flags().StringVarP(&message, "message", "m", "", "message for the merge or squash commit")
	return cmd
}

func boolCount(bs ...bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

func mergePR(w io.Writer, s *session, n int, method, message string, deleteBranch bool) error {
	pr, err := loadPR(s, n)
	if err != nil {
		return err
	}
	if pr.State != state.PROpen {
		return UnsupportedError(fmt.Sprintf("pull request #%d is %s", n, pr.State))
	}
	baseTip, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/heads/"+pr.Base)
	if err != nil {
		return UnsupportedError(fmt.Sprintf("base branch %s no longer exists", pr.Base))
	}
	headTip, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/heads/"+pr.Head)
	if err != nil {
		return UnsupportedError(fmt.Sprintf("branch %s no longer exists", pr.Head))
	}

	// Sync first so commits made earlier keep their own labels.
	var since int64
	if err := s.withQueue(func(_ *state.Store, q *state.Queue, _ queue.Snapshot) error {
		since = q.NextSeq
		return nil
	}); err != nil {
		return err
	}

	var newTip string
	var slot reservation // a squash's slot, held until its commit is on the base
	defer slot.release(s)
	kind := state.KindMerge
	if merged, _ := git.IsAncestor(s.ctx, s.opts.Git, s.repo.Root, headTip, baseTip); merged {
		newTip = baseTip // already in the base: just record it
	} else {
		switch method {
		case "merge":
			newTip, err = prMergeCommit(s, pr, baseTip, headTip, message)
		case "squash":
			kind = state.KindSquash
			newTip, err = prSquash(s, pr, baseTip, headTip, message, &slot)
		case "rebase":
			kind = state.KindRebase
			newTip, err = prRebase(s, pr, baseTip, headTip)
		}
		if err != nil {
			return err
		}
		if err := advanceBranch(s, pr.Base, baseTip, newTip, n); err != nil {
			return err
		}
	}

	made, err := s.madeBetween(baseTip, newTip)
	if err != nil {
		return err
	}
	if err := s.withQueue(func(st *state.Store, q *state.Queue, _ queue.Snapshot) error {
		// The squash's reservation becomes its commit's entry.
		if err := slot.end(s, st, q, newTip); err != nil {
			return err
		}
		if newTip != baseTip {
			if err := s.claimNew(q, pr.Base, baseTip, newTip, kind == state.KindMerge); err != nil {
				return err
			}
		}
		// Only the merge's commits: another terminal may commit meanwhile.
		tagMade(q, since, made, kind, fmt.Sprintf("pull request #%d", n), n)
		return nil
	}); err != nil {
		return err
	}
	err = updatePRs(s, func(p *state.PRs) error {
		i := p.Find(n)
		if i < 0 {
			return UnsupportedError(fmt.Sprintf("there is no pull request #%d", n))
		}
		t := s.now
		p.PRs[i].State, p.PRs[i].MergedAt, p.PRs[i].MergeMethod = state.PRMerged, &t, method
		p.PRs[i].MergeCommit, p.PRs[i].BaseCommit, p.PRs[i].HeadCommit = newTip, baseTip, headTip
		p.PRs[i].UpdatedAt = s.now
		return nil
	})
	if err != nil {
		return err
	}
	note := ""
	if !slot.moved.IsZero() {
		note = fmt.Sprintf(", scheduled for %s: today is full", s.fmtTime(slot.moved))
	}
	fmt.Fprintf(w, "Merged pull request #%d into %s as %s (%s)%s\n", n, pr.Base, short(newTip), method, note)
	if deleteBranch {
		return deletePRBranch(w, s, pr, headTip)
	}
	return nil
}

func conflictError(pr state.PR, what string, files []string) error {
	return WithHint(UnsupportedError(fmt.Sprintf("%s conflicts with %s in: %s", what, pr.Base, strings.Join(files, ", "))),
		fmt.Sprintf("bring the branch up to date (`gitdrop switch %s && gitdrop merge %s`), resolve, commit, then merge again", pr.Head, pr.Base))
}

func prMergeCommit(s *session, pr state.PR, baseTip, headTip, message string) (string, error) {
	res, err := git.MergeTree(s.ctx, s.opts.Git, s.repo.Root, "", baseTip, headTip)
	if err != nil {
		return "", GitError("cannot compute the merge", err)
	}
	if !res.Clean {
		return "", conflictError(pr, "pull request #"+strconv.Itoa(pr.Number), res.Conflicts)
	}
	if message == "" {
		message = fmt.Sprintf("Merge pull request #%d from %s\n\n%s", pr.Number, pr.Head, pr.Title)
	}
	when := later(s.now, s.floorAfter(baseTip, headTip))
	id, err := git.CommitTree(s.ctx, s.opts.Git, s.repo.Root, res.Tree, []string{baseTip, headTip}, message, git.DateEnv(when))
	if err != nil {
		return "", GitError("cannot create the merge commit", err)
	}
	return id, nil
}

func prSquash(s *session, pr state.PR, baseTip, headTip, message string, hold *reservation) (string, error) {
	res, err := git.MergeTree(s.ctx, s.opts.Git, s.repo.Root, "", baseTip, headTip)
	if err != nil {
		return "", GitError("cannot compute the merge", err)
	}
	if !res.Clean {
		return "", conflictError(pr, "pull request #"+strconv.Itoa(pr.Number), res.Conflicts)
	}
	// The base already has every change (say, a squash killed after it moved
	// the base): there is nothing to squash, so no empty commit.
	if t, err := s.opts.Git.Run(s.ctx, s.repo.Root, "rev-parse", "--verify", baseTip+"^{tree}"); err == nil && strings.TrimSpace(string(t.Stdout)) == res.Tree {
		return baseTip, nil
	}
	if message == "" {
		var b strings.Builder
		fmt.Fprintf(&b, "%s (#%d)\n", pr.Title, pr.Number)
		if pr.Body != "" {
			fmt.Fprintf(&b, "\n%s\n", pr.Body)
		}
		if commits, err := git.Log(s.ctx, s.opts.Git, s.repo.Root, "--topo-order", "--reverse", headTip, "--not", baseTip); err == nil && len(commits) > 1 {
			b.WriteString("\n")
			for _, c := range commits {
				fmt.Fprintf(&b, "* %s\n", c.Subject)
			}
		}
		message = strings.TrimRight(b.String(), "\n")
	}
	// The squashed commit is new work: it takes a slot like gitdrop commit,
	// reserved (as gitdrop commit does) until the commit is on the base, so
	// another command does not take it meanwhile.
	email, err := s.email()
	if err != nil {
		return "", err
	}
	var slot time.Time
	err = s.withQueue(func(st *state.Store, q *state.Queue, _ queue.Snapshot) error {
		items, err := s.usage(*q)
		if err != nil {
			return err
		}
		a, err := schedule.Allocate(schedule.CommitRequest{RepositoryID: s.id, Now: s.now, NotBefore: s.floorAfter(baseTip)}, items, s.policy())
		if err != nil {
			return scheduleError(err)
		}
		slot = a.ScheduledAt
		e := q.Append(state.Entry{
			Kind: state.KindSquash, State: state.EntryReserved, Branch: pr.Base,
			Key:         state.Key{Email: strings.ToLower(email), AuthorUnix: slot.Unix()},
			ScheduledAt: slot, Reason: string(a.Reason), PR: pr.Number,
			PID: os.Getpid(), CreatedAt: s.now, UpdatedAt: s.now,
		})
		f, err := st.HoldReservation(s.id, e.Seq)
		if err != nil {
			return StateError("cannot lock the reservation", err)
		}
		hold.seq, hold.hold = e.Seq, f
		if a.Reason == schedule.ReasonOverflow {
			hold.moved = slot
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	id, err := git.CommitTree(s.ctx, s.opts.Git, s.repo.Root, res.Tree, []string{baseTip}, message, git.DateEnv(slot))
	if err != nil {
		return "", GitError("cannot create the squashed commit", err)
	}
	return id, nil
}

// reservation is a slot reserved in the queue, with the lock that tells
// other processes it is still in use.
type reservation struct {
	seq  int64
	hold *os.File
	// moved is the slot when today was full and it went to a later day.
	moved time.Time
}

// end releases the reservation within a queue update. With commit, the
// reserved entry becomes that commit's (unless the queue already holds it);
// without, it is canceled.
func (r *reservation) end(s *session, st *state.Store, q *state.Queue, commit string) error {
	if r.hold == nil {
		return nil
	}
	st.DropReservation(s.id, r.seq, r.hold)
	r.hold = nil
	i := findSeq(*q, r.seq)
	if i < 0 || q.Entries[i].State != state.EntryReserved {
		return nil
	}
	e := &q.Entries[i]
	e.State, e.PID, e.UpdatedAt = state.EntryCanceled, 0, s.now
	if commit == "" || slices.ContainsFunc(q.Entries, func(o state.Entry) bool { return o.State == state.EntryQueued && o.CommitID == commit }) {
		return nil
	}
	c, err := git.ReadCommit(s.ctx, s.opts.Git, s.repo.Root, commit)
	if err != nil {
		return GitError("cannot read the squashed commit", err)
	}
	e.State, e.CommitID, e.Key, e.ScheduledAt = state.EntryQueued, c.ID, queue.KeyOf(c), c.Latest().UTC()
	return nil
}

// release ends the reservation if it is still held (the merge failed).
func (r *reservation) release(s *session) {
	if r.hold == nil {
		return
	}
	if err := s.withQueue(func(st *state.Store, q *state.Queue, _ queue.Snapshot) error {
		return r.end(s, st, q, "")
	}); err != nil {
		s.locked(func(st *state.Store) error { st.DropReservation(s.id, r.seq, r.hold); return nil })
	}
}

func prRebase(s *session, pr state.PR, baseTip, headTip string) (string, error) {
	// Like git rebase, skip commits whose change the base already has (say,
	// from a rebase killed after it moved the base).
	commits, err := git.Log(s.ctx, s.opts.Git, s.repo.Root, "--topo-order", "--reverse", "--cherry-pick", "--right-only", baseTip+"..."+headTip)
	if err != nil {
		return "", GitError("cannot list the pull request's commits", err)
	}
	tip := baseTip
	for _, c := range commits {
		if len(c.Parents) > 1 {
			return "", UnsupportedError(fmt.Sprintf("pull request #%d contains a merge commit (%s); use --merge or --squash", pr.Number, short(c.ID)))
		}
		// A root commit (an orphan branch) adds its whole tree.
		parent := ""
		if len(c.Parents) == 1 {
			parent = c.Parents[0]
		} else if parent, err = emptyBase(s); err != nil {
			return "", GitError("cannot replay "+short(c.ID), err)
		}
		res, err := git.MergeTree(s.ctx, s.opts.Git, s.repo.Root, parent, tip, c.ID)
		if err != nil {
			return "", GitError("cannot replay "+short(c.ID), err)
		}
		if !res.Clean {
			return "", conflictError(pr, "commit "+short(c.ID)+" ("+c.Subject+")", res.Conflicts)
		}
		msg, err := git.RawMessage(s.ctx, s.opts.Git, s.repo.Root, c.ID)
		if err != nil {
			return "", GitError("cannot read "+short(c.ID), err)
		}
		// Keep the author line (so the copy counts once with the original)
		// and the scheduled time, unless the commit it now builds on is later.
		committer := later(c.Latest(), s.floorAfter(tip))
		env := []string{
			"GIT_AUTHOR_NAME=" + c.Author.Name, "GIT_AUTHOR_EMAIL=" + c.Author.Email,
			"GIT_AUTHOR_DATE=" + git.FormatDate(c.AuthorDate), "GIT_COMMITTER_DATE=" + git.FormatDate(committer),
		}
		if tip, err = git.CommitTree(s.ctx, s.opts.Git, s.repo.Root, res.Tree, []string{tip}, strings.TrimRight(msg, "\n"), env); err != nil {
			return "", GitError("cannot replay "+short(c.ID), err)
		}
	}
	return tip, nil
}

// emptyBase is a commit with an empty tree, the merge base for replaying a
// root commit: before Git 2.45, merge-tree takes only a commit as the base.
func emptyBase(s *session) (string, error) {
	res, err := s.opts.Git.Run(s.ctx, s.repo.Root, "hash-object", "-w", "-t", "tree", os.DevNull)
	if err != nil {
		return "", err
	}
	return git.CommitTree(s.ctx, s.opts.Git, s.repo.Root, strings.TrimSpace(string(res.Stdout)), nil, "empty", nil)
}

// advanceBranch moves branch from old to new: a fast-forward in the working
// tree that has it checked out (so files and index follow), or a
// compare-and-swap ref update if no working tree has it.
func advanceBranch(s *session, branch, old, new string, pr int) error {
	wts, err := git.Worktrees(s.ctx, s.opts.Git, s.repo.Root)
	if err != nil {
		return GitError("cannot list working trees", err)
	}
	for _, wt := range wts {
		if wt.Branch != branch {
			continue
		}
		// --no-squash --commit override branch.<name>.mergeOptions, with
		// which Git would only stage the change and leave the branch put.
		if _, err := s.opts.Git.Run(s.ctx, wt.Path, "merge", "--ff-only", "--no-squash", "--commit", "--quiet", new); err != nil {
			var ce *git.CommandError
			detail := err.Error()
			if errors.As(err, &ce) {
				detail = ce.Stderr
			}
			return WithHint(UnsupportedError(fmt.Sprintf("cannot update %s in %s: %s", branch, wt.Path, detail)),
				"commit or stash the local changes there, then merge again")
		}
		return nil
	}
	// git branch -f, unlike update-ref, refuses a branch that a working tree
	// is rebasing or bisecting: that working tree's HEAD is detached, so the
	// loop above does not see it, and moving the branch under the rebase
	// would lose the merge or the rebase.
	if cur, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/heads/"+branch); err != nil || cur != old {
		return UnsupportedError(fmt.Sprintf("cannot move %s: it changed meanwhile", branch))
	}
	if _, err := s.opts.Git.Run(s.ctx, s.repo.Root, "branch", "-f", branch, new); err != nil {
		return WithHint(UnsupportedError(fmt.Sprintf("cannot move %s: %s", branch, gitSaid(err))),
			"finish or abort the rebase (or bisect) there, then merge again")
	}
	return nil
}

// deletePRBranch deletes the pull request's branch, unless it moved past
// merged, the tip that was merged: its new commits are in no other branch.
// shortcut: a commit made between this check and git branch -D is still lost.
func deletePRBranch(w io.Writer, s *session, pr state.PR, merged string) error {
	if cur, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/heads/"+pr.Head); err == nil && cur != merged {
		fmt.Fprintf(w, "Kept branch %s: it gained commits since the merge started\n", pr.Head)
		return nil
	}
	wts, err := git.Worktrees(s.ctx, s.opts.Git, s.repo.Root)
	if err != nil {
		return GitError("cannot list working trees", err)
	}
	for _, wt := range wts {
		if wt.Branch != pr.Head {
			continue
		}
		if wt.Path != s.repo.Root {
			fmt.Fprintf(w, "Kept branch %s: it is checked out in %s\n", pr.Head, wt.Path)
			return nil
		}
		// Git cannot switch this working tree to a base checked out elsewhere.
		for _, other := range wts {
			if other.Branch == pr.Base {
				fmt.Fprintf(w, "Kept branch %s: it is checked out here, and %s is checked out in %s\n", pr.Head, pr.Base, other.Path)
				return nil
			}
		}
		if _, err := s.opts.Git.Run(s.ctx, s.repo.Root, "switch", "--quiet", pr.Base); err != nil {
			return GitError("cannot leave "+pr.Head+" to delete it", err)
		}
	}
	if _, err := s.opts.Git.Run(s.ctx, s.repo.Root, "branch", "-D", pr.Head); err != nil {
		return GitError("cannot delete "+pr.Head, err)
	}
	fmt.Fprintf(w, "Deleted branch %s\n", pr.Head)
	return nil
}
