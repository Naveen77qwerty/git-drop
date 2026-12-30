package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/queue"
	"github.com/Naveen77qwerty/git-drop/internal/state"
	"github.com/spf13/cobra"
)

// leaseBare marks --force-with-lease given without a value. A ref name cannot
// contain "*", so it never collides with a real <ref>[:<expect>] value.
const leaseBare = "*"

type pushFlags struct {
	all, allDue, dryRun, setUpstream, quiet, verbose, noVerify, forceIfIncludes, force bool
	// Options only git push itself handles: a push with one of them runs
	// as git push (see pushNative).
	tags, del, mirror, prune, atomic bool
	lease                            string
	// pass holds git push options gitdrop does not act on (-o, --follow-tags,
	// --porcelain, --progress, --thin, -4, ...), passed to git push as given
	// and in the order given, so a later one overrides an earlier negation.
	pass []string
	// onDiverge is what to do when the remote branch has commits the local
	// one does not; empty asks at a terminal and refuses elsewhere.
	onDiverge divergeChoice
	// retried is set on the second attempt at a lane, after a fetch or a
	// resolution, so a lane is never resolved twice.
	retried bool
}

// gitArgs returns the git push options these flags translate to.
func (f pushFlags) gitArgs() []string {
	var args []string
	add := func(on bool, opt string) {
		if on {
			args = append(args, opt)
		}
	}
	add(f.dryRun, "--dry-run")
	add(f.quiet, "--quiet")
	add(f.verbose, "--verbose")
	add(f.noVerify, "--no-verify")
	add(f.forceIfIncludes, "--force-if-includes")
	add(f.tags, "--tags")
	add(f.del, "--delete")
	add(f.mirror, "--mirror")
	add(f.prune, "--prune")
	add(f.atomic, "--atomic")
	switch f.lease {
	case "":
	case leaseBare:
		args = append(args, "--force-with-lease")
	default:
		args = append(args, "--force-with-lease="+f.lease)
	}
	return append(args, f.pass...)
}

// passFlag is a git push option gitdrop passes on unchanged: it appends the
// option, as given, to the pass list.
type passFlag struct {
	to    *[]string
	name  string
	value bool // takes a value (--recurse-submodules=check)
}

func (p passFlag) String() string { return "" }
func (p passFlag) Type() string {
	if p.value {
		return "string"
	}
	return "bool"
}
func (p passFlag) Set(v string) error {
	opt := "--" + p.name
	// An empty value stays attached (--exec=), or Git would take the next
	// argument for it; only --signed's value is optional.
	if p.value && (v != "" || p.name != "signed") {
		opt += "=" + v
	}
	*p.to = append(*p.to, opt)
	return nil
}

