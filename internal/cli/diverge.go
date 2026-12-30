package cli

import (
	"bufio"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/queue"
	"github.com/Naveen77qwerty/git-drop/internal/state"
)

// divergeChoice is how to reconcile a branch with a remote branch that has
// commits it does not.
type divergeChoice string

const (
	divergeRebase     divergeChoice = "rebase"      // put yours on top, keeping their times
	divergeMerge      divergeChoice = "merge"       // merge theirs in
	divergeKeepRemote divergeChoice = "keep-remote" // save yours under refs/gitdrop/kept/, take theirs
	divergeOverwrite  divergeChoice = "overwrite"   // push yours with --force-with-lease
	divergeSkip       divergeChoice = "skip"
)

const divergeHint = "choose how: `gitdrop push --rebase` puts your commits on top of theirs (keeping your times), " +
	"`--merge` merges theirs in, `--keep-remote` takes theirs (yours are saved under refs/gitdrop/kept/), " +
	"`--force-with-lease` overwrites theirs"

// resolveDiverged handles a lane whose remote branch has commits the local
// branch does not. It asks (at a terminal) or uses f.onDiverge, carries out
// the choice, and pushes the lane again.
func resolveDiverged(s *session, l queue.Lane, remote, dest string, f pushFlags) (int, error) {
	name := l.Branch.Name
	theirs := remote + "/" + trimHeads(dest)
	choice := f.onDiverge
	if choice == "" && s.opts.Interactive() && !f.dryRun {
		var err error
		if choice, err = s.askDiverge(l, theirs); err != nil {
			return 1, err
		}
	}
	switch choice {
	case "":
		return 1, WithHint(SafetyError(fmt.Sprintf("%s: %s has commits that %s does not; nothing pushed", name, theirs, name)), divergeHint)
	case divergeSkip:
		fmt.Fprintf(f.say(s), "%s: skipped; nothing pushed\n", name)
		return 0, nil
	}
	if f.dryRun {
		fmt.Fprintf(f.say(s), "%s: would %s (%s has commits that %s does not)\n", name, choice, theirs, name)
		return 0, nil
	}
	again := f
	again.onDiverge, again.retried = "", true
	switch choice {
	case divergeOverwrite:
		again.lease = dest + ":" + l.Base
		return pushLane(s, l, remote, false, again)
	case divergeRebase, divergeMerge:
		if name != s.repo.Branch {
			return 1, WithHint(UnsupportedError(fmt.Sprintf("%s: --%s works on the current branch", name, choice)),
				fmt.Sprintf("switch to it first: git switch %s", name))
		}
		var err error
		next := "resolve the conflicts, `gitdrop rebase --continue`, then `gitdrop push` again"
		if choice == divergeRebase {
			// The replayed commits keep their author dates, so each keeps
			// its day and counts once; committer = author keeps them waiting.
			var code int
			code, err = s.rawRun(nil, "rebase", "--committer-date-is-author-date", trackingRef(l))
			if err == nil {
				err = ExitStatus(code)
			}
		} else {
			next = "resolve the conflicts, `gitdrop commit` to finish the merge, then `gitdrop push` again"
			when := later(s.now, s.floorAfter("HEAD", l.Base))
			// The short name gives Git's usual message, unless a local
			// branch of that name would be merged instead.
			theirs := strings.TrimPrefix(trackingRef(l), "refs/remotes/")
			if _, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/heads/"+theirs); err == nil {
				theirs = trackingRef(l)
			}
			err = runRecorded(s, state.KindMerge, "gitdrop push --merge", git.DateEnv(when), "merge", "--no-edit", theirs)
		}
		var status exitStatus
		if errors.As(err, &status) {
			// Git has said what went wrong; say what to do next.
			fmt.Fprintf(s.opts.Err, "hint: %s\n", next)
			return status.code, nil
		}
		if err != nil {
			return 1, err
		}
	case divergeKeepRemote:
		// Named to the second; a second run within it takes -2, -3, ...
		stamp := "refs/gitdrop/kept/" + name + "-" + s.now.Format("20060102-150405")
		kept := stamp
		for n := 2; ; n++ {
			_, err := s.opts.Git.Run(s.ctx, s.repo.Root, "update-ref", kept, l.Branch.Tip, "")
			if err == nil {
				break
			}
			if _, taken := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, kept); taken != nil || n > 100 {
				return 1, GitError("cannot save your commits", err)
			}
			kept = stamp + "-" + strconv.Itoa(n)
		}
		if name == s.repo.Branch {
			// --keep refuses rather than lose uncommitted changes it would touch.
			if code, err := s.rawRun(nil, "reset", "-q", "--keep", l.Base); err != nil || code != 0 {
				if err == nil {
					err = ExitStatus(code)
				}
				return 1, WithHint(err, "your commits are saved as "+kept+"; commit or stash your changes and try again")
			}
		} else {
			// git branch -f, unlike update-ref, refuses a branch checked out
			// (or being rebased) in another working tree, whose files would
			// stay ours and undo the remote's commits at its next commit.
			if cur, err := git.ResolveCommit(s.ctx, s.opts.Git, s.repo.Root, "refs/heads/"+name); err != nil || cur != l.Branch.Tip {
				return 1, UnsupportedError(fmt.Sprintf("%s moved meanwhile; nothing changed (your commits are saved as %s)", name, kept))
			}
			if _, err := s.opts.Git.Run(s.ctx, s.repo.Root, "branch", "-f", name, l.Base); err != nil {
				return 1, WithHint(UnsupportedError(fmt.Sprintf("cannot move %s: %s", name, gitSaid(err))),
					"run the push in that working tree, where gitdrop updates its files too")
			}
		}
		fmt.Fprintf(f.say(s), "%s: now matches %s; your %s saved as %s (restore with `git branch <name> %s`)\n",
			name, theirs, plural(len(l.Commits), "commit is", "commits are"), kept, kept)
	}
	snap, _, err := s.sync()
	if err != nil {
		return 1, err
	}
	nl, ok := snap.Lane(name)
	if !ok {
		return 0, nil
	}
	return pushLane(s, nl, remote, false, again)
}

// trackingRef is the remote-tracking ref a lane is compared with: the
// upstream's, unless the lane drains into another remote (a fork).
func trackingRef(l queue.Lane) string {
	if l.Branch.TrackingRef != "" && l.Branch.Remote == l.Remote {
		return l.Branch.TrackingRef
	}
	return "refs/remotes/" + l.Remote + "/" + trimHeads(l.RemoteRef)
}

// askDiverge shows both sides and asks how to reconcile them.
func (s *session) askDiverge(l queue.Lane, theirs string) (divergeChoice, error) {
	w := s.opts.Err
	name := l.Branch.Name
	remoteOnly, err := git.Log(s.ctx, s.opts.Git, s.repo.Root, l.Base, "--not", l.Branch.Tip)
	if err != nil {
		return "", GitError("cannot list the remote's commits", err)
	}
	fmt.Fprintf(w, "gitdrop: %s has %s that %s does not:\n", theirs, plural(len(remoteOnly), "commit", "commits"), name)
	for i, c := range remoteOnly {
		if i == 10 {
			fmt.Fprintf(w, "  ... and %d more\n", len(remoteOnly)-i)
			break
		}
		fmt.Fprintf(w, "  %s  %s  %s  %s\n", short(c.ID), s.fmtTime(c.Latest()), c.Author.Email, c.Subject)
	}
	notDue := 0
	for _, c := range l.Commits {
		if !c.Due {
			notDue++
		}
	}
	fmt.Fprintf(w, "and %s has %s to push (%d not due yet). What now?\n", name, plural(len(l.Commits), "commit", "commits"), notDue)
	fmt.Fprintf(w, "  r  put yours on top of theirs (rebase; your commits keep their times)\n")
	fmt.Fprintf(w, "  m  merge theirs into yours (the merge waits until your newest commit is due)\n")
	fmt.Fprintf(w, "  k  keep theirs: save yours under refs/gitdrop/kept/ and reset %s to %s\n", name, theirs)
	fmt.Fprintf(w, "  o  overwrite theirs with yours (--force-with-lease; their commits leave the remote)\n")
	fmt.Fprintf(w, "  s  skip %s\n", name)
	if s.reader == nil {
		s.reader = bufio.NewReader(s.opts.In)
	}
	for {
		fmt.Fprint(w, "Choose [r/m/k/o/s]: ")
		line, err := s.reader.ReadString('\n')
		if err != nil && line == "" {
			return "", WithHint(errors.New("no answer: nothing pushed"), divergeHint)
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "r", "rebase":
			return divergeRebase, nil
		case "m", "merge":
			return divergeMerge, nil
		case "k", "keep":
			return divergeKeepRemote, nil
		case "o", "overwrite":
			return divergeOverwrite, nil
		case "s", "skip", "":
			return divergeSkip, nil
		}
		fmt.Fprintln(w, "gitdrop: answer r, m, k, o or s")
	}
}