func newPushCommand(opts Options) *cobra.Command {
	var f pushFlags
	var rebase, merge, keepRemote bool
	var repo string
	cmd := &cobra.Command{
		Use:   "push [<remote> [<branch>...]]",
		Short: "Push each branch's due commits, oldest first, holding back the rest",
		Long: `Push the commits whose time has come. A branch's local commits leave in the
order they were made (first in, first out): gitdrop pushes the longest run of
due commits from the oldest, and stops at the first commit scheduled for
later. Nothing is rewritten; the remote simply receives fewer commits.

With no arguments the current branch is pushed to its upstream (or, for a new
branch, to origin under the same name); push.default=matching, current,
upstream and nothing change that as they do for git push. --all pushes every
branch; --all-due pushes every branch of every registered repository (for a
timer or cron job), but never creates a remote branch: a new branch waits for
an explicit push.

If the remote branch has commits yours does not (a teammate pushed, or you
amended or rebased pushed commits), gitdrop asks what to do: put yours on top
(--rebase, keeping your times), merge theirs in (--merge), keep theirs
(--keep-remote; yours are saved under refs/gitdrop/kept/), or overwrite theirs
(--force-with-lease). Without a terminal it refuses unless one is given. A
push the remote rejects is followed by a fetch, so a change made there since
the last fetch is caught the same way.

Pushes that are not of local branches (a tag, --tags, --delete, --mirror,
--prune, a <src>:<dst> refspec) run as git push. The pre-push guard that
gitdrop setup installs checks every commit they would send and refuses the
push if any is scheduled for later, so gitdrop refuses them when the guard is
not installed.`,
		Args: usageArgs(cobra.ArbitraryArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.force {
				return WithHint(SafetyError("plain --force is refused: it can overwrite work on the remote"),
					"use --force-with-lease (safe after an amend or rebase), or `gitdrop git push --force` for plain Git")
			}
			for _, c := range []struct {
				on     bool
				choice divergeChoice
			}{{rebase, divergeRebase}, {merge, divergeMerge}, {keepRemote, divergeKeepRemote}, {f.lease != "", divergeOverwrite}} {
				if !c.on {
					continue
				}
				if f.onDiverge != "" {
					return UsageError("choose one of --rebase, --merge, --keep-remote and --force-with-lease")
				}
				f.onDiverge = c.choice
			}
			if f.onDiverge == divergeOverwrite {
				f.onDiverge = "" // --force-with-lease overwrites on its own
			}
			if repo != "" && len(args) == 0 {
				args = []string{repo} // --repo is the <remote> argument; a given one wins
			}
			if f.allDue {
				if len(args) > 0 || f.all || f.native() {
					return UsageError("--all-due takes no other target")
				}
				return pushAllDue(opts, f)
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			return pushRepo(s, f, args)
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&f.all, "all", false, "push every branch of this repository")
	fl.BoolVar(&f.all, "branches", false, "same as --all")
	fl.StringVar(&repo, "repo", "", "the remote to push to, when no <remote> is given")
	fl.BoolVar(&f.allDue, "all-due", false, "push every registered repository (only to remote branches that exist)")
	fl.BoolVarP(&f.dryRun, "dry-run", "n", false, "show what would be pushed")
	fl.BoolVarP(&f.setUpstream, "set-upstream", "u", false, "make the remote branch the upstream of a new branch")
	fl.BoolVarP(&f.quiet, "quiet", "q", false, "pass --quiet to git push")
	fl.BoolVarP(&f.verbose, "verbose", "v", false, "pass --verbose to git push")
	fl.BoolVar(&f.noVerify, "no-verify", false, "pass --no-verify to git push (gitdrop push checks dates itself)")
	fl.BoolVar(&f.forceIfIncludes, "force-if-includes", false, "pass --force-if-includes to git push")
	fl.StringVar(&f.lease, "force-with-lease", "", "pass --force-with-lease[=<ref>[:<expect>]] to git push")
	fl.Lookup("force-with-lease").NoOptDefVal = leaseBare
	fl.VarP(passFlag{to: &f.pass, name: "push-option", value: true}, "push-option", "o", "pass a push option to the remote")
	fl.BoolVar(&rebase, "rebase", false, "if the remote has commits yours lacks, put yours on top (keeping their times)")
	fl.BoolVar(&merge, "merge", false, "if the remote has commits yours lacks, merge them in")
	fl.BoolVar(&keepRemote, "keep-remote", false, "if the remote has commits yours lacks, take the remote's (yours are saved)")
	fl.BoolVar(&f.tags, "tags", false, "push every tag (runs as git push, checked by the pre-push guard)")
	fl.VarPF(passFlag{to: &f.pass, name: "follow-tags"}, "follow-tags", "", "also push annotated tags on the due commits pushed").NoOptDefVal = "true"
	fl.BoolVarP(&f.del, "delete", "d", false, "delete the named refs on the remote (runs as git push)")
	fl.BoolVar(&f.mirror, "mirror", false, "make the remote's refs match this repository's (runs as git push)")
	fl.BoolVar(&f.prune, "prune", false, "delete remote branches that have no local counterpart (runs as git push)")
	fl.BoolVar(&f.atomic, "atomic", false, "update all refs on the remote or none (runs as git push)")
	fl.BoolVarP(&f.force, "force", "f", false, "refused: use --force-with-lease")
	fl.Lookup("force").Hidden = true
	// The rest of git push's options change nothing gitdrop decides.
	for _, o := range []struct {
		name, short string
		value       bool
	}{
		{"porcelain", "", false}, {"progress", "", false}, {"no-progress", "", false},
		{"thin", "", false}, {"no-thin", "", false}, {"verify", "", false},
		{"ipv4", "4", false}, {"ipv6", "6", false}, {"no-follow-tags", "", false},
		{"signed", "", true}, {"no-signed", "", false},
		{"recurse-submodules", "", true}, {"no-recurse-submodules", "", false},
		{"receive-pack", "", true}, {"exec", "", true}, {"no-push-option", "", false},
	} {
		flag := fl.VarPF(passFlag{to: &f.pass, name: o.name, value: o.value}, o.name, o.short, "passed to git push")
		if !o.value || o.name == "signed" {
			flag.NoOptDefVal = "true" // --signed alone means --signed=true
		}
	}
	return cmd
}

// pushRepo pushes the selected lanes of one repository.
func pushRepo(s *session, f pushFlags, args []string) error {
	snap, _, err := s.sync()
	if err != nil {
		return err
	}
	var remote string
	if len(args) > 0 {
		remote = args[0]
	}
	var lanes []queue.Lane
	var mode string // push.default, read for a push that names no branch
	switch {
	case f.all:
		if len(args) > 1 || f.native() {
			return UsageError("--all pushes every branch through the queue; push tags and other refs separately")
		}
		for _, l := range snap.Lanes {
			switch {
			case len(l.Commits) == 0:
			case f.allDue && l.Remote == "" && (l.Branch.PushRemote == "" || l.Branch.PushRemote == "."):
				// No remote at all (a local-only repository): nowhere to push,
				// and the timer must not fail for it every hour.
			case f.allDue && l.Remote == "":
				// The push remote is not a configured remote (a typo, a URL):
				// an explicit push reports it; the timer must not fail every
				// hour for it.
				fmt.Fprintf(f.say(s), "%s: pushes to %q, which is not a configured remote; not pushed (fix branch.%s.pushRemote or remote.pushDefault)\n", l.Branch.Name, l.Branch.PushRemote, l.Branch.Name)
			case f.allDue && l.Gone:
				// After a squash or rebase merge the branch's commits are on no
				// remote branch, so they look outgoing; the timer must not
				// re-create the branch the remote deleted.
				fmt.Fprintf(f.say(s), "%s: %s/%s is gone (deleted on the remote); not pushed\n", l.Branch.Name, l.Remote, trimHeads(l.RemoteRef))
			case f.allDue && l.Remote != "" && !tracked(s, l.Remote, l.Branch.Name):
				// Only an explicit push creates a remote branch: the timer must
				// not publish a new branch, or re-create a fork branch that was
				// deleted after its merge (Gone covers only the upstream).
				// shortcut: trusts the last fetch, so a branch deleted on the remote but not yet pruned here is re-created; ask the remote (git ls-remote) if that is reported.
				fmt.Fprintf(f.say(s), "%s: %s/%s does not exist yet; not pushed (run gitdrop push to create it)\n", l.Branch.Name, l.Remote, l.Branch.Name)
			case f.allDue && l.Remote != "" && pushRefspecs(s, l.Remote):
				// remote.<name>.push sends pushes elsewhere (Gerrit's
				// refs/for/main, a review step); the timer pushes straight
				// to the branch, so it must not push there at all.
				fmt.Fprintf(f.say(s), "%s: %s maps pushes through remote.%s.push; not pushed (run gitdrop push)\n", l.Branch.Name, l.Remote, l.Remote)
			default:
				lanes = append(lanes, l)
			}
		}
	case f.native():
		return pushNative(s, f, args)
	case len(args) < 2:
		if mode, _, err = git.ConfigGet(s.ctx, s.opts.Git, s.repo.Root, "push.default"); err != nil {
			return GitError("cannot read push.default", err)
		}
		cur, ok := snap.Lane(s.repo.Branch)
		if mode == "matching" && (remote != "" || ok && cur.Remote != "") {
			// push.default=matching: git push pushes every branch the remote
			// has under the same name (as last fetched here), to the current
			// branch's push remote unless one is named.
			if remote == "" {
				remote = cur.Remote
			}
			for _, l := range snap.Lanes {
				if l.Remote == remote && l.Base != "" && l.RemoteRef == "refs/heads/"+l.Branch.Name {
					lanes = append(lanes, l)
				}
			}
			break
		}
		if s.repo.Branch == "" {
			return WithHint(UnsupportedError("HEAD is detached, so there is no branch to push"), "name one: gitdrop push <remote> <branch>")
		}
		l, ok := snap.Lane(s.repo.Branch)
		if !ok {
			return UnsupportedError(fmt.Sprintf("%s has no commits yet, so there is nothing to push", s.repo.Branch))
		}
		lanes = append(lanes, l)
	default:
		for _, name := range args[1:] {
			if name == "HEAD" && s.repo.Branch != "" {
				name = s.repo.Branch
			}
			l, ok := snap.Lane(name)
			if !ok {
				return pushNative(s, f, args) // a tag, a refspec or another ref
			}
			lanes = append(lanes, l)
		}
	}
	if !f.all {
		// With remote.<name>.push set, Git maps the branches through those
		// refspecs (Gerrit's HEAD:refs/for/main, say); git push follows them.
		r := remote
		if r == "" {
			r = lanes[0].Remote
		}
		if _, ok, err := git.ConfigGet(s.ctx, s.opts.Git, s.repo.Root, "remote."+r+".push"); err != nil {
			return GitError("cannot read remote."+r+".push", err)
		} else if ok {
			return pushNative(s, f, args)
		}
		// push.default=nothing: git push refuses a push that names no branch.
		// --all, --all-due and a push that names one are not affected.
		if mode == "nothing" {
			return WithHint(SafetyError(`you didn't specify any refspecs to push, and push.default is "nothing"`),
				"name the branch to push: gitdrop push <remote> <branch>")
		}
		// push.default=upstream: git push refuses a push that names no
		// branch to a remote that is not the upstream's.
		if mode == "upstream" || mode == "tracking" {
			if b := lanes[0].Branch; r != "" && b.Remote != "" && b.Remote != "." && r != b.Remote {
				return WithHint(SafetyError(fmt.Sprintf("you are pushing to remote '%s', which is not the upstream of your current branch '%s', without telling me what to push to update which remote branch", r, b.Name)),
					fmt.Sprintf("name the branch to push: gitdrop push %s %s", r, b.Name))
			}
		}
	}
	failed := 0
	// --all (as git push --all) and push.default=current push to the
	// branch of the same name, as a named branch goes, whatever the
	// upstream.
	named := f.all || len(args) > 1 || mode == "current"
	for _, l := range lanes {
		if code, err := pushLane(s, l, remote, named, f); err != nil || code != 0 {
			if err != nil {
				report(err, nil, s.opts.Err)
			}
			failed++
		}
	}
	if _, _, err := s.sync(); err != nil {
		return err
	}
	if failed > 0 {
		return ExitStatus(1)
	}
	return nil
}

// say is where gitdrop's own push messages go: stdout, or stderr when git
// push prints machine-readable output there (--porcelain, which IDEs parse).
func (f pushFlags) say(s *session) io.Writer {
	if slices.Contains(f.pass, "--porcelain") {
		return s.opts.Err
	}
	return s.opts.Out
}

// native reports whether an option only git push handles was given.
func (f pushFlags) native() bool {
	return f.tags || f.del || f.mirror || f.prune || f.atomic
}

// pushNative runs git push as given, for the pushes the queue does not
// handle. It relies on the pre-push guard to refuse commits scheduled for
// later, so it refuses when the guard is not installed or would be skipped.
func pushNative(s *session, f pushFlags, args []string) error {
	if f.noVerify {
		return WithHint(SafetyError("--no-verify would skip the pre-push guard that checks this push's dates"),
			"`gitdrop git push --no-verify ...` pushes with plain Git")
	}
	if f.onDiverge != "" {
		return UsageError("--rebase, --merge and --keep-remote work on branch pushes, not on tags or refspecs")
	}
	for _, a := range args[min(1, len(args)):] {
		if strings.HasPrefix(a, "+") {
			return WithHint(SafetyError(fmt.Sprintf("refspec %q forces the push, like --force: it can overwrite work on the remote", a)),
				"use --force-with-lease, or `gitdrop git push` for plain Git")
		}
	}
	hook := filepath.Join(s.repo.HooksPath, "pre-push")
	data, err := os.ReadFile(hook)
	info, serr := os.Stat(hook)
	if err != nil || serr != nil || info.Mode()&0o111 == 0 || !bytes.Contains(data, []byte("__pre-push")) {
		return WithHint(SafetyError("this push runs as git push, and the pre-push guard that checks its dates is not installed"),
			"run gitdrop setup, or push with plain Git: `gitdrop git push ...`")
	}
	gitArgs := append([]string{"push"}, f.gitArgs()...)
	if f.setUpstream {
		gitArgs = append(gitArgs, "--set-upstream")
	}
	code, err := s.rawRun(nil, append(gitArgs, args...)...)
	if err != nil {
		return err
	}
	if _, _, err := s.sync(); err != nil {
		return err
	}
	if code != 0 {
		return ExitStatus(code)
	}
	return nil
}

// pushLane pushes the ready part of one lane and reports what is left. A
// branch named on the command line goes to its own name, as with git push;
// otherwise it goes where the lane drains (its upstream).
func pushLane(s *session, l queue.Lane, remote string, named bool, f pushFlags) (int, error) {
	out := f.say(s)
	dest := l.RemoteRef
	if remote == "" {
		remote = l.Remote
	}
	if named || remote != l.Remote || dest == "" {
		dest = "refs/heads/" + l.Branch.Name
	}
	// own: the push goes where the lane drains, so the lane's view of the
	// remote branch applies. Elsewhere only the dates count, and git push
	// refuses what would not fast-forward.
	own := remote == l.Remote && dest == l.RemoteRef
	if p := l.Branch.PushRemote; remote == "" && p != "" && p != "." {
		return 1, WithHint(UsageError(fmt.Sprintf("%s pushes to %q, which is not a configured remote", l.Branch.Name, p)),
			fmt.Sprintf("point branch.%s.pushRemote or remote.pushDefault at one of `git remote`, or push with `gitdrop git push`", l.Branch.Name))
	}
	if remote == "" {
		return 1, WithHint(UsageError(fmt.Sprintf("branch %s has no remote to push to", l.Branch.Name)),
			"add one with `git remote add origin <url>`")
	}
	// A lease lets the push overwrite the remote branch, which only a lane
	// that no longer contains it needs (after an amend or a rebase). One
	// that does contain it pushes as usual: the date-only view would send
	// a due commit below a waiting merge and drop the remote's commits.
	if (f.lease != "" && l.Diverged()) || !own {
		l = l.Overwriting()
	}
	waiting := l.Waiting()
	target, n := l.PushTarget()
	// No outgoing commit, yet the remote branch may be behind the branch or
	// missing: everything it needs is on another remote branch already
	// (staging fast-forwarded to main, a release branch cut from
	// origin/main). git push moves or creates it, and sends nothing new.
	// --all and the timer leave such a branch alone, so a branch with no
	// commits of its own is never published on its own.
	if target == "" && len(l.Commits) == 0 && !f.all && remoteBehind(s, remote, dest, l.Branch.Tip) {
		target = l.Branch.Tip
	}
	if (target != "" || l.Diverged()) && own {
		if err := checkUpstreamName(s, l, dest); err != nil {
			return 1, err
		}
	}
	if (target != "" || l.Diverged()) && remote == l.Remote {
		if err := checkFetched(s, l, dest); err != nil {
			return 1, err
		}
	}
	if target == "" && l.Diverged() && own && !f.retried {
		return resolveDiverged(s, l, remote, dest, f)
	}
	if target == "" && l.Diverged() {
		return 1, WithHint(SafetyError(fmt.Sprintf("%s: %s/%s has commits that %s does not; nothing pushed",
			l.Branch.Name, remote, trimHeads(dest), l.Branch.Name)), divergeHint)
	}
	if target != "" {
		// The lane holds only the commits on no remote-tracking branch, so
		// a commit of yours on another one (a stale ref of a branch the
		// remote deleted, another remote's) was carried out with target
		// unchecked: dest does not have it, and this push publishes it.
		late, err := laterOwnCommits(s, remote, dest, target)
		if err != nil {
			return 1, err
		}
		if len(late) > 0 {
			next := late[0].Latest()
			for _, c := range late {
				next = later(next, c.Latest())
			}
			fmt.Fprintf(out, "%s: nothing ready yet; %s, next at %s\n", l.Branch.Name, plural(len(late), "commit waits", "commits wait"), s.fmtTime(next))
			return 0, nil
		}
	}
	if target == "" && len(l.Commits) == 0 && !f.all && remoteAhead(s, remote, dest, l.Branch.Tip) {
		// As git push, which rejects it as a non-fast-forward.
		return 1, WithHint(SafetyError(fmt.Sprintf("%s: %s/%s has commits that %s does not; nothing pushed",
			l.Branch.Name, remote, trimHeads(dest), l.Branch.Name)), "bring them in first: gitdrop pull")
	}
	if target == "" {
		if len(waiting) == 0 {
			fmt.Fprintf(out, "%s: nothing to push\n", l.Branch.Name)
		} else {
			fmt.Fprintf(out, "%s: nothing ready yet; %s, next at %s\n", l.Branch.Name, plural(len(waiting), "commit waits", "commits wait"), s.fmtTime(l.NextAt()))
		}
		return 0, nil
	}
	// Git's advice after a rejection says "git pull"; gitdrop explains
	// the situation itself below.
	args := append(append([]string{"-c", "advice.pushUpdateRejected=false", "push"}, f.gitArgs()...), remote, target+":"+dest)
	code, err := s.rawRun(nil, args...)
	if err != nil {
		return code, err
	}
	if code != 0 {
		if !own {
			return code, nil
		}
		return s.afterRejection(l, remote, f, code)
	}
	if f.setUpstream && !f.dryRun {
		_, err := s.opts.Git.Run(s.ctx, s.repo.Root, "branch", "--set-upstream-to="+remote+"/"+trimHeads(dest), l.Branch.Name)
		if err != nil {
			fmt.Fprintf(s.opts.Err, "gitdrop: pushed, but could not set the upstream of %s: %v\n", l.Branch.Name, err)
		}
	}
	verb := "pushed"
	if f.dryRun {
		verb = "would push"
	}
	msg := fmt.Sprintf("%s: %s %s to %s/%s", l.Branch.Name, verb, plural(n, "commit", "commits"), remote, trimHeads(dest))
	if n == 0 {
		msg = fmt.Sprintf("%s: %s to %s/%s (no new commits)", l.Branch.Name, verb, remote, trimHeads(dest))
	}
	if len(waiting) > 0 {
		msg += fmt.Sprintf("; %s, next at %s", plural(len(waiting), "commit waits", "commits wait"), s.fmtTime(l.NextAt()))
	}
	fmt.Fprintln(out, msg)
	return 0, nil
}

// laterOwnCommits returns the user's commits (authored or committed by
// them, after .mailmap) that pushing target to remote's dest would add to
// it, as last fetched, and that are dated later than now. Without a
// remote-tracking ref for dest, the remote's other branches count as having
// what they have. Someone else's commit dated later is theirs to publish.
func laterOwnCommits(s *session, remote, dest, target string) ([]git.Commit, error) {
	email, err := s.email()
	if err != nil {
		return nil, err
	}
	not := []string{"--remotes=" + remote}
	if id, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/remotes/"+remote+"/"+trimHeads(dest)); err == nil {
		not = []string{id}
	}
	commits, err := git.Log(s.ctx, s.opts.Git, s.repo.Root, append([]string{target, "--not"}, not...)...)
	if err != nil {
		return nil, GitError("cannot list the commits being pushed", err)
	}
	var late []git.Commit
	for _, c := range commits {
		mine := strings.EqualFold(c.MappedEmail, email) || strings.EqualFold(c.MappedCommitterEmail, email)
		if mine && c.Latest().After(s.now) {
			late = append(late, c)
		}
	}
	return late, nil
}

// tracked reports whether remote has branch, as last fetched.
func tracked(s *session, remote, branch string) bool {
	_, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/remotes/"+remote+"/"+branch)
	return err == nil
}

// pushRefspecs reports whether remote has remote.<name>.push refspecs, or
// they cannot be read.
func pushRefspecs(s *session, remote string) bool {
	_, ok, err := git.ConfigGet(s.ctx, s.opts.Git, s.repo.Root, "remote."+remote+".push")
	return ok || err != nil
}

// remoteBehind reports whether remote's dest, as its remote-tracking ref
// shows it, is missing or behind tip.
func remoteBehind(s *session, remote, dest, tip string) bool {
	id, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/remotes/"+remote+"/"+trimHeads(dest))
	if err != nil {
		return true // not there yet
	}
	ok, err := git.IsAncestor(s.ctx, s.opts.Git, s.repo.Root, id, tip)
	return id != tip && err == nil && ok
}

// remoteAhead reports whether remote's dest, as last fetched, has commits
// beyond tip: tip is behind it.
func remoteAhead(s *session, remote, dest, tip string) bool {
	id, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/remotes/"+remote+"/"+trimHeads(dest))
	if err != nil || id == tip {
		return false
	}
	ok, err := git.IsAncestor(s.ctx, s.opts.Git, s.repo.Root, tip, id)
	return err == nil && ok
}

// pushAllDue pushes every lane of every registered repository.
func pushAllDue(opts Options, f pushFlags) error {
	paths, err := pathsFor(opts)
	if err != nil {
		return err
	}
	var reg state.Registry
	if err := state.WithLock(context.Background(), paths.StateDir, func(st *state.Store) error {
		var err error
		reg, err = st.LoadRegistry()
		return err
	}); err != nil {
		return StateError("cannot read the registry", err)
	}
	// A Git alias run in a linked worktree sets GIT_DIR, which would make
	// every registered repository look like that one.
	for _, k := range localGitEnv {
		os.Unsetenv(k)
	}
	failed := 0
	for _, repo := range reg.Repositories {
		if why := notThere(opts, repo); why != "" {
			fmt.Fprintf(opts.Out, "== %s: %s; not pushed\n", repo.Root, why)
			continue
		}
		o := opts
		o.Dir = repo.Root
		fmt.Fprintf(opts.Out, "== %s\n", repo.Root)
		s, err := openSession(o)
		if err != nil {
			report(err, nil, opts.Err)
			failed++
			continue
		}
		f := f
		f.all = true
		if err := pushRepo(s, f, nil); err != nil {
			report(err, nil, opts.Err)
			failed++
		}
	}
	if failed > 0 {
		return ExitStatus(1)
	}
	return nil
}

// localGitEnv are the variables that tie Git to one repository: Git's own
// list (git rev-parse --local-env-vars) less the -c settings, which Git also
// keeps when it works in another repository.
var localGitEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_OBJECT_DIRECTORY",
	"GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE",
	"GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR",
}

// notThere says why a registered repository's last known root no longer
// holds it, or "". The timer must not push (or register) whatever else is at
// that path now, and must not fail every hour for a clone that is gone.
func notThere(opts Options, repo state.Repository) string {
	if _, err := os.Stat(repo.Root); errors.Is(err, fs.ErrNotExist) {
		return "no such directory (deleted, or on a disk that is not mounted)"
	}
	id, _, err := git.ConfigGet(context.Background(), opts.Git, repo.Root, idKey)
	if err == nil && id != repo.ID {
		return "not this repository any more (it moved, or another took its place)"
	}
	return ""
}

func newPrePushCommand(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:    "__pre-push <remote> [<url>]",
		Short:  "Pre-push hook: refuse commits scheduled for later",
		Hidden: true,
		Args:   usageArgs(cobra.RangeArgs(1, 2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return prePush(opts, args[0], cmd.InOrStdin())
		},
	}
}

const zeroOID = "0000000000000000000000000000000000000000"

// prePush reads git's pre-push input ("<local ref> <local oid> <remote ref>
// <remote oid>" per line) and fails if any commit that would be sent is
// dated later than now. It checks every pushed ref (branches, tags, mirror
// pushes) and the full range each would send, not just the tips. On a push to
// a URL, or to a remote with no remote-tracking refs, it checks only the
// user's own commits.
func prePush(opts Options, remote string, in io.Reader) error {
	ctx := context.Background()
	dir, err := opts.dir()
	if err != nil {
		return err
	}
	now := opts.now()
	remotes, err := git.Remotes(ctx, opts.Git, dir)
	if err != nil {
		return GitError("cannot list remotes", err)
	}
	known := false
	for _, r := range remotes {
		known = known || r == remote
	}
	// Nothing says what a URL, or a remote never fetched (or new and empty),
	// already has, so its whole history counts as sent, and someone else's
	// commit dated in the future there (a wrong clock) would block the push.
	// mine, when set, limits the check to the user's own commits: authored
	// or committed by them, after .mailmap, as the daily count tells. The
	// committer matters: gitdrop never changes it, so a commit scheduled
	// with --author=<someone> is still the user's.
	var tracked map[string]string
	if known {
		if tracked, err = git.TrackingRefs(ctx, opts.Git, dir, remote); err != nil {
			return GitError("cannot list the remote-tracking refs of "+remote, err)
		}
	}
	mine := ""
	if len(tracked) == 0 {
		id, err := git.AuthorIdentity(ctx, opts.Git, dir)
		if err != nil {
			return WithHint(GitError("cannot determine who you are", err),
				"set your identity: git config --global user.email you@example.com")
		}
		if mine, err = git.MappedEmail(ctx, opts.Git, dir, id); err != nil {
			return GitError("cannot read .mailmap", err)
		}
	}
	seen := map[string]bool{}
	var late []git.Commit
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		if len(f) != 4 || !isOID(f[1]) || !isOID(f[3]) {
			// Fail closed: a guard that cannot read its input must not
			// wave the push through.
			return WithHint(SafetyError(fmt.Sprintf("cannot read the pre-push input line %q; refusing to push", sc.Text())),
				"this hook expects Git's \"<local ref> <local oid> <remote ref> <remote oid>\" lines")
		}
		if strings.Trim(f[1], "0") == "" {
			continue // a deletion: nothing is sent
		}
		// Not sent: what the remote already has. That is its tracking refs,
		// for a configured remote (a URL has none, and other remotes' say
		// nothing about it), and the ref's current value there.
		args := []string{f[1], "--not"}
		if known {
			args = append(args, "--remotes="+remote)
		}
		if strings.Trim(f[3], "0") != "" {
			if _, err := opts.Git.Run(ctx, dir, "cat-file", "-e", f[3]+"^{commit}"); err == nil {
				args = append(args, f[3])
			}
		}
		commits, err := git.Log(ctx, opts.Git, dir, args...)
		if err != nil {
			return GitError("cannot list the commits being pushed", err)
		}
		for _, c := range commits {
			if mine != "" && !strings.EqualFold(c.MappedEmail, mine) && !strings.EqualFold(c.MappedCommitterEmail, mine) {
				continue
			}
			if c.Latest().After(now) && !seen[c.ID] {
				seen[c.ID] = true
				late = append(late, c)
			}
		}
	}
	if len(late) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "refusing to push %s scheduled for later:", plural(len(late), "commit", "commits"))
	earliest := late[0].Latest()
	zone := zoneOf(opts)
	for _, c := range late {
		fmt.Fprintf(&b, "\n  %s  %-22s %s", short(c.ID), fmtTime(c.Latest(), zone), c.Subject)
		if c.Latest().Before(earliest) {
			earliest = c.Latest()
		}
	}
	return WithHint(SafetyError(b.String()),
		fmt.Sprintf("`gitdrop push` sends only what is due; the earliest of these is due at %s", fmtTime(earliest, zone)))
}

// checkUpstreamName refuses to push a branch into an upstream with another
// name (`git switch -c feature origin/main` sets one up), as Git's default
// push.default=simple does, unless push.default is upstream.
func checkUpstreamName(s *session, l queue.Lane, dest string) error {
	if l.Branch.Remote != l.Remote || trimHeads(dest) == l.Branch.Name {
		return nil
	}
	mode, _, err := git.ConfigGet(s.ctx, s.opts.Git, s.repo.Root, "push.default")
	if err != nil {
		return GitError("cannot read push.default", err)
	}
	if mode == "upstream" || mode == "tracking" {
		return nil
	}
	name, up := l.Branch.Name, l.Remote+"/"+trimHeads(dest)
	return WithHint(SafetyError(fmt.Sprintf("%s: its upstream is %s, a branch with another name; nothing pushed", name, up)),
		fmt.Sprintf("to push it as %s/%s: git branch --unset-upstream %s, then gitdrop push -u; to push into %s on purpose: git config push.default upstream",
			l.Remote, name, name, up))
}

// checkFetched refuses a push the queue could not see land. The queue reads
// what is on the lane's remote from its remote-tracking refs, and git push
// updates one only for a branch the remote's fetch refspecs include; a clone
// made with --single-branch includes just one. The commits pushed to any
// other branch would stay outgoing, and every later push would report them
// pushed again.
func checkFetched(s *session, l queue.Lane, dest string) error {
	dsts, err := git.FetchDests(s.ctx, s.opts.Git, s.repo.Root, l.Remote, dest)
	if err != nil {
		return GitError("cannot read remote."+l.Remote+".fetch", err)
	}
	r, name := l.Remote, trimHeads(dest)
	// gitdrop reads refs/remotes/<remote>/<branch>; fetched (or tracked as
	// the upstream) only elsewhere, it would never see the push land, and
	// the commits would look outgoing forever.
	want := "refs/remotes/" + r + "/" + name
	elsewhere := ""
	switch {
	case l.Branch.Remote == r && l.Branch.RemoteRef == dest && l.Branch.TrackingRef != "" && l.Branch.TrackingRef != want:
		elsewhere = l.Branch.TrackingRef
	case slices.Contains(dsts, want):
		return nil
	case len(dsts) > 0:
		elsewhere = dsts[0]
	}
	if elsewhere != "" {
		return WithHint(SafetyError(fmt.Sprintf("%s: this clone fetches %s/%s into %s, not %s, so gitdrop could not tell what reached it; nothing pushed", l.Branch.Name, r, name, elsewhere, want)),
			fmt.Sprintf("fetch it there: git config remote.%s.fetch '+refs/heads/*:refs/remotes/%s/*', then git fetch %s", r, r, r))
	}
	return WithHint(SafetyError(fmt.Sprintf("%s: this clone does not fetch %s/%s, so gitdrop could not tell what reached it; nothing pushed", l.Branch.Name, r, name)),
		fmt.Sprintf("add it to remote.%s.fetch: git remote set-branches --add %s %s, then push again (if %s already has %s, git fetch %s first)", r, r, name, r, name, r))
}

// afterRejection runs after git push exited with code. It fetches the
// remote, and if the branch turns out to have diverged (someone pushed since
// the last fetch), handles it as push would have; otherwise code stands.
func (s *session) afterRejection(l queue.Lane, remote string, f pushFlags, code int) (int, error) {
	if f.retried || f.lease != "" || f.dryRun || l.RemoteRef == "" || remote != l.Remote {
		return code, nil
	}
	// Only this branch: a plain fetch would do more than git push ever does
	// (since Git 2.48 it also creates refs/remotes/<remote>/HEAD).
	if _, err := s.opts.Git.Run(s.ctx, s.repo.Root, "fetch", "-q", remote, l.RemoteRef); err != nil {
		return code, nil // offline or no access: Git's own message stands
	}
	snap, _, err := s.sync()
	if err != nil {
		return code, err
	}
	nl, ok := snap.Lane(l.Branch.Name)
	if !ok || !nl.Diverged() {
		return code, nil
	}
	fmt.Fprintf(s.opts.Err, "gitdrop: %s/%s changed since the last fetch\n", remote, trimHeads(l.RemoteRef))
	return resolveDiverged(s, nl, remote, l.RemoteRef, f)
}

// isOID reports whether s is a full SHA-1 or SHA-256 object ID.
func isOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}
