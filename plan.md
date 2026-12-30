# gitdrop Implementation Plan

> **For agentic workers:** Use the `executing-plans` skill to implement this plan task by task. Treat each checkbox as a separately verifiable step. Do not start the next milestone while the current milestone's checks fail.

**Goal:** Build a Linux-first, local-first Go CLI that schedules supported Git commits against a configurable daily limit and prevents pushes from sending commits before their scheduled time.

**Architecture:** `gitdrop` is both a direct CLI and Git's `gitdrop` subcommand. It invokes the native Git executable with argument arrays, never edits Git objects or refs behind Git's back, and stores configuration, reservations, ledger entries, and recovery records as versioned JSON in per-user state. `gitdrop commit` runs the real `git commit` with its final author and committer dates already set, so nothing is rewritten afterwards; a managed `pre-push` hook is a small dispatcher into the executable that guards plain `git push`. The CLI packages own validation, scheduling, and safety decisions. Pure scheduling and push-selection logic is separated from Git and filesystem effects so it can be tested deterministically.

**Tech Stack:** Go, Cobra, native Git subprocesses, versioned JSON, Linux advisory file locking, Go standard library testing. No database, daemon, hosted service, or GitHub API.

**Spec:** `README.md` (product goals, command list, and current limitations; this plan records decisions needed to implement that spec).

## Status (2026-12-30)

Built and tested (unit tests plus the scenario scripts in `internal/cli/testdata/script/`): `commit`, `force`, `revert`, `merge`, `rebase`, `cherry-pick`, `pull`, `pr` (local pull requests), `queue`, `plan`, `push` (with `--all` and `--all-due`), `setup`, `uninstall`, `limit`, `doctor`, `version`, `gitdrop git <args>`, the pre-push guard, and pass-through for every other command. To try it by hand: `go install ./cmd/gitdrop`, `scripts/sandbox.sh` and `TESTING.md`.

The milestones below were written for a ledger design. The build keeps a per-repository first-in, first-out queue instead (`internal/queue`, `internal/state`). A box is ticked when the built behaviour meets it, with an "as built" note where it differs. Open boxes are not built.

### Superseded decision (collision, flagged 2026-12-23)

"Git compatibility (decided)" below said `merge`, `cherry-pick`, `revert`, `pull` and `rebase` are not scheduled in the MVP and only count after the fact. On 2026-12-22 the user asked gitdrop to handle branches, merges, rebases and local pull requests, so these are now gitdrop's own commands and date the commits they make (decision 4 below). Like every name gitdrop owns, they no longer fall through to Git; `gitdrop git <command>` still runs plain Git. D4 (pure pass-through) still holds for every other command.

D8 and collision 1 changed with it: `gitdrop commit` during a conflicted merge now concludes the merge (dated after both sides, not counted) instead of refusing. A cherry-pick or revert in progress is still refused, with a hint to run `gitdrop cherry-pick --continue` or `gitdrop revert --continue`.

### Decisions made during the build

1. **A queue instead of a ledger.** Each repository has one queue file. Entries are kept in the order the commits were made, with states `reserved`, `queued` (local, not on the remote), `pushed`, `dropped` (no longer on any branch) and `canceled`. Every run reconciles the queue with Git. Entries follow their commits through amend, rebase and cherry-pick by the counting key. Commits made with plain Git are adopted (kind `adopted`).
2. **Push order: the first-parent rule.** A branch's outgoing commits form a lane. A commit is eligible when it is due and all its outgoing parents are eligible.
   - **Ready:** the newest eligible commit on the tip's first-parent chain, plus its outgoing ancestry. This is what `gitdrop push` sends.
   - **Blocked:** due but not ready. For example, a due commit from a merged branch waits for its merge commit.
   - **Waiting:** not due yet.
   - `NextAt` is when the next first-parent commit and its unsent ancestry become due.
3. **No commit is dated before the commit it builds on.** New commits, reverts and merges are dated no earlier than one second after the commits they build on (`ReasonAfterParent`), and so is a cherry-picked copy's committer date. A lane therefore drains in order. A rebase is the exception (see Known limits).
4. **Wrapped commands run on gitdrop's clock.** Every Git command gitdrop runs gets `GIT_COMMITTER_DATE` set to gitdrop's "now", unless the environment already sets it.
   - `merge` dates the merge commit after both sides. `pull` dates it after the branch tip, because the fetched side is already on the remote. Merge commits never count.
   - `revert` of one commit takes a counted slot, like `commit`. Reverting several commits dates them all just after the tip.
   - `cherry-pick` keeps the original's author date, so the copy counts once with the original. The committer date is no earlier than the tip.
   - `rebase` adds `--committer-date-is-author-date`.
   - `pull --rebase` runs Git's rebase unchanged, so the committer date is "now". The guard checks the later of the two dates, so nothing leaks.
5. **Commits made by wrapped commands are recorded at once** (`claimNew`), because a repository without a remote has nothing to reconcile against.
6. **Exempt commits take no slot.** `--fixup`, `--squash` and `force` commits keep the real time, or one second after the commit they build on if that is later. They never take an hourly overflow slot.
7. **Local pull requests.**
   - `gitdrop pr` stores pull requests per repository, with `create`, `list`, `view`, `diff`, `checkout`, `comment`, `edit`, `close`, `reopen` and `merge`.
   - `pr merge` builds the result with `git merge-tree --write-tree --merge-base` and `git commit-tree`, so nothing is checked out. It takes `--merge`, `--squash` or `--rebase`, plus `--delete-branch`.
   - The `merge-tree` options raise the Git floor to 2.40.
8. **Interactive means a real terminal.** The overflow prompt appears only when stdin is a terminal (`golang.org/x/term`). `/dev/null`, which IDEs use as stdin, gets the default slot. A canceled prompt exits with status 1, not as a usage error.
9. **Test clock and trace.**
   - `GITDROP_NOW` (RFC3339) fixes gitdrop's clock, including inside the hook, and `doctor` warns when it is set.
   - `GITDROP_TRACE=1` logs each Git call.
   - The scenario scripts use testscript.
10. **Version.** `gitdrop version` reports the commit it was built from, using Go's embedded VCS data. A build from a dirty tree is marked `modified`.

### Found by the random-history test (2026-12-23)

`internal/cli/random_test.go` runs the real binary on real repositories with a local remote and a teammate's clone. It makes random commits, scheduled commits, fixups, forced commits, amends, plain commits, branches, merges, rebases, cherry-picks, reverts, pulls, pull requests, resets, tag pushes and teammate pushes, while a fake clock moves forward. After every step it checks five rules:
- **leak:** no remote holds a commit dated after the clock.
- **still:** read-only commands and `push` never move a local branch.
- **cap:** a gitdrop command never takes a day over its limit.
- **stable:** the queue reads the same twice.
- **delivery:** once everything is due and integrated, everything is delivered.

Planting a bug in the pre-push hook, and separately one in the allocator, made every seed fail on the matching rule, so the judge works. The first 20-seed run (150 steps each) found these, all fixed with tests:

11. **Counting missed commits hidden behind older ones.** `git log --since` stops walking at the first commit older than the window, so a commit dated before its parent hid the parent from the count and the day went over its limit. Counting now uses `--since-as-filter`, which raises the Git floor to **2.41**. On a 200,000-commit repository: `--since` 0.015 s, `--since-as-filter` 0.078 s, a full walk 0.615 s.
12. **Counting missed rewritten commits.** Git filters by committer date, and a commit rewritten by plain Git (a rebasing pull) gets committer date "now", long before its scheduled author date. The count now also includes the queue's own record of every commit it has seen, by key and author time. Merge commits are flagged in the queue so they still never count.
13. **Push only fast-forwards.** After a pull merged a teammate's work, the newest due commit could be older than the merge, so pushing it would overwrite the remote, and Git refused. A commit is ready only if it contains the remote branch's tip. `push` names a diverged branch and pushes nothing. `--force-with-lease` drops that rule, for pushing after an amend or rebase.
14. **Reverting several commits went over the limit.** Each revert commit now takes its own slot, one at a time. Finishing a stopped revert with `--continue` takes a slot too.

### Safety gaps closed (2026-12-23)

15. **No two commits share an author second.** A commit that would land on a taken second moves to the next free one, so a crashed commit is always found again by its second. An explicit `--at` time is still used exactly.
16. **Reservations are file locks.** As Collision resolutions planned, each reservation has a lock file. The lock is handed to the `git commit` gitdrop runs, so a reservation stays alive while Git, its editor or its hooks run, even if gitdrop is killed. A reused process ID can no longer look alive. `crash_recovery.txtar` SIGKILLs gitdrop with the editor open and checks that the slot stays taken, the commit is recorded with its reserved time, and an abandoned slot is freed. Removing the lock handoff makes that test fail.
17. **Recursion guard.** `GITDROP_DEPTH` is passed to every Git gitdrop runs. At depth 8, gitdrop stops with an error, and it refuses to start if the `git` on PATH is gitdrop itself.
18. **Nothing to commit.** A plain commit with nothing staged (or, with `-a`, nothing changed) goes straight to Git for its message. gitdrop neither prompts for a date nor holds a slot. With pathspecs or `-p`, only Git can tell, so it is left to Git.

### Time zones (2026-12-23)

19. **Days in one configured zone; commits on the date they show.** Built as Collision resolution 3 decided. GitHub's docs confirm that the contribution graph places a commit by the time zone stored in its timestamp. The zone is global (`gitdrop limit --timezone NAME`), not per repository: a day should mean the same thing everywhere you work. Default UTC. `setup` names the system zone when it differs; it does not prompt.
20. **Times show the offset, not the abbreviation.** `2026-12-23 02:00 +0530` instead of `02:00 IST (+0530)`, so the queue's columns stay aligned; headers and prompts name the zone (`Today 2026-12-23 (Asia/Kolkata)`). UTC keeps the `UTC` suffix.
21. **`limit --timezone` saves without asking first.** It prints today's count in the new zone right after saving, and switching back is one command, so a confirmation step adds nothing. (Deviation from "shows ... before saving".)

### Remote changes (2026-12-23)

22. **A diverged branch asks which version wins.** These are the user's three versions, plus a merge. Rebase is "gitdrop's version": yours on top with their scheduled times. Keep-remote is "the cloud version". Overwrite (`--force-with-lease`) is "the local Git version". Merge keeps both, but its commit waits for your newest commit. At a terminal `push` lists the remote's commits and asks r/m/k/o/s. Elsewhere it refuses and names `--rebase`, `--merge`, `--keep-remote` and `--force-with-lease`, so a timer never rewrites anything on its own. Rebase and merge need the branch checked out. Keep-remote works on any branch.
23. **Kept commits live under `refs/gitdrop/kept/`, not a branch.** A backup branch would be counted, listed as a lane and pushed by `--all`. A ref outside `refs/heads` is safe from garbage collection and does none of that. The commits stop counting once they are no longer on a branch, as with a reset.
24. **A rejected push fetches.** `push` does not fetch first, which would cost a round trip every time. When Git rejects a push, gitdrop fetches that remote. If the branch now turns out to have diverged, it handles that as above. Git's own "git pull" advice is switched off for gitdrop's pushes (`advice.pushUpdateRejected=false`).
25. **Amending a pushed commit warns.** It is allowed, as in Git, but the warning names `--force-with-lease` before the surprise.

### Catch-up timer (2026-12-23)

26. **The timer is a systemd user unit pair that gitdrop writes and owns.** `gitdrop-push.service` (oneshot, `gitdrop push --all-due`) and `gitdrop-push.timer` (`OnCalendar=hourly`, `Persistent=true`) go in `$XDG_CONFIG_HOME/systemd/user`. Both carry a marker line. Setup refuses to overwrite a unit without the marker, and uninstall removes only marked units. The service sets `GIT_TERMINAL_PROMPT=0`, so a push never hangs on a password, and it copies `GITDROP_CONFIG`/`GITDROP_STATE`/`XDG_*` from the installing shell, so it sees the same repositories. Tests use a fake `systemctl` on PATH. `systemd-analyze --user verify` accepts the units. Not built: a launchd/Task Scheduler equivalent. The README gives cron as the fallback.

### Hooks and inspection (2026-12-23)

27. **The hook carries its own checksum.** Its last line is the SHA-256 of the lines above it, so an edited hook is recognised without the registry. A registry hash would be lost when `uninstall` unregisters the repository, and the next `setup` would then overwrite the edit. A marked hook without the line (from older gitdrop) counts as gitdrop's (narrowed by decision 59). A symbolic link at the hook path is never gitdrop's: it is not replaced, removed or followed.
28. **`stash`, `am` and `commit-tree` stay pass-through.** A stash is not on a branch, so it never counts or leaves. `am` keeps each patch's author and date: other people's patches do not count, and your own count on their original days. `commit-tree` is plumbing; `gitdrop pr` already uses it with explicit dates. The gap is `am --ignore-date`: its commits are dated now, counted, and not scheduled, like any plain commit. The README says so.

### Found by the real-remote check (2026-12-23)

The check ran against a public GitHub repository on the test account, with GitHub's API as the judge. Commits used the account's noreply address. It confirmed:

- `gitdrop push` sent only the due commits, and GitHub holds them with identical SHAs and `+0530` dates. A commit overflowing to tomorrow stayed home, and a plain `git push` of it was refused by the hook.
- **Remote changes.** A commit made on GitHub that the clone had not fetched got the push rejected. gitdrop then fetched, saw the divergence and, with no terminal, refused with the choices. `push --rebase` put the local commit on top, keeping its author and committer time, and pushed it.
- **The contribution graph follows each commit's own offset.** A commit dated 2026-12-23 00:30 +0530 (19:00 UTC on the 22nd) counts on the 23rd. GitHub's contributions API shows 0 commits for the 22nd, even for a query window in UTC that contains that instant, and all 5 commits on the 23rd. This is the rule gitdrop counts by (decision 19). The calendar's one contribution on the 22nd is the day the account was created, with no commits behind it.

29. **A branch is not pushed into an upstream with another name.** `git switch -c feature origin/main` makes `origin/main` the upstream of `feature`, and `gitdrop push` pushed the feature commit onto GitHub's `main`. Git's default (`push.default=simple`) refuses that. gitdrop now refuses too, unless `push.default` is `upstream`, and the hint says how to push it as `origin/feature`. The catch-up timer goes through the same code, so it would have pushed such branches into `main` every hour. (`push_upstream_name.txtar`.) (Decision 96: `--all` and the timer push to the branch's own name, as `git push --all` does.)

### Found by the Git compatibility test (2026-12-23)

`TestGitCompat` runs 161 scenarios twice in identical repositories, once as `git` and once as `gitdrop`, and compares each step and the final repository with commits named by content, so the dates gitdrop sets are not differences. The 37 remote scenarios also ran against the GitHub test repository under per-run ref names. [COMMANDS.md](COMMANDS.md) is the guide built from it.

30. **Pushes the queue does not handle run as `git push` behind the guard.** Tags, `--tags`, `--delete`, `--mirror`, `--prune`, `--atomic` and `<src>:<dst>` refspecs failed with "no local branch". The pre-push guard already checks every ref and the full range each would send, so these run as `git push` and the guard decides. Without the guard (no hook that runs `__pre-push`, or not executable), or with `--no-verify`, gitdrop refuses: nothing would check the dates. Plain branch names, several at once and `HEAD`, stay in the queue, since that keeps the due-prefix behaviour. `--follow-tags` rides on the queued push, so only tags on the commits that leave go. A `+<ref>` refspec is refused like `--force`. (`push_passthrough.txtar`, `push_queue_forms.txtar`.)
31. **The push goes where `git push` would.** `branch.<name>.pushRemote`, then `remote.pushDefault`, then the branch's remote, as Git picks it. A fork workflow pushed to the upstream before. With `remote.<name>.push` refspecs set, Git maps even bare branch names through them, so such a push runs as `git push` (decision 30). `--all` takes each branch's own push remote; Git takes the current branch's. (`push-push-default`, `push-branch-push-remote`, `push-remote-push-refspec`.) Amended 2026-12-24: the queue measures each branch against that push remote too (git's own `%(push:remotename)`). Measured against the upstream, a commit already on the fork stayed `ready` and was "pushed" again every time, and new upstream commits made a valid fork push look diverged. A push remote that is not a configured remote (a typo, or a URL, which has no tracking refs to measure against) is reported by name rather than guessed at. (`push-fork-upstream-moved`, push_fork.txtar.)
32. **A rebase with nothing to do changes nothing.** `--committer-date-is-author-date` implies `--force-rebase`, so an up-to-date `gitdrop rebase` rewrote every commit and the branch fell out of step with its remote. gitdrop leaves the flag out when the upstream is already an ancestor and no option asks for a rewrite (`-i`, `--onto`, `--root`, `-x`, `-f`, `--no-ff`, `--signoff`, `--autosquash`).
33. **A revert's commit is the user's commit.** `gitdrop commit` after a conflicted `revert` or after `revert -n` was refused as a cherry-pick in progress; it now takes a slot. A cherry-pick stays refused: its commit should keep the original's author date, which `cherry-pick --continue` does.
34. **`rebase --ignore-date` and `--reset-author-date` are refused**, like `commit --reset-author`: they date every replayed commit now, so queued commits become due at once and today can go over its limit. `gitdrop git rebase --ignore-date` is the way out. `am --ignore-date` stays a pass-through gap (decision 28).
35. **`-C <path>` works before gitdrop's own commands.** Scripts and editors call `git -C <repo> ...`, and `-C` only changes the starting directory, so it cannot skip scheduling. Several `-C` build on each other, as in Git. `-c`, `--git-dir` and the rest stay refused: they would have to reach every Git command gitdrop runs.
36. **"Not inside a Git repository" is not a usage error.** The command line is fine, so gitdrop prints one line (and the hint) and exits 1, instead of the command's whole usage text and exit 2.

### Found by the GitHub pull-request check (2026-12-24)

The compatibility test gained pull-request flows done by GitHub itself: squash, rebase and merge-commit merges through the API, "Update branch", a protected branch, stacked pull requests and checking out `pull/N/head`. Locally a merger's clone stands in for GitHub. It ran against a public scratch repository on the main account, since GitHub's merge buttons stamp the account's own email on the commits they make. It found:

37. **The timer leaves a gone branch alone.** After a squash or rebase merge, GitHub deletes the branch and `fetch --prune` removes `origin/feature`. The local branch's commits are then on no remote branch, so they looked outgoing, and the hourly `push --all-due` re-created the deleted branch on GitHub every time it ran. A branch whose upstream is configured but whose tracking ref is gone is now marked `gone`: `queue` shows `(gone)`, and `--all-due` prints one line and skips it. An explicit `push` (or `--all`) still pushes it, as `git push` would. (`pr-squash-merge`, `pr-rebase-merge`, `pr-stacked-after-squash`, push_gone_upstream.txtar.)
38. **A branch you name goes to its own name; `-u` replaces the upstream.** `gitdrop push origin feature2` after `git branch -m feature feature2` was refused because the upstream is still `origin/feature`; `git push -u origin feature2` creates `feature2` and moves the upstream there. A named branch now goes to `refs/heads/<name>` like Git's, and `-u` always records it. Only a push with no branch named goes to the upstream (decision 29 applies there). A push anywhere but where the lane drains is checked like a new branch: the outgoing commits it sends must all be due, and there is no divergence prompt, since Git itself refuses a push that does not fast-forward. (`branch-rename-with-upstream`, push_upstream_name.txtar.)
39. **A rejected push fetches only its branch.** After a rejection gitdrop fetched the whole remote to see what changed there. Since Git 2.48 a full fetch also creates `refs/remotes/<remote>/HEAD` (`remote.<name>.followRemoteHEAD`), which plain Git's push never does. It now fetches just the rejected branch. (`push-protected-branch`.)
40. **Git's other push options pass through.** IDEs run `push --porcelain --progress`; gitdrop rejected them as unknown flags. Options that only change how Git talks to the remote or prints (`--porcelain`, `--progress`, `--thin`, `--verify`, `-4`, `-6`, `--signed`, `--recurse-submodules`, `--receive-pack`, `--exec`, `--no-push-option`, `--no-follow-tags` and their negations) go to `git push` unchanged. `--branches` is `--all` (Git 2.46's new name) and `--repo=<remote>` is the `<remote>` argument. The negations of gitdrop's own options (`--no-tags` and so on) stay unknown. (`push-porcelain-progress`, `push-branches-flag`, `push-transport-options`, `push-no-follow-tags`, `push-repo-option`.)
41. **The compatibility test compares identities, not just names.** Its state snapshot replaced every hex string with `H`, which also erased the content-based commit names, tree hashes and index blob hashes it was meant to compare, so two different commits with the same subject looked equal. They now keep distinct prefixes. Merge messages that contain each run's temporary path are compared with the path taken out. No hidden difference turned up when the stricter check ran on all scenarios.
42. **A fork lane rebases onto the fork.** Decision 31's amendment made `push --rebase` in a fork workflow rebase onto the upstream branch (the branch's tracking ref), not the fork's, rewriting commits already on the fork. Caught by push_fork.txtar before release: the rebase target is now the push remote's ref when the push remote is not the upstream.

### Found by the audit (2026-12-24)

A whole-repository audit, with read-only agents on each part and scratch runs as the judge, found:

43. **The timer skips a repository with no remote.** gitdrop registers every repository it is used in, local-only ones too, and `push --all-due` failed there with "no remote to push to", so the timer's service failed every hour. A branch with no remote at all is now skipped by `--all-due`. A push remote that is not a configured remote still fails (a misconfiguration to see), and an explicit push still reports the missing remote, as `git push` does. (push_all_due_no_remote.txtar.)
44. **A duplicate local pull request is a refusal, not a usage error** (like decision 36): one line and exit 1 instead of the whole usage text and exit 2. (pr_lifecycle.txtar.)
45. **The hook falls back to gitdrop's full path.** Git runs the pre-push hook with the PATH of whatever pushes. The hook ran `gitdrop` from PATH, and systemd's PATH lacks `~/go/bin`, where `go install` puts it, so every push the timer made failed at the hook: the timer never pushed anything. An IDE started from the desktop hit the same. The hook still prefers the `gitdrop` on PATH (an upgraded one wins) and otherwise runs the path setup found, the one the timer runs. If neither exists the push fails, as before. Hooks from older gitdrop stay until `gitdrop setup` runs again. (prepush_path.txtar; fixed by a worktree agent.)
46. **A push the queue could not see land is refused.** The queue reads what a remote has from its remote-tracking refs, and `git push` updates one only for a branch the remote's fetch refspecs map. In a single-branch clone (also a `--depth` clone after `git fetch --unshallow`) a pushed feature branch stayed outgoing forever, `-u` could not set the upstream, and every later push and timer run reported the commits "pushed" again. gitdrop now refuses such a push before Git runs, with the `git remote set-branches --add` hint. Negative refspecs are ignored, as `git push` ignores them. Pushes to a URL or another remote are not checked, since the queue does not measure against them. (push_single_branch.txtar; fixed by a worktree agent.)
47. **Discovery reads only what is used.** Every command ran `git status` and `git ls-files --unmerged` for three repository flags that only an unused check (`CheckSupported`) read. Both are gone, with that check.
48. **The guard checks a push to a URL against that URL only.** For a push to a URL the guard left out every commit on any remote's tracking refs, so a commit scheduled for later that had gone to a private backup (with `--no-verify`) went to the real remote by URL. A URL has no tracking refs, so the guard now leaves out only what the pushed ref there already holds. (prepush_url.txtar; fixed by a worktree agent.)
49. **The timer checks each registered root before it pushes.** The registry keeps each repository's last known root, and `push --all-due` opened whatever was there: a deleted clone or an unmounted disk failed the timer every hour, and a repository that took a moved one's place was pushed (every branch, never-pushed ones included) and registered. A root that does not exist, or whose `gitdrop.id` is not the registered one, is now skipped with one line and does not fail the run; the entry stays, so a disk that comes back works again. The timer also clears Git's repository variables (`GIT_DIR` and the rest of `git rev-parse --local-env-vars`, less the `-c` settings, as Git does for submodules): a Git alias in a linked worktree sets `GIT_DIR`, which made every registered repository look like that one, rewrote its registered root and pushed it in their place. (push_all_due_registry.txtar, push_all_due_git_dir.txtar.)
50. **A lease overwrites only a lane that needs it.** `--force-with-lease` took the date-only view of every lane, made for a branch that no longer contains its remote branch (after an amend or a rebase). On a branch that does contain it, say after merging a teammate's commit behind a commit that waits, that view sent the newest due commit below the merge as a forced update, and the teammate's commit left the remote until the merge came due. The lease view now applies only when the lane has diverged; otherwise the push is the usual one. (push_lease_contained.txtar.)
51. **Your address goes through .mailmap before counting.** The count compares each commit's author address after `.mailmap` (`%aE`, so commits under an old address you mapped to your current one still count as yours), but compared it with your raw `user.email`. A `.mailmap` entry for your own address, as projects add to gather a person's addresses under one name, made every commit of yours "another author's", and the limit stopped applying. Your address is now mapped too (`git check-mailmap`, once per command). (commit_mailmap.txtar.)
52. **A commit Git wrote is recorded, whatever Git's exit status.** Git can exit nonzero after writing the commit: Ctrl-C or a closed pipe while it prints the summary. gitdrop canceled the reservation then, so the commit was later adopted as a plain one: a forced commit started to count, and a fixup lost its kind. If HEAD moved, the new commit is now recorded as the entry reserved for it (for `--amend` too), and Git's exit status is still returned. (commit_killed.txtar.)
53. **A fixup reworded into a normal commit is recorded as forced.** A `--fixup` or `--squash` commit takes no slot, since its `fixup! `/`squash! ` subject keeps it out of the count. Edited into a normal subject (in the editor, or later with `--amend`), it counted all the same, with no slot, and the day went over its limit. Its entry is now marked forced, so it does not count, like `gitdrop force`. Asking for a slot instead would need the final subject before Git runs, and the editor decides it. (commit_fixup_reworded.txtar.)
54. **Dry-run options resolve as in Git.** gitdrop let any `--dry-run`, `--short`, `--porcelain` or `--long` make the commit a dry run, so `--dry-run --no-dry-run` or `--short --no-short` skipped scheduling while Git, where the last `--[no-]dry-run` wins and any `--no-<format>` clears the format, made a real commit: dated now, with no slot, past a full day. The parser now follows Git's rules. (gitargs table tests.)
55. **Reusing a message never reuses its date.** `-C`/`-c`/`--reuse-message` take another commit's authorship, author date included. `commit --amend -C <old>` moved the amended commit to the old commit's day (an amend in place must keep its own date), and a trailing `--no-date`, passed through to Git, cancelled gitdrop's `--date` so a new commit took the old date instead of its slot. The amend now passes the amended commit's own author date, and `--no-date` is gitdrop's: it only takes back an earlier `--date`. (commit_reuse_date.txtar.)
56. **`revert -s` is `--signoff`.** The table of options that take a value is shared by merge, pull, cherry-pick and revert, and has `-s <strategy>` for merge and pull. For revert, `-s` swallowed the next revision, so `revert -s A B` handed both to one `git revert`: two revert commits under one slot. (revert_signoff.txtar.)
57. **A copy of a merge is refused without `-n`.** A cherry-picked copy keeps the original's author date so the two count once. Merges never count, so the copy of one (`cherry-pick -m 1`) is an ordinary commit that counted under the merge's date with no slot. `cherry-pick -m` now needs `-n`, which leaves the changes for a scheduled `gitdrop commit`. Scheduling the copy directly would need a date for `git cherry-pick`, which has none. Both options are read as Git reads them, so a cluster (`-xm 1`, `-nm 1`) and an abbreviation (`--main`, `--no-co`) count too; a first version missed `-xm 1`. (cherry_pick_merge.txtar, `refuse-cherry-pick-mainline`.)
58. **`pull --rebase=<false value>` merges.** Any `--rebase=<value>` was taken for a rebase, so `--rebase=no`, `off` or `0` (Git's false values, in any case) ran as plain `git pull`, and its merge commit was dated by the real clock, before the local commit it merged. They now count as `--no-rebase`. (pull_rebase_no.txtar.)
59. **Only the exact old hook is gitdrop's.** Decision 27 took a marked hook without the checksum line (from older gitdrop) as gitdrop's, so setup replaced and uninstall deleted a hook you had built on that marker, or edited, with no backup. A checksum-less hook is now gitdrop's only in the exact form older gitdrop wrote (one `exec` of `gitdrop` or of its full path); anything else counts as edited and is kept unless `--force-hooks`. (setup_hook_old_edited.txtar.)
60. **`pr merge` does not move a base under a rebase.** A working tree rebasing (or bisecting) the base branch has a detached HEAD, so `pr merge` did not see the branch as checked out and moved it with `update-ref`; finishing the rebase then failed or threw the merge away. It now checks the base still points where it did, then moves it with `git branch -f`, which refuses such a branch the way Git does. The reflog line is Git's `branch: Reset to ...` now. (pr_merge_rebasing.txtar.)
61. **A branch with nothing new still moves its remote branch.** A lane holds the commits on no branch of its remote, so a branch whose commits were all on the remote under another branch had an empty lane, and `push` said "nothing to push": staging fast-forwarded to main never moved `origin/staging`, and `push -u origin release` for a branch cut from `origin/main` created nothing and set no upstream. When the lane is empty but the remote branch is missing or behind, an explicit push now sends the tip (no date to check: nothing in it is new to the remote) and says `(no new commits)`. `--all` and the timer skip such branches, since publishing every local branch with nothing of its own is not something to do unasked. (push_tip_on_remote.txtar.) (Decision 95 narrows this: the commits it carries must be due, as they are new to that branch.)
62. **The timer leaves remotes with push refspecs alone.** `remote.<name>.push` sends a push elsewhere (Gerrit's `refs/heads/main:refs/for/main` puts it up for review), and `gitdrop push` hands such a push to `git push` (decision 31). The timer pushed every lane straight to `refs/heads/<branch>`, past the review step. `push --all-due` now skips a lane whose remote has push refspecs, with one line; `push --all` still ignores them, as `git push --all` does. (push_all_due_refspec.txtar.)
63. **Only a wrong command line is a usage error.** Like decisions 36 and 44: the other refusals of `pr` (no such pull request, it is closed or merged, a branch is gone, nothing to propose, a detached HEAD, a base gitdrop cannot guess) and `revert`'s "nothing to revert in <range>" printed the whole usage text and exited 2. They print one line (and a hint) and exit 1 now. A missing argument, a bad `--state` or `-m` left out stay usage errors. (pr_lifecycle.txtar, revert_signoff.txtar.)
64. **`--porcelain` keeps stdout machine-readable.** Decision 40 passed `--porcelain` through for IDEs, but gitdrop's own summary (`main: pushed 1 commit ...`, `nothing to push`) followed Git's `Done` on stdout. With `--porcelain` those lines go to stderr. The `<from>` of a queued push stays a commit ID: naming the branch instead could send a commit made while the push runs. (push_porcelain.txtar.)
65. **`--keep-remote` does not move a branch another working tree has checked out.** For a branch that is not the current one, keep-remote moved the ref with `update-ref`. Checked out in another working tree, that tree kept its files and index, so its next commit undid the remote's commits. It now checks the branch has not moved, then uses `git branch -f`, which refuses such a branch as Git does; the hint says to push from that working tree. (diverge_keep_worktree.txtar.)
66. **A worktree or a copy does not take over the registry entry.** `register` took any change of root for a move. A command in a linked worktree moved the entry there, so after `git worktree remove` the timer skipped the repository as gone; a command in a `cp -r` copy made the timer push the copy instead of the original. The entry now moves only when the old root no longer holds the repository (missing, or another `gitdrop.id`). A copy now gets its own id (decision 75). (register_worktree.txtar.)
67. **The repository ID is created under the state lock.** Two gitdrop commands starting at once in a new repository both found no `gitdrop.id`, each made one, and each registered its own: eight at once made eight registry entries, and a queue entry recorded under a losing ID was lost to the others (a forced commit would then count). The ID is now read, and created, while holding the state lock. (TestConcurrentFirstUseAgreesOnOneID.)
68. **Push options keep their order.** Git reads them in order, so a later option overrides an earlier negation. gitdrop put its own `-o` and `--follow-tags` ahead of the pass-through options, so `--no-push-option -o ci.skip` sent no option and `--no-follow-tags --follow-tags` followed no tags. Both are pass-through options now, kept in the order given. An empty value stays attached (`--exec=`), where Git would otherwise take the next argument for it. (push_option_order.txtar.)
69. **A merge's other side counts when it is not spelled out.** A merge commit is dated after both sides, but the floor took only the revisions named, so `gitdrop merge -` (the previous branch) and a bare `gitdrop merge` (the upstream) were dated now, before a commit of that side scheduled for later. `-` now stands for `@{-1}` and no revision for `@{upstream}`, as in Git. (merge_floor.txtar.)
70. **`doctor` flags a gitdrop hook older than the one `setup` writes.** Decision 45 changed the hook to fall back to gitdrop's full path, but a repository set up before kept the old hook, which finds gitdrop on PATH only; the timer's pushes there failed at the hook while `doctor` said `ok`. `doctor` now warns when gitdrop's own hook is not the text this gitdrop writes, and says to run `gitdrop setup`. (prepush_path.txtar.)
71. **A rebase counts as a no-op only with options known to change nothing.** `rebaseIsNoop` read the branch names with the merge and cherry-pick option table, where `-m` takes a value, so `gitdrop rebase -m main` hid `main` and checked the upstream; an upstream the branch already contains made gitdrop leave out `--committer-date-is-author-date`, and every replayed commit took the time of the rebase. Abbreviations (`--inter`), clusters (`-fi`) and `-` (the previous branch) slipped past the old list of options that do work the same way. Any option outside a short list of harmless ones (`-q`, `-v`, `-n`, `--stat`, `-m`, `--apply`, `--[no-]verify`, `--[no-]autostash`) now means Git decides. Left: a bare rebase uses `--fork-point`, which can drop commits of a rewound upstream even when the upstream is an ancestor; that rebase is still taken for a no-op. (rebase_merge_flag.txtar.)
72. **`commit -z` is a dry run, and the commit parser is fuzzed against Git.** Git reads `-z`/`--null` as `--porcelain` after all options, so `gitdrop commit -z -m x` only printed the status; gitdrop expected a commit (and over the limit asked for a date for nothing). `ParseCommit` now reads it as Git does. `FuzzParseCommitAgreesWithGit` builds command lines from exact, abbreviated and negated options and values that look like options, runs each through `ParseCommit` and then `git commit`, and fails when they disagree on whether a commit is made, whether it amends, or whether it is a fixup. Its seeds run with `go test`; 30,000 fuzzed lines found only this. (commit_git_test.go.)
73. **`uninstall` in a copy no longer touches the original.** A `cp -r` copy carries the original's `gitdrop.id`, so `gitdrop uninstall` there removed the original's registry entry (the timer stopped pushing it, silently) and `--purge` deleted the original's queue and pull requests. A first fix refused uninstall in a copy; decision 75 replaced it, since a copy now has its own ID before uninstall runs. (uninstall_copy.txtar.)
74. **A lane is measured from merge bases, not by Git's walk of the remote.** A lane was `git log <tip> --not --remotes=<remote>`. Git cuts that walk short when commit dates run backwards (it stops a few commits after only excluded ones are left), and gitdrop makes such dates on purpose: a scheduled commit is dated later than a plain one made on top of it. A long 64-seed random-history run hit it twice: a branch whose commits were all on another remote branch still showed them as outgoing, and a commit-graph does not fix the plain walk. The lane is now `<tip> --not <merge bases>`, where the merge bases (`git merge-base --all <tip> <remote branches>`) are exact. It costs one more Git run per branch (about 1.5 ms). A false outgoing commit is still possible in theory, behind a merge whose other side has more than a few backward dates. (TestLaneWithCommitDatesRunningBackwards; seeds 1043 and 1045.)
75. **A copy gets its own ID.** Sharing the original's ID, a command in a `cp -r` copy reconciled the original's queue with the copy's commits: an entry whose commit the copy lacked was dropped, and the original then re-adopted that commit as made outside gitdrop, losing its kind (a forced commit started to count). When the registry entry belongs to another root that still holds the repository under another Git directory, the copy now gets a new ID and its own entry, the first time gitdrop runs there. A linked worktree shares the Git directory and keeps the ID. The copy is then a repository of its own: its queue starts from its commits (adopted), it has the default limit, and the timer pushes it like any registered repository. (copy_own_id.txtar.)
76. **The timer's push has a time limit.** A oneshot service has none, and systemd starts no new run while one is active, so a push hung on a dead connection (a laptop resumed on another network, say) stopped the timer for every repository until it died. The service now has `TimeoutStartSec=30min`; the next hourly run tries again. Units written before this keep no limit until `gitdrop setup --global --timer` runs again. (timer.txtar.)
### Found by reviewing the audit (2026-12-25)

A review of the audit's fixes, with agents fixing separate files in parallel and a test that failed first for each fix, found:

77. **The timer never creates a remote branch.** `push --all-due` pushed every lane with commits, so a branch never pushed (`git switch -c experiment`, then one commit) was published within the hour, and in a fork workflow a branch the fork deleted after its pull request merged came back every hour (the gone check covers only the upstream remote). The timer now pushes a lane only when its remote branch exists as of the last fetch (`Lane.Base`); otherwise it says so in one line, and only an explicit `gitdrop push` creates the branch. A new branch whose commits are all scheduled therefore needs one manual push once the first is due. Limit, marked `shortcut:` in the code: the timer trusts the last fetch, so a branch deleted on the remote but not yet pruned here is still re-created (`fetch.prune` avoids it). (push_all_due_new_branch.txtar; push_single_branch.txtar now expects the timer to skip the unfetched branch.) (Decision 96: the check is for the branch's own-name remote branch.)
78. **`push.default=nothing` is honoured.** Under it Git refuses `git push` and `git push <remote>` without a refspec; `gitdrop push` pushed the current branch anyway. It now refuses the same forms in Git's words and hints at `gitdrop push <remote> <branch>`. A named branch, `--all`, the timer and `remote.<name>.push` refspecs work as in Git. Decision 90 handles `matching`, `current` and `upstream`. (push_default_nothing.txtar.)
79. **On a push to a URL or an empty remote, the guard checks only your own commits.** With no remote-tracking refs to subtract (a URL, a remote never fetched, a new empty repository), the guard checked the whole pushed history, so a teammate's commit with a wrong future date blocked the push. There it now checks only commits authored or committed by you, after `.mailmap` (the daily count's identity). The committer matters because gitdrop never changes it: a commit scheduled with `--author=<someone>` is still held. Remotes with tracking refs are checked as before. (prepush_own_commits.txtar; TestMailmapAppliesToMappedEmail covers the committer's mapped email.)
80. **A failed commit no longer claims another command's commit.** Decision 52 keeps the reservation when HEAD moved although Git exited nonzero. But `gitdrop commit` holds only its reservation's lock while Git and its editor run, so a second `gitdrop commit` can commit in between; when the first editor was then left empty, HEAD had moved to the second command's commit and the first claimed it too: a false "#1 queued" line and two stored entries for one commit. A moved HEAD is now taken only if no queued entry already holds it; otherwise the reservation is canceled. `commit --amend` had the same flaw ("amended" for the other commit) and gets the same rule. A commit made in that window with plain Git, or by a gitdrop command that has not recorded it yet, could still be taken; decision 86 closes that. (commit_race.txtar.)
81. **`uninstall` also removes the hook where `setup` put it.** Setup records the hook's path in the registry, but uninstall looked only in the current hooks directory, so after `core.hooksPath` changed (Husky's `.husky`) the old `.git/hooks/pre-push` stayed, ran again once the setting went away, and failed every push once gitdrop was gone. Uninstall now applies the same rules to the recorded path (gitdrop's unchanged hook is removed, an edited one only with `--force-hooks`, anything else is left with a message), but only when that path is inside the repository: after a move it is the old place, where another repository may be now. (uninstall_hooks_path.txtar.)
82. **Wrapper options are read as Git reads them.** merge, rebase, cherry-pick, revert and pull checked their own options by exact spelling, but Git reads a long option by any unambiguous prefix and short options in clusters. So `rebase --ignore-d` got past the refusal and dated every replayed commit now (scheduled commits fell due early); `rebase --cont` failed, because gitdrop added `--committer-date-is-author-date`, which an action refuses; `merge --cont` was dated after the upstream instead of `MERGE_HEAD`; `revert -sn` asked for a slot no commit would use; and `pull --no-reb`, `--reb` and `-qr` got the wrong dates. One matcher (`lastOpt`) now reads every such check as Git does, with each command's value-taking short options ending a cluster; `pickOpt` and the exact-match checks are gone. Git itself refuses abbreviated long options for revert and cherry-pick, so `gitdrop revert --cont` still fails, with Git's usage message (on a full day at a terminal, after asking for a date). A value given as the next argument (`-X ours`, `-m <msg>`) was still read as a revision; decision 89 fixes that. (rebase_abbrev, merge_abbrev, revert_abbrev, pull_abbrev; TestLastOpt.)
83. **Dead code removed.** Nothing read the commit parser's `Reuse` and `Message` fields, the `recovery` error kind, the registry's `tool_version`, `runRecorded`'s `pr` argument (always 0), `scheduled.pr` (never set), the scheduler's `recovery_required` status (nothing set it; see the deviations below), or three entries of the merge and revert option table (`--onto`, `--upstream`, and a `-x: false` that did nothing). They are gone. `hook_path` stays: uninstall reads it now (decision 81). A registry file written before still loads; its `tool_version` is ignored.
### Found by the second review (2026-12-25)

A second round took what the first left open, again test first, and measured gitdrop on a large repository:

84. **`uninstall` always looks in Git's default hooks folder too.** When uninstall left an edited hook at the recorded path, its message said `--force-hooks removes it`, but uninstall had just forgotten that path with the registry entry, so `gitdrop uninstall --force-hooks` found nothing. Uninstall now also checks `<git dir>/hooks/pre-push`, where such a hook stays after `core.hooksPath` changes, so the advice works. A recorded path outside the repository is still left without a word: after a move it is another repository's, and a shared hooks folder guards other repositories. (uninstall_hooks_path.txtar.)
85. **A branch the remote already has costs no history walk.** Every command reconciles the queue, and that ran `git merge-base` and `git log` for each local branch. In a repository with 20,000 commits, 300 remote branches and 21 local branches, `gitdrop queue` took 0.33 s with every branch pushed, and a commit 3 s with every branch ahead. A branch whose tip is one of the remote's branch tips now skips both: its merge base is its tip, so nothing is outgoing. Branches with local commits still walk; a commit-graph (`git maintenance start`, or `git commit-graph write --reachable`) made those walks three times faster in the same repository. (TestPushedBranchSkipsTheWalk.)
86. **A failed commit takes the new HEAD only if it has the reserved time.** Decision 80 took a moved HEAD unless a queued entry already held it, so a commit made in that window by plain Git, or by a gitdrop command that had not recorded it yet, could still be claimed: a `gitdrop force` in another terminal came out as `#4 queued … (forced)` for the wrong command, and a plain `git commit --amend` as `#3 amended`. Each scheduled commit gets its reserved second as its author time, and that second is how gitdrop finds the commit again. So a moved HEAD is now taken only if its author second is the reserved one; for `--amend`, only if it is the old commit's, which an amend keeps. Any other commit is adopted as made outside gitdrop and counts as usual. `held()` is gone. (commit_race.txtar, with two plain-Git variants.)
87. **No two commits share a second, and the date prompt offers a free slot again.** Two worktrees at the date prompt could both press Enter on the same offer and get commits with the same author second, which breaks decision 86's rule. An exact time that a commit or reservation of the repository already holds is now refused (`requested time is taken by another commit`), from `--date … --at …` and from a prompt answer. After any refusal the prompt offers a slot that is free now instead of repeating the refused one. `y` and `yes` accept the offer, like Enter. (commit_prompt_race, commit_prompt_answers, commit_at_taken.)
88. **Concluding a merge refuses `--date`; `--fixup=reword:` is scheduled.** `gitdrop commit --date` or `--at` while concluding a merge was silently ignored; merge commits never count and are dated after both sides, so both are refused now, with a hint. `gitdrop commit --fixup=reword:<c>` with nothing staged was taken for "nothing to commit" and ran plain Git on the real clock, unrecorded. Fixups now always take the scheduled path (a plain fixup with nothing staged still gets Git's "nothing to commit" and holds no slot). `--amend --author` was checked and needs no change: the entry follows the amended commit, and the count drops by one when the author is no longer you. (merge_conclude_date, commit_fixup_amend_reword, commit_amend_author.)
89. **Each wrapper reads option values as its Git command does.** Decision 82 still read a value given as the next argument as a revision: `revert -sX ours HEAD` failed on `ours`, and `merge -qm msg` dated the merge before the upstream. Each command's option rules now live in one table, `cmdOpts`: the short options that take a value, the long ones that take a value, and whether long names must be exact. `lastOpt` and `splitRevs` both read it; `valueOptions` and `positional()` are gone. revert and cherry-pick take long options only by their full names, as Git does, so `--cont` and `--main` go to Git, which refuses them before any date is asked for. `gitdrop revert` with no commit goes to Git unchanged (its usage, exit 129). When several commits are picked, Git gives every copy one committer date. So when a later pick's author date comes before an earlier one's, gitdrop raises that shared date so no copy is dated before its parent. `rebase --no-committer-date-is-author-date` was checked: it overrides gitdrop's flag as in Git, replayed commits get now as their committer date, and a commit scheduled for later is still held by the queue and the guard. Left: `cherry-pick --continue` after a stop does not raise the date for remaining picks that are out of order among themselves. (TestSplitRevs, TestLastOpt, merge_floor, revert_signoff, revert_abbrev, cherry_pick_merge, cherry_pick_order, rebase_no_committer_date; compat case revert-no-commits.)
90. **`push.default` `matching`, `current` and `upstream` act as in Git, and the timer skips a push remote that is not a remote.** Under `matching`, `gitdrop push` pushed the current branch and could create a remote branch. It now pushes every branch that the remote has under the same name (as last fetched), each with only its due commits, to the current branch's push remote or to the remote named. A diverged branch is refused while the others go, and the push exits 1. Under `current`, a branch whose upstream had another name was refused; it now goes to its own name. Under `upstream`, `gitdrop push other` pushed to `other/<branch>`; it is now refused in Git's words. A branch whose push remote was a typo or a URL failed the timer every hour; the timer now prints one line for it and exits 0, and an explicit push still fails. Left, under `matching`: a branch whose lane drains into another remote, or whose upstream has another name, is not matched; a branch with nothing outgoing is never moved; and a detached HEAD with no remote named is still refused. (push_default_matching, push_default_modes, push_all_due_bad_push_remote.)
91. **Commands that run Git label only their own commits, and a remote's commits are not new.** `gitdrop merge`, `cherry-pick`, `pull`, `pr merge`, and a merge concluded with `gitdrop commit` labelled every entry adopted while they ran, so a commit made meanwhile in another worktree showed as theirs. They now label only the commits between the old HEAD and the new one. And `claimNew` recorded merge commits that a remote already had: a fast-forward pull over 50 upstream merges stored 50 "gitdrop pull" entries, and a first pull into an empty repository stored every merge among the newest 1000 commits. Commits reachable from a remote-tracking branch are now left out, measured with merge-base as the queue does. `git var GIT_AUTHOR_IDENT` was checked: each command runs it at most once. `tagNew`, which labelled without that filter, is gone. (recorded_other_commits, pull_upstream_merges, pr_merge_other_commits.)
92. **`pr` edge cases.** `pr diff 1 f.txt` put the range after the path, so Git read `main...feature` as a path; the range now goes first, as in `git diff base...head <args>`. `pr merge --rebase` of an orphan branch said it "contains a merge commit"; a root commit is now replayed against an empty base commit (a commit, not a bare tree, because Git before 2.45 takes only a commit as the merge base). `pr merge -d` run in the worktree that has the branch, while another worktree has the base, merged and then failed; it now keeps the branch and says why. A `pr merge` re-run after a kill made an empty squash commit, or stopped on a conflict with its own rebased commits. A squash now makes no commit when the base already has every change, and a rebase skips commits the base already has, as `git rebase` does. `pr list` rewrote `prs.json` on every run; it only reads it now. A pull request merged already with `git merge` was checked: `pr merge` marks it merged without a commit. Left: in `pr diff`, an option whose value is the next argument, placed before the number (`--diff-filter M 1`), is still read as the number; `--diff-filter=M` works. (pr_diff_paths, pr_merge_orphan, pr_merge_delete_here, pr_merge_rerun, pr_list_readonly.)

### Found by testing against the lab repository (2026-12-30)

A third round replayed every earlier report against `gitdrop-lab` and fresh clones of it, fixed what was confirmed, test first, and wrote each fix's test so it fails on the code before it:

93. **A branch is named by its ref.** With a tag sharing a branch's name, `%(refname:short)` says `heads/dup`; `push` on `dup` said it had no commits, and `push --all` created `refs/heads/heads/dup` on the remote. Branches are now read with `%(refname:lstrip=2)`. (push_tag_same_name; TestBranchesAndContainment.)
94. **`pr merge` never reports a merge Git did not make, or deletes moved work.** `branch.<base>.mergeOptions=--squash` turned the fast-forward of a checked-out base into a staged change: the base stayed put, yet the pull request was marked merged and `-d` deleted its branch. The fast-forward now passes `--no-squash --commit`. And `-d` deleted the branch even when it gained commits while the merge ran; it is kept when its tip is no longer the one merged. Limit, marked `shortcut:`: a commit made between that check and `git branch -D` is still lost. (pr_merge_merge_options, pr_merge_head_moved.)
95. **Push holds your commits the destination branch lacks.** A lane holds only commits on no remote-tracking branch, so a later-dated commit of yours on another tracking ref was carried out unchecked when the remote branch moved: a stale ref of a branch the remote deleted, the fetch URL's refs when the push URL is another repository, or a second remote named on the command line. Before moving a remote branch, push now lists your commits (authored or committed by you, after `.mailmap`) that it does not have, as last fetched, and waits while any is dated later. This narrows decision 61. It also closes a lane longer than 1000 commits, whose oldest commits the lane never read. (push_future_elsewhere, push_truncated_lane.)
96. **`push --all` goes to each branch's own name, as `git push --all` does.** It went to the upstream: a branch tracking `origin/main` was refused under `simple`, `current` and `nothing`, and under `upstream` its work landed on `origin/main` (the timer did that every hour). The timer skips a branch until its own-name remote branch exists (decision 77), so such a branch no longer fails it either. (push_all_other_upstream; push_upstream_name.)
97. **`commit --amend --date` keeps a commit what it was.** It scheduled the new HEAD as a plain commit: a forced commit then counted, a fixup was refused on a full day, and a merge could be dated before its second parent. A forced commit stays forced and a fixup a fixup, so neither takes a slot; `--date`/`--at` are refused for a merge commit, as when concluding one (decision 88). (commit_amend_date_kinds.)
98. **An explicit push of a branch behind its remote is refused**, as `git push` rejects it (exit 1); it said "nothing to push" with exit 0. `--all` and the timer still pass such a branch by. (push_behind.)
99. **`push --merge` merges the remote-tracking branch even when a local branch shadows its name** (a local `origin/main`); the full ref is passed then. (diverge_merge_shadowed.)
100. **`revert` refuses the states `commit` refuses** (detached HEAD, shallow clone), since each revert commit is scheduled the same way. (revert_refusals.)
101. **Today's commit never rolls past midnight.** At 23:59:59 with that second taken, the next free second is tomorrow's midnight: the commit landed tomorrow, said "2 of 2 on <today>", and put tomorrow over its limit. Such a commit now goes to the next day with room, and one asked for today with no time is refused. (TestTodayDoesNotRollIntoTomorrow.)
102. **A squash merge's slot is reserved until its commit is on the base**, as `gitdrop commit` reserves one; two concurrent squashes got the same second and went over the limit. The merge line also says when a squash goes to a later day. (pr_squash_race, pr_squash_full_day.)
103. **Every alias that would run `commit` as plain Git is refused.** The check read the current directory's config without the global options, one alias deep: `gitdrop -C repo ci`, `gitdrop -c alias.save=commit save`, an alias of an alias, and `help.autocorrect` in the `-C` repository all made a plain commit. The config is read with the same global options, and aliases are followed to a command. (passthrough_alias_bypass.)
104. **"-" is the previous branch only where it is a revision.** `merge -m -` was dated after the previous branch; `revert -` and `cherry-pick -` ran as plain Git. (merge_dash_value, revert_dash.)
105. **`push --keep-remote` twice in one second** saves under `<name>-2`, where it failed. (diverge_keep_twice.)
106. **A push gitdrop could never see land is refused.** With a custom fetch destination (`refs/remotes/myorigin/*`) pushed commits showed as blocked forever; push now refuses and says how to fetch into `refs/remotes/<remote>/`. (TestFetchDests, push_custom_fetch_dest.)
107. **Messages say what was recorded.** The queued line of a fixup recorded as forced, or of another author's commit, now agrees with `queue --explain`; an invalid `GITDROP_NOW` is reported; a skipped DST time keeps its seconds; `uninstall` from a linked worktree names the registered root. (commit_queued_line, now_invalid, uninstall_worktree; zone_test.)
108. **Confirmed, left as limits** (below): the counting of an amended commit's original while another branch still has it, a remembered pushed-then-removed commit moving day after a time-zone change, the timer creating a branch at a push URL whose fetch URL already has it, and a plain commit made in the very second a failed `gitdrop force` reserved. Checked and not bugs, as plain Git does the same: `revert` during a stopped cherry-pick, `rebase -C1` dropping the committer date, and merging an unrelated orphan branch.

### Not built as planned (deviations)

- **Dead reservations.** One is finalized if a commit with its reserved author second exists, and canceled otherwise. There is no `recovery_required` state and no expected-HEAD check. (Liveness is a file lock now; see decision 16.)
- **Old entries.** Dropped entries are marked automatically, and finished entries beyond the newest 1000 are pruned. `doctor` does not offer cleanup.
- **Missing tooling:** `queue --explain` shows no ref per commit, and the ledger stores no allocation inputs. (The recursion guard, the random-history test, `queue --explain` and a multi-process commit test exist.)
- **Read-only commands write state.** `queue`, `plan`, `limit` and `doctor` refresh the queue file (reconcile it with Git) and register the repository on first use. They never change Git. (`pr list`, `pr view` and `pr diff` only read; decision 92.)

### Known limits (also in TESTING.md)

- A squash-merged pull request's commits count twice until its branch is deleted (`gitdrop pr merge N --squash -d` avoids it).
- A rebase keeps each commit's time, so a rebased commit can be dated before its new parent. It still leaves only together with that parent.
- In a repository without a remote, entries older than a branch's 50 newest commits are marked dropped.
- A global `core.hooksPath` makes `gitdrop setup` install the hook in that shared directory, so it guards every repository that uses it.
- Plain `git commit` is not scheduled; it is counted the next time gitdrop runs.
- `push.default=matching` moves only branches with commits to send: a branch that is behind, or whose upstream has another name, is left out, where Git would try it (decision 90).
- After a stopped `cherry-pick` of several commits, `--continue` does not re-date the remaining copies if they are out of order among themselves (decision 89).
- In `gitdrop pr diff`, an option whose value is the next argument goes after the number or takes `=` (`--diff-filter=M`) (decision 92).
- In a big repository, every branch with commits the remote lacks costs one history walk per command; a commit-graph (`git maintenance start`) makes it about three times faster (decision 85).
- An amended (or squash-merged) commit's original still counts while another branch has it: both are reachable and would both be published (decision 108).
- A commit pushed and then removed from the remote is remembered by its second only, so after `limit --timezone` changes the zone it can fall on another day (decision 108).
- The timer trusts the last fetch: with a push URL that differs from the fetch URL, it can create a branch the push URL lacks (decision 108; decision 77's shortcut).
- A failed `gitdrop force` can take a plain commit made in the same second as its own (decision 108); the fingerprint is the second.

## Assumptions and Decisions for This MVP

These choices make the existing README implementable. Revisit them explicitly if product requirements change; do not leave behavior to individual task implementers.

- Naming (decided): the executable and command are `gitdrop` (it is not a Git subcommand, so there is no `git drop`). The repository is `git-drop` and the Go module is `github.com/Naveen77qwerty/git-drop`. The earlier `git-drip` spelling is retired. Environment overrides are `GITDROP_CONFIG` and `GITDROP_STATE`; default directories are `$XDG_CONFIG_HOME/gitdrop` and `$XDG_STATE_HOME/gitdrop`.
- Caps are configurable at every level (decided): a global default `daily_limit` applies to each registered repository, and a repository may override it. Every repository starts at 20 and changes only by its own override. There is no cross-repository total. A single global state lock still serializes reservations across repositories.
- **Dates (decided):** `gitdrop commit` runs the real `git commit` with `GIT_AUTHOR_DATE` and `GIT_COMMITTER_DATE` both set to the allocated time, written with the configured timezone's offset, so the commit is created already carrying its final dates. Dates are always passed explicitly, even for a commit that keeps the real time, so every gitdrop commit's author second is known and unique within the repository (the allocator never hands out the same second twice) and serves as its fingerprint (see "Collision resolutions"). Nothing is amended or rewritten afterwards and commit IDs never change. To GitHub (or any remote) it is simply a commit made at that time, so which of the two dates a site displays no longer matters. Commits made with plain `git commit` are untouched and are picked up ("refreshed") into the ledger the next time gitdrop runs.
- **Counting (decided): derived from the repository.** A day's usage is the number of distinct non-merge commits by the current user (matched on mailmap-aware author email, `%aE`) whose author date falls on that day *in the offset the commit itself carries* (GitHub's rule), deduplicated by the key (author email, author timestamp, subject) so a commit and its copies from amend, rebase or cherry-pick count once, found with `git log --branches --remotes HEAD` over a window starting two days before local midnight, minus commits exempt from the cap (`fixup!`/`squash!`/`amend!` subjects, and commits the ledger marks as forced), plus reservations still in progress. Because the repository is the source of truth, `--amend`, `reset`, `rebase`, autosquash and plain `git commit` all keep the count right with no bookkeeping, and plain-git commits are counted whenever a gitdrop command next runs. A day is `00:00:00` through `23:59:59.999999999` UTC. The ledger keeps what Git cannot: reservations, the force marks, and an audit trail.
- **Allocation rule (decided):** while today (in the configured timezone) is under its limit a commit keeps its real time and needs no explicit dates. When today is full the commit goes to the next day with capacity (tomorrow, else the day after, and so on, up to 3650 days) at the first free spread-out slot: 00:00 local wall-clock time in the configured timezone, then one hour apart. If the limit would not fit at one-hour spacing (limit above 24) the spacing shrinks to `24h/limit` so the cap is never exceeded.
- **User chooses date and time (decided):** when a commit overflows, the commit flow prompts for the date and time and offers the rule above as the default. A date alone takes the first free slot on that day; a date and time is used exactly. An explicit date at its limit is refused with a message naming the date and limit, never silently moved. Dates and times in the past are refused. With no terminal (for example a commit made from an IDE) the default is used without prompting. The prompt itself belongs to the commit flow (Task 7); the scheduler only supplies the default and validates the answer.
- A reservation consumes capacity while pending or awaiting recovery. Canceling a reservation frees capacity only after confirming no associated commit was created.
- The default daily cap is **20 commits per day** per repository (decided). It is configurable, must be a positive integer, and can be changed globally or per repository.
- gitdrop's own commands (`commit`, `force`, `push`, ...) support only a named branch in a non-bare, non-shallow repository. Linked worktrees, a new repository's first commit, and `--amend`/`--fixup`/`--squash` at a rebase stop are allowed; new commits during a rebase, merge, cherry-pick or revert are refused with a hint naming the Git command to finish it (see "Collision resolutions"). They fail before changing refs or state, except for the documented reservation record that can be safely canceled. All other Git commands pass through unchanged.
- Commit scheduling does not use commit hooks. The only managed hook is `pre-push`, the safety net for an ordinary `git push` (it refuses commits dated in the future); `gitdrop push` computes an explicit safe ref update. Hooks can be bypassed or removed (for example `git push --no-verify`), so local enforcement cannot protect against a deliberately bypassed hook, and plain `git commit` cannot be scheduled because nothing intercepts it.
- If an interrupted `gitdrop commit` cannot be proven recoverable, stop and record a recovery condition. Never silently make a second commit, reset a branch, delete user data, or discard a commit.
- Network access is not used by the application except when the user invokes a push and native Git contacts the configured remote.
- Automated tests use temporary local bare remotes. Real-remote and commit-timing checks (for example how GitHub shows scheduled dates) run only against the user's dedicated GitHub test account, never their main account. Credentials are requested from the user when first needed and are never written to the repo, plan or logs.
- Command names (decided): `gitdrop commit` creates a scheduled commit and takes `--date YYYY-MM-DD [--at HH:MM]` to choose the time without the prompt; `gitdrop force -m MESSAGE` is a commit that bypasses the cap and is marked as an override. `init`, `config` and `status` are Git's, so gitdrop's equivalents are `setup`, `limit` and `queue`. `gitdrop git <args>` always runs Git (an escape hatch for names gitdrop owns). Changing the date of an existing commit is `gitdrop commit --amend --date ...`.
- **Git compatibility (decided; superseded in part on 2026-12-22, see "Superseded decision" under Status):** gitdrop is Git plus time. Any command gitdrop does not own passes straight to `git` with its streams and exit status (built; Task 1.3). Names gitdrop owns or will own are reserved and never fall through to Git, because plain `git commit` or `git push` would skip scheduling and the push guard. Commands that create commits themselves (`merge`, `cherry-pick`, `revert`, `pull`, `rebase`) are not scheduled in the MVP; they count after the fact and `queue` warns if a day is over its limit.
- **Commit options (decided):** see the table under Task 7.2. `--amend` keeps the author date (so it never changes the count) and sets the committer date to the later of the old committer date and now; `-C/-c` reuse message and author identity but take the scheduled dates; `--fixup/--squash` commits are exempt from the cap and keep the real time. Git's own `--date` and `--reset-author` are refused.
- **Push guard date (decided):** a commit is "in the future" if the later of its author and committer date is in the future, so a plain `rebase` (which sets the committer date to now) or any other history command cannot leak a future-dated commit.

## Running when the computer is off (decided)

Nothing on a powered-off machine can run, but nothing needs to: every commit is created with its final dates at commit time, so a commit scheduled for 02:00 yesterday already says 02:00 yesterday when the machine boots. Nothing is re-dated after start-up; only the push has to catch up.

- **Catch-up:** a one-shot command, `gitdrop push --all-due`, pushes every due commit in every registered repository (the push guard still withholds anything dated in the future). A systemd *user* timer (`OnCalendar=hourly`, `Persistent=true`) runs it; `Persistent=true` makes systemd run a missed activation once when the machine next boots or the user logs in. It is a short-lived command, not a daemon. `gitdrop setup --global` offers to install the timer and `doctor` checks it. This is planned work, not in the early milestones.
- **Servers:** the same one-shot command suits an always-on machine. A server can hold a private staging remote that receives future-dated commits, with a cron or timer job running `gitdrop push --all-due` towards GitHub when each commit is due. State is plain local files, so this needs no extra component. It is a later, optional phase.
- **Assumption to verify with the test account:** GitHub places a commit on the contribution graph by its own timestamp, not by when it was pushed. Both dates carry the same time, so it does not matter which one GitHub reads.

## Git command review (postponed: decide as each command comes up)

gitdrop is meant to behave like Git for **every** Git command, with time handled where it matters. That is too many commands to decide at once, so for now everything gitdrop does not own passes straight through to Git. Each command is taken up when it is needed.

### Process for each command

1. Classify it: does it create commits, rewrite history, move refs, or talk to a remote?
2. Check it against the decisions below and write down any collision before coding.
3. Decide, record the result in this section, add tests, and update the README table.

### Command families and their status

| Family | Examples | Today | What to settle later |
|---|---|---|---|
| Read-only | `log`, `show`, `diff`, `status`, `blame`, `grep`, `ls-files` | pass-through | nothing expected |
| Working tree and index | `add`, `rm`, `mv`, `restore`, `clean`, `stash` | pass-through | nothing expected (stash commits are not on branches, so they are not counted) |
| Refs and branches | `branch`, `switch`, `checkout`, `tag`, `worktree` | pass-through | `branch -D` removes commits from the count; tags can make a future commit pushable |
| Make commits | `merge`, `cherry-pick`, `revert`, `am`, `pull`, `commit-tree` | pass-through | scheduling (dates, cap) for each; see Milestone 10 |
| Rewrite history | `reset`, `rebase`, `commit --amend`, `filter-branch`/`filter-repo`, `replace` | pass-through (`--amend` through `gitdrop commit` is decided) | dates after rewriting, stale ledger entries, forced marks that follow a commit to its new ID |
| Remote | `fetch`, `pull`, `push`, `clone`, `remote`, `bundle`, `send-pack` | pass-through except `push` (reserved) | the push guard must cover every way commits leave the machine; remote conflicts |
| Plumbing | `update-ref`, `hash-object`, `fast-import`, `mktag` | pass-through | can create commits with any date; judged by the push guard like any other |
| Config and aliases | `config`, `alias.*` | pass-through | aliases that expand to `commit` or `push` bypass gitdrop |

### Decisions to re-check whenever a command is taken up

- **D1 Counting is derived from the repository** (author date bucketed by the commit's own offset, mailmap email, non-merge, `--branches --remotes HEAD` in a window, deduplicated by email + author timestamp + subject, exempt `fixup!`/`squash!`/`amend!`, forced commits excluded by the same key).
- **D2 Both dates are set to the scheduled time at creation; the push guard uses the later of the two.**
- **D3 Names gitdrop owns never fall through to Git, and git's global options before them are refused** (except `-C <path>`, which only picks the directory; see decision 35).
- **D4 Everything else is a pure pass-through with no gitdrop bookkeeping.**
- **D5 Past dates and times are refused; a full day overflows to the next day with room; an explicit full day is refused, never moved.**
- **D6 `--amend` keeps the author date and never changes the count (committer date = later of old and now); `-C/-c` take the scheduled dates; `fixup!`/`squash!` are exempt from the cap.**
- **D7 Limits are per repository (not per branch); "today" and slots use the configured timezone (default UTC), overflow slots are one wall-clock hour apart from 00:00 local; past commits are bucketed by their own offset.**
- **D8 gitdrop's own commands need a named branch in a non-bare, non-shallow repo; root commits, linked worktrees and amend/fixup at a rebase stop are allowed; new commits during merge/rebase/cherry-pick/revert are refused with a hint.**
- **D9 Only a `pre-push` hook is installed; hooks can be bypassed.**
- **D10 gitdrop never rewrites history by itself.**
- **D11 `gitdrop commit` reserves, releases the lock, runs `git commit`, then finalizes; a crash is recovered from the reservation record.**
- **D12 Commits carry their final dates, so a powered-off machine only has to catch up on pushing.**

### Collision resolutions (decided 2026-12-22)

Decided after a parallel review by Codex and four fresh-context reviewers. The reasoning and the alternatives that were rejected are in `concepts_brief.md`. Items marked **verify** need the GitHub test account.

**Core rule: a commit is identified by `(mailmap author email, author timestamp, subject)`.** Amend, rebase, cherry-pick and `am` keep all three, so a commit and its copies count once. This covers a rebased local branch next to a stale `origin/feature` that still holds the old copies. Force marks are stored under the same key, so they survive rewrites with no git notes. Date-resetting rewrites (`rebase --ignore-date`) give many commits one second, but their subjects differ, so they still count separately. When the key changes (reword, `--reset-author`, mailmap edit), both copies count until the old one leaves the refs. That overcount is deliberate: it tightens the cap, it never loosens it.

1. **Amend at a rebase stop:** `gitdrop commit --amend`, `--fixup` and `--squash` are allowed while a rebase is in progress. The branch is read from `rebase-merge/head-name` (or `rebase-apply/head-name`). New commits during a rebase (splitting a commit) are refused with `finish the rebase, or use gitdrop git commit`. Merge, cherry-pick and revert in progress: refused with a hint to finish with the Git command (`git commit`, `git cherry-pick --continue`, ...).
2. **New repository:** the root commit is allowed. Recovery treats "no parent" as the expected parent.
3. **Local calendar:** past commits are bucketed by the offset each commit carries, which is how GitHub places commits on its graph. **verify** on the test account. The configured IANA timezone (default `UTC`; `setup` offers the system zone) decides "today", where 00:00 falls, the offset gitdrop writes into new commits, and how `queue` displays times. Changing the zone never moves past commits between days; it affects only commits not yet made. `gitdrop limit --timezone` shows today's count and remaining slots in the new zone before saving. DST: automatic slots skip wall-clock times that do not exist; an explicit `--at` that does not exist is refused (D5: never moved); an ambiguous time takes the earlier instant. Task 4.4 implements this.
4. **Copies from cherry-pick, am and rebase --onto:** deduplicated by the core rule.
5. **Force marks after a rewrite:** keyed by the core rule. A mark lost through `--reset-author` makes the commit count, which is the safe direction. A public `Gitdrop-Forced:` trailer is a possible later opt-in.
6. **Aliases and autocorrect:** one `git config --get-regexp '^(alias\..*|help\.autocorrect)$'` call per routed command. If the user runs `gitdrop <alias>` and the alias expands to a name gitdrop owns, gitdrop refuses with a hint naming the alias (`'ci' is an alias for 'commit': run gitdrop commit, or gitdrop git ci for plain Git`). It does not reimplement alias expansion. If `help.autocorrect` would run a guess automatically (`immediate` or a delay), pass-through adds `-c help.autocorrect=0` (suggest only), so a typo never silently becomes `commit` or `push`. Settings `prompt` and `never` are left alone. Typing `git ci` cannot be intercepted; `doctor` lists aliases that bypass gitdrop.
7. **Shadowed external commands:** `gitdrop git <args>` is built next, before the first reserved command. Later, `doctor` lists `git-<name>` executables on PATH that gitdrop shadows.
8. **Other push paths:** the pre-push hook checks every commit each pushed ref (branches, tags, mirror) would send that is not already on the remote (`<new> --not --remotes=<remote>`). It uses the later of the author and committer date. The default stays the hook, and the docs say plainly that no local mechanism blocks explicit-URL pushes, hook-less clients or other clones. A later opt-in **relay** is planned (Milestone 10). It is a local bare repository set as `pushurl`, and its `pre-receive` hook forwards each push to the real remote synchronously, inside the user's own push. It accepts only if the remote accepted, so `--no-verify` cannot skip it and tracking refs stay true. The timer-forwarded outbox was rejected.

**Error-class decisions**

- **Identities:** mailmap-aware `%aE` through `.mailmap`. No new setting.
- **Dates on every gitdrop commit:** always explicit, written with the configured zone's offset. The allocator never gives the same second twice in a repository, so a commit's author second is its fingerprint. (As built, an explicit time another commit already has is refused too; decision 87.) Recovery finds the commit by that fingerprint on the branch tip and its recent first-parent ancestors. It no longer demands HEAD == expected, which removes the false alarm when an IDE or second terminal commits in between.
- **Amend and committer dates:** an amend keeps the author date and sets the committer date to the later of the old committer date and now. This is plain `git commit --amend` behaviour, except that a future committer date is kept. It keeps committer dates from going back in time, which the counting window relies on. **verify** that GitHub's graph uses the author date.
- **Counting window:** `git log --since=<local midnight - 2 days> --branches --remotes HEAD --no-merges`, bucketed in Go. Measured on 200k commits and 5k remote refs: 0.025 s with the window against 0.9 s unbounded. Allocation only reads today and later days, so the window is safe. The push guard does **not** use a window.
- **Supported states:** linked worktrees are allowed. Detached HEAD, bare and shallow repositories are still refused for gitdrop's own commands; counting still includes `HEAD`.
- **Repository identity:** a random `gitdrop.id` in `.git/config` keys the config, registry and ledger. It is shared by linked worktrees and survives moves. A `cp -r` copy starts with it, but gets its own ID the first time gitdrop runs there (decision 75), so it no longer shares the original's queue or pull requests; the registry entry stays with the original (decision 66). The `doctor` check planned here was not needed. No migration is needed because nothing has been released yet.
- **Stale reservations:** the committing process holds a `flock` on a per-reservation lock file. If the lock can be taken, the owner is dead, so a reused process ID no longer matters.
- **Stale ledger entries:** left alone; `doctor` offers cleanup.
- **Pushing after an amend:** `gitdrop push` accepts `--force-with-lease` and `--force-if-includes`. Bare `--force` is refused with a hint (`gitdrop git push --force` stays available).
- **Two machines:** the cap for unpushed, future-dated commits is per machine (documented). The subject in the key stops two laptops' 00:00 commits from collapsing into one count.
- **What GitHub counts:** GitHub counts only the default branch; gitdrop counts all branches, which errs on the safe side. Squash merges made on GitHub are outside gitdrop's control (documented).
- **Wrapper recursion:** a `GITDROP_DEPTH` environment guard, and a refusal when the resolved `git` executable is gitdrop itself.
- **Cost:** `Discover` uses `status -uno`.
- **Debuggability:** `queue --explain [DATE]` prints one line per commit: ID, email, author time with offset, the ref it was found on, and a verdict (counted, fixup-exempt, forced, merge, duplicate of `<id>`, other email, or outside the window). The ledger stores each allocation's inputs (count, limit, window, zone). `GITDROP_TRACE=1` logs every Git subprocess with its duration.
- **Testing:** one table test per collision now. After Milestones 7 and 8, add a scenario fuzzer that runs random Git operations against a fake clock and checks two invariants: the remote never holds a future-dated commit, and gitdrop never changes a commit ID it did not create. It must include the amend-then-reorder case.

### Kinds of error these interactions can cause

1. **Wrong count (cap too tight or too loose):** other emails or identities, duplicated commits from `cherry-pick`/`am`, a forced mark lost on rewrite, deleted branches, a shallow clone, commits another clone has not fetched yet.
2. **A future commit escapes:** hook bypassed, tag or mirror push, a client that does not run hooks, a rewritten commit with a "now" committer date and a future author date if the guard only looked at one date.
3. **Scheduling skipped by accident:** aliases, autocorrect, IDEs calling plain `git commit`, a user aliasing `git` to `gitdrop` while scripts call `git` underneath.
4. **Stale state:** ledger entries for commits that were amended or reset away; a reservation left by a killed process (and a reused process ID making it look alive); a per-repository limit lost when the directory is renamed or moved (limits are keyed by path).
5. **Refusals that surprise:** unsupported states (no commits yet, detached HEAD, linked worktree, rebase in progress) block gitdrop's own commands while plain Git would proceed.
6. **Date confusion:** UTC days against the local calendar; after a plain `rebase`, author and committer dates differ, so a site may show either; amending an already-pushed commit needs a force push, which gitdrop refuses.
7. **Race and recovery noise:** another commit lands between reservation and finalize (an IDE auto-commit, a second terminal), so the "expected HEAD" check fails although nothing is wrong.
8. **Wrapper hazards:** if `git` is itself a wrapper that calls `gitdrop`, the two recurse (needs an environment guard); a pager or editor signal must reach Git, not the wrapper (handled in `RunInteractive`).

## Global Constraints

- The first release is Linux-first, local-first, and does not require GitHub authentication or a hosted service.
- Use Go and Cobra; use native Git for Git object, ref, index, and transport operations.
- Use JSON for initial configuration and ledger storage. Include schema versions and reject unsupported future versions without overwriting them.
- Store instants unambiguously (epoch plus offset). "Today" and slots follow the configured IANA timezone (default UTC); every displayed time names its zone and offset, for example `2026-12-23 02:00 IST (+0530)`.
- Keep global state private to the current OS user; write files atomically and serialize state changes with a process lock.
- Preserve original metadata and enough before/after information to recover failed commit-date adjustments.
- Do not install or change hooks without `gitdrop setup` run inside the repository; do not remove user data during ordinary uninstall.
- Inspect all outgoing commits for push safety. Checking only the branch tip is insufficient.
- Refuse ambiguous or unsupported workflows before mutating refs. Explain the specific unsupported condition and a safe next step.
- Commit dates are set when the commit is created, so commit IDs never change. Any later change to a commit's date (a possible future `schedule` command) is an amend that changes its ID and affects descendants, signatures, tags, branches, remotes and collaborators; document this clearly if it is ever added.
- Do not promise GitHub contribution squares. Email association, repository eligibility, branch eligibility, and GitHub processing are outside this tool's control.
- Scheduling can target any future date and time in the configured timezone (decided), automatically or via `gitdrop commit --date` with an optional `--at`.
- Git-compatible passthrough (branch, checkout, revert and so on), keyword-triggered push-everything, remote-conflict resolution (choose cloud, local Git, or gitdrop version) and a VS Code extension/UI are **planned but not in the MVP**; each needs its own design milestone before implementation. The README lists them under planned behavior.
- Do not add features beyond the README MVP: no GUI, daemon, cloud sync, account, provider-specific API, automatic history rebase, or Windows/macOS support in this release.

## Review Focus

- **Existing hook content:** existing hooks must not be overwritten, silently skipped, or lost during uninstall. Tests must cover executable and non-executable hooks, symlinks, custom `core.hooksPath`, and user-edited managed hooks.
- **Crash during commit scheduling:** a process can stop after the reservation is written but before Git commits, after Git commits but before the ledger is finalized, or while the user is still in the commit editor. Tests must exercise each point and show deterministic `doctor`/recovery behavior.
- **Concurrency:** two repos can attempt a commit at once and both observe capacity. A multiprocess test must prove the global lock permits only available reservations.
- **Outgoing history:** a safe tip can have an unsafe ancestor; a remote tracking ref can be absent or stale. Tests must cover full outgoing ranges, remote ambiguity, and each push refspec the MVP accepts.
- **Git behavior variations:** detached HEAD, shallow clones, linked worktrees, unusual hooks paths, user `GIT_AUTHOR_DATE`/`GIT_COMMITTER_DATE` in the environment, signoff, signing, commit options gitdrop refuses, and in-progress operations. For each unsupported condition, prove refusal happens before avoidable mutation and leaves a recoverable record if mutation already began.

---

## Repository Layout and Ownership

- `go.mod`: module path and Go version; use the canonical project name `gitdrop` after resolving the repository title mismatch.
- `cmd/gitdrop/main.go`: inject build version, construct the command, and map returned errors to exit status; no business logic.
- `internal/cli/root.go`: Cobra root, command registration, common flags, IO streams, and output formatting.
- `internal/cli/*.go`: one file per command family (`init`, `config`, `status`, `queue`, `plan`, `schedule`, `force`, `push`, `doctor`, `uninstall`). Command code parses inputs and calls domain packages.
- `internal/config/`: config structs, defaults, precedence, validation, serialization.
- `internal/state/`: state paths, schemas, locks, atomic file writes, global repository registry, ledger, reservations, recovery transitions.
- `internal/git/`: subprocess runner and typed Git queries. No shell command strings and no direct Git object/ref format implementation.
- `internal/schedule/`: pure usage/allocation calculations (timezone passed in).
- `internal/hooks/`: the managed `pre-push` hook: script content, ownership markers, snapshots and restore logic.
- `internal/commit/`: `gitdrop commit` argument validation and the reserve, commit, finalize transaction around Git and state.
- `internal/push/`: outgoing commit enumeration, eligibility checks, safe refspec construction, pre-push input parsing.
- `internal/recovery/`: recovery inspection and explicit repair actions; only create this package if task 7's interfaces warrant it, otherwise keep recovery in `internal/commit`.
- `internal/testutil/`: temporary Git repository helpers shared by integration tests, if duplication appears across packages.
- `README.md`: install/build, setup, exact workflows, command examples, limitations, data locations, and recovery instructions.
- `docs/state-format.md`: versioned JSON fields and migration rules.
- `docs/supported-workflows.md`: tested Git operation matrix, hook behavior and bypass limitations.
- `docs/decisions/`: only add short decision records for choices that materially affect compatibility or safety.

## Data Model and State Transitions

Implement the minimum durable model needed to explain, audit, and recover behavior. Exact JSON spelling is chosen in Task 3 and then treated as a versioned interface.

### Global configuration

Fields: `schema_version`, `daily_limit`, `timezone` (IANA name, default `UTC`; see Task 4.4), `state_dir` only if an override is supported, and optional display preferences. Default file is under the platform's user config directory; mutable ledger/lock/recovery data is under the user state directory. `GITDROP_CONFIG` and `GITDROP_STATE` may override paths for tests and advanced use. Config precedence: built-in defaults < global file < repository config < command flags. Repository entries are keyed by a random `gitdrop.id` stored in the repository's own `.git/config` (shared by linked worktrees, survives moving the directory), not by path; `doctor` flags two paths with the same ID (a `cp -r` copy). (As built, a copy gets its own ID instead; decision 75.) A repository may raise or lower its own `daily_limit` freely.

### Repository registration

Fields: canonical repository root, stable repository identifier (the `gitdrop.id` from the repository's `.git/config`), registration time, managed hook path, snapshots of replaced hook state if any, and tool version. Do not store remote credentials or tokens.

### Ledger entry

Entries exist for reservations in flight, the force marks, and an audit trail; capacity itself is counted from the repository (see Counting above), so an entry whose commit was later amended away is merely stale and is pruned by `doctor`. Fields: stable entry ID, repository root, commit object ID (once created), parent and tree IDs (once created), scheduled UTC timestamp (both the author and the committer date of the commit), status, allocation reason, whether the cap was bypassed through `force`, and creation/update times. Status values: `reserved`, `committed`, `recovery_required`, `canceled`. The commit object itself is the source of truth for author, committer and message, so none of that is duplicated. Never infer that an unknown commit belongs to the scheduler based on date alone.

### Reservation/recovery record

Fields: operation ID, entry ID, repository root, start time, branch, expected HEAD, commit mode, recorded transition, and the new commit ID once known. Persist each transition before moving to the next. Never store commit message contents; the Git object is the source of that data.

### Required transaction states

`reserved -> commit_created -> finalized` is the successful sequence for `gitdrop commit`:

1. Under the state lock: allocate, then write the `reserved` entry and record (this consumes capacity). Release the lock; Git may now wait on an editor, a hook or a signing prompt.
2. Run native `git commit` with both dates set (unless the commit simply keeps the current time).
3. Under the lock: verify the new HEAD (parent is the expected HEAD, dates are the scheduled time), record the commit ID, mark the entry `committed`, and remove the record.

Failure before Git creates a commit (a failing user hook, an aborted editor, nothing to commit) cancels the reservation after verifying HEAD is unchanged. A crash leaves the record behind; recovery must inspect HEAD and object IDs before acting and must never assume the branch still points where it did at reservation time.

---

## Milestone 0: Resolve scope and repository identity

### Task 0.1: Align name and MVP behavior

**Files:** Modify `README.md`; optionally add `docs/decisions/0001-product-name-and-mvp.md`.

- [x] Canonical name is `gitdrop` (binary), `gitdrop` (subcommand), `gitdrop` (module); README and plan updated.
- [x] Add a concise supported-workflow list based on the assumptions above, including explicit hook bypass limitations.
- [x] Document the 20-commits-per-day default, per-repository and global caps, UTC counting date, and what `force` does.
- [x] Document that `gitdrop push` and `pre-push` both guard pushes, and state which operations are accepted by each.
- [x] Verify every command in the README has a planned implementation task below (init 5.1/5.2, hooks 6.x, config 5.3, status/queue/plan 5.4, schedule/force 7.4, push 8.2/8.3, doctor 9.1, uninstall 6.3).

**Acceptance:** README and plan agree on spelling, default behavior, supported Git operations, and safety limitations. No Go code exists yet.

---

## Milestone 1: CLI skeleton and process boundary

### Task 1.1: Create the Go module and root command

**Files:** Create `go.mod`, `cmd/gitdrop/main.go`, `internal/cli/root.go`, `internal/cli/root_test.go`.

**Interfaces:** `cli.NewRootCommand(opts Options) *cobra.Command`; `Options` supplies `In io.Reader`, `Out, Err io.Writer`, `Version string`, and injectable dependencies as later required. `main` calls `NewRootCommand`, executes, prints errors once, and exits nonzero.

- [x] Pick and set a Go version supported by the target Linux release environment; document it in `go.mod` and README.
- [x] Add Cobra; keep all other dependencies out until a concrete need is approved in this plan.
- [x] Configure command name `gitdrop`, short description, long help explaining `gitdrop`, and `SilenceUsage` for runtime errors.
- [x] Add `version` command; default version string is `dev`, overridden at link time.
- [x] Provide deterministic output writers so command tests do not capture process-global stdout.
- [x] Add tests `TestRootHelp`, `TestVersionCommand`, `TestUnknownCommandReturnsError`, and `TestRuntimeErrorDoesNotPrintUsage`.
- [x] Run `gofmt -w cmd internal` and `go test ./...`.

**Acceptance:** `go run ./cmd/gitdrop --help` and `go run ./cmd/gitdrop version` work; test suite passes; no command writes to the repository except future explicit operations.

### Task 1.2: Define error and exit-code conventions

**Files:** Create `internal/cli/errors.go`, add tests.

- [x] Define typed/sentinel errors for usage, config/state, unsupported workflow, Git command failure, safety refusal, and recovery required.
- [x] Map only usage errors to Cobra's usage output; keep normal operational failures concise and include actionable context.
- [x] Reserve nonzero exit status for command failure, and avoid printing the same error in both Cobra and `main`.
- [x] Test error classification and output formatting.

**Acceptance:** callers and shell scripts can rely on successful commands returning zero and all rejected operations returning nonzero with a useful message.

### Task 1.3: Pass unknown commands through to Git

**Files:** `internal/cli/main.go`, `internal/cli/main_test.go`, `Runner.RunInteractive` in `internal/git/runner.go`. **Done.**

- [x] `cli.Main(opts, args)` is the entry point: gitdrop's own commands run through the Cobra tree; any other command runs `git` with the same arguments, the user's stdin/stdout/stderr, and the exit status mirrored, adding no output of its own.
- [x] `RunInteractive` inherits the environment untouched (no locale override), reports Git's exit status without treating it as an error, maps death by signal to 128+signal, and ignores SIGINT/SIGQUIT while Git runs so an interrupt reaches the pager or editor and not the wrapper.
- [x] Git's global options (`-C dir`, `-c k=v`, `--git-dir=...`) work for pass-through. Before one of gitdrop's own commands they are refused with a usage error, so scheduling cannot be skipped by accident. (`-C` was allowed later: decision 35.)
- [x] Names gitdrop owns or will own (`commit force push queue plan limit setup doctor uninstall`) are reserved and report "not available yet" instead of falling through to Git. Remove a name from the reserved list when its command is registered.
- [x] `gitdrop help <git command>` goes to Git; bare `gitdrop`, `help`, `-h` and `--help` show gitdrop's help.
- [x] Add `gitdrop git <args>` (always runs Git) when the first reserved command lands.

---

## Milestone 2: Configuration, state, and durability

### Task 2.1: Choose state paths and config precedence

**Files:** Create `internal/config/paths.go`, `internal/config/config.go`, `internal/config/config_test.go`.

**Interfaces:** `DefaultPaths(env Env, home string) (Paths, error)`, `Load(paths Paths) (Config, error)`, `Validate(Config) error`.

- [x] Use Linux XDG config/state conventions with a home-directory fallback; avoid hard-coding a username or project path.
- [x] Define `GITDROP_CONFIG` and `GITDROP_STATE` overrides; reject empty/relative overrides if they make state identity ambiguous.
- [x] Define `Config{SchemaVersion int, DailyLimit int, Timezone string}` and default to schema 1, daily limit 20, timezone `UTC`. Per-repository overrides live in the same file under `repositories`, keyed by canonical repo root.
- [x] Validate positive daily limit, supported schema version, a known IANA timezone (UTC only until Task 4.4), and unknown/missing fields according to the documented forward-compatibility policy.
- [x] Define config precedence (defaults < global < repository < flags) with each repository starting at the global default of 20.
- [x] Test XDG values, home fallback, explicit overrides, missing config defaults, malformed JSON, unsupported schema, invalid cap, and relative paths.

### Task 2.2: Implement atomic JSON persistence

**Files:** Create `internal/state/jsonfile.go`, `internal/state/jsonfile_test.go`.

**Interfaces:** `ReadJSON(path string, dst any) error`; `WriteJSONAtomic(path string, value any, mode fs.FileMode) error`.

- [x] Marshal deterministically with indentation and trailing newline for inspectability.
- [x] Write a temporary file in the target directory, set restrictive permissions, sync the file, rename atomically, then sync the directory where supported.
- [x] Leave the prior file intact if encoding, write, sync, or rename fails.
- [x] Return errors with the path and operation, but never print config contents or secrets.
- [x] Test round-trip, permission mode, failed encode/write preservation, malformed JSON, and cleanup of temporary files.

### Task 2.3: Implement state lock and schema containers

**Files:** Create `internal/state/lock_linux.go`, `internal/state/lock_unsupported.go` if needed, `internal/state/store.go`, tests.

**Interfaces:** `WithLock(ctx context.Context, stateDir string, fn func(*Store) error) error`; `Store.LoadLedger() (Ledger, error)`, `Store.SaveLedger(Ledger) error`.

- [x] Use an OS-level advisory lock on a dedicated lock file; acquire before read-modify-write and hold through atomic save.
- [x] Make lock wait cancellation-aware where practical; report a clear state-lock error rather than corrupting state.
- [x] Define schema version 1 for ledger, repository registry, and recovery records; validate before updates.
- [x] Preserve unknown newer schema files unchanged and instruct the user to upgrade; do not silently reset the ledger.
- [x] Test lock release on error, two goroutines/processes contending, context cancellation, and independent state directories.

**Acceptance for milestone:** Config and ledger survive process interruption at the file replacement boundary, use private permissions, and serialize cross-process updates.

---

## Milestone 3: Git process wrapper and repository model

### Task 3.1: Create an injectable Git runner

**Files:** Create `internal/git/runner.go`, `internal/git/runner_test.go`.

**Interfaces:** `Runner.Run(ctx context.Context, dir string, args ...string) (Result, error)` where `Result` contains stdout/stderr bytes and exit code; `Runner` has an injectable executable path for tests.

- [x] Use `exec.CommandContext` with separate arguments and explicit working directory; never invoke a shell.
- [x] Set locale to a stable value for parseable Git output where needed; do not alter user Git configuration globally.
- [x] Preserve stderr for diagnostics and wrap failures with the exact Git subcommand, without exposing environment secrets.
- [x] Do not prepend global `-c` options that could change hooks, signing, identity, or transport behavior without a documented need.
- [x] Test arguments containing spaces/metacharacters, cancellation, not-found executable, nonzero exit, and stdout/stderr capture.

### Task 3.2: Discover repository and supported state

**Files:** Create `internal/git/repository.go`, `internal/git/repository_test.go`.

**Interfaces:** `Discover(ctx, runner, cwd) (Repository, error)` returns root, git directory, common directory, bare/shallow/worktree flags, branch, HEAD ID, hooks path, and state flags.

- [x] Resolve repository root and Git directory with Git plumbing commands; support a linked worktree only if common-dir and per-worktree refs are represented correctly, otherwise refuse it in MVP.
- [x] Detect bare repo, shallow clone, detached HEAD, empty repository, unmerged index, merge/rebase/cherry-pick state, and dirty/untracked state.
- [x] Read effective `core.hooksPath` without creating or changing it.
- [x] Ensure path normalization is consistent for registration identity and paths with spaces.
- [x] Test normal repo, subdirectory, bare repo, empty repo, linked worktree, custom hooks path, shallow clone, detached HEAD, and in-progress merge/rebase.

**Decisions made:** requires Git 2.31+ (`rev-parse --path-format`; `doctor` should check the version). Linked worktrees and repositories with no commits are refused for now (`CheckSupported`); Task 7 may relax the empty-repository case once root commits are tested. `Discover` uses `--no-optional-locks` so detection never rewrites the index. (Updated 2026-12-23: the floor is now Git 2.40, for `merge-tree --write-tree --merge-base`. Linked worktrees and root commits are allowed, following Collision resolutions.)

### Task 3.3: Read commit and remote metadata

**Files:** Create `internal/git/commit.go`, `internal/git/remote.go`, tests.

- [x] Define commit metadata with object ID, parent IDs, tree ID, author identity/date, committer identity/date, and subject only where display needs it.
- [x] Use NUL-delimited or otherwise unambiguous Git output formats; do not parse human-formatted `git log` output.
- [x] Implement parent and tree inspection and branch/ref resolution.
- [x] Query remotes/tracking refs without fetching; the MVP must not make network calls as part of inspection.
- [x] Test Unicode identities/messages, unusual whitespace, missing upstream, multiple parents, and missing remote refs.

**Acceptance for milestone:** All Git calls pass through one injectable wrapper; repository detection is read-only and correctly refuses unmodeled states.

---

## Milestone 4: Deterministic UTC scheduling

### Task 4.1: Specify allocation input and output

**Files:** `internal/schedule/types.go`, `internal/schedule/usage.go`, tests. **Done.**

**Interfaces (as built):** `CommitRequest{RepositoryID, Now, Date *time.Time, At *time.Duration, Force}`; `LedgerItem{RepositoryID, ScheduledAt, Status, Force}`; `Policy{Limit, Spacing}`; `Usage{Date, Count, Limit, Remaining}`; `Allocation{ScheduledAt, Reason, Bypassed, SetDates, Usage}`. Limits are per repository, so items and requests carry a repository ID.

- [x] Normalize all time inputs to UTC; reject zero timestamps and invalid dates or times of day.
- [x] Count `reserved`, `committed` and `recovery_required` non-forced entries for the day; exclude canceled entries and forced entries from cap consumption. (As built: nothing ever set `recovery_required`, so the status was removed; decision 83.)
- [x] A requested date is a UTC calendar date, optionally with a time of day. At capacity it is refused with a `DayFullError` naming the date and limit; it is never silently moved.
- [x] Natural allocation: today if capacity remains (real time kept), otherwise the earliest later UTC day with capacity, at its first free spread-out slot.
- [x] Slots: midnight UTC plus multiples of the spacing (default one hour); a slot occupied by any entry, forced included, is skipped.
- [x] Tests: midnight boundaries, nanoseconds near midnight, explicit past/today/future dates, full requested day, overflow over several days, canceled reservations, forced entries, repeated identical allocation.

### Task 4.2: Implement allocation and usage as pure functions

**Files:** `internal/schedule/allocator.go`, `usage_test.go`, `allocator_test.go`. **Done.**

**Interfaces (as built):** `DailyUsage(items, repositoryID, date, limit) Usage`; `Allocate(req, items, policy) (Allocation, error)`.

- [x] Pure: no filesystem, clock, Git, environment or logging; the current time is passed in.
- [x] Returns timestamp, reason (`now`, `overflow`, `requested`), whether the cap was bypassed, and `SetDates` (the commit needs explicit author and committer dates because the time is not now); the caller persists it.
- [x] Search horizon of 3650 days using calendar-day iteration; fails with `ErrHorizon`.
- [x] Tests run the same scenarios under several local timezones around DST changes and require identical results.
- [x] Invariant test: after any mix of natural, explicit and forced allocations, no day has more non-forced active entries than the limit.

### Task 4.3: Define read-only batch planning

**Files:** Add `internal/schedule/plan.go` and tests.

(Superseded: `gitdrop plan N` calls `Allocate` N times against an in-memory copy of the ledger and persists nothing, and caps are per repository, so there is no cross-repository batch to order. `TestAllocationIsStableAndLeavesInputsUntouched` covers repeatability. No separate batch API was built.)

### Task 4.4: Zone-true days and the counting key

**Files:** Modify `internal/schedule/*`, `internal/config/config.go`, and their tests. Add the counting query to `internal/git`.

- [x] `config.Timezone` accepts any IANA name loadable by `time.LoadLocation` (default `UTC`). Validation rejects unknown names. (As built: `Local` and the empty name are refused too, and the zone database is built into the binary with `time/tzdata`.)
- [x] Allocation takes a `*time.Location`. "Today", day starts and overflow slots are computed in wall-clock time in that zone, not with `Truncate`. DST: skip slots that do not exist, refuse an explicit time that does not exist, and take the earlier instant for an ambiguous one. Uniqueness of slots is checked by instant.
- [x] Usage buckets each counted commit by the offset stored in the commit, and the ledger's reservations by the configured zone. (As built: a commit only the queue remembers, outside the log window, is also bucketed by the configured zone; the queue keeps no offset.)
- [x] Counting key `(email, author timestamp, subject)` for deduplication and force marks; never give the same second twice in a repository. (As built: an explicit `--at` time is used exactly, even if taken.)
- [x] Git query: `log --since=<local midnight - 2 days> --branches --remotes HEAD --no-merges` with `%H %aE %at %ad(offset) %s`, NUL-delimited. (As built: `--since-as-filter` from UTC midnight minus 2 days, which covers today in every zone from -12 to +14.)
- [x] Tests: a +0530 user at 02:00 local; a commit carrying +0000 next to configured Asia/Kolkata; a rebased branch beside a stale remote copy counts once; `rebase --ignore-date` commits count separately; DST gap and overlap in America/New_York; changing the zone does not move past commits. (As built: `internal/schedule/zone_test.go`, `testdata/script/timezone.txtar`, and the random-history test picks a zone for gitdrop and another for plain commits on every seed.)

**Acceptance for milestone:** All allocation rules are written in tests and README; the scheduler cannot directly mutate Git or state.

---

## Milestone 5: Setup, inspection, and configuration commands

### Task 5.1: Implement global setup

**Files:** Create `internal/cli/init.go`, `internal/cli/init_test.go`, `internal/state/registry.go` as needed.

- [x] Add `gitdrop setup --global` (`init` is Git's command, so gitdrop's is `setup`). Plain `gitdrop setup` inside a repository does global setup if needed and then registers the repository (Task 5.2). (As built: plain `setup` registers and reports the timer; the files it needs are created on first use anyway.)
- [x] Create directories with private permissions and write default config only when absent. (As built: directories are created on first use; the config file is written only when a limit is set.)
- [x] On existing config/ledger, validate and report “already initialized”; never overwrite automatically. (As built: "already there".)
- [x] Make repeated global setup idempotent and test no file contents change on second invocation. (`timer.txtar` compares the unit file across runs.)

### Task 5.2: Implement local registration without hook mutation

- [x] Add repository registration to `gitdrop setup` (discover the current repo, require global setup, record repo root/ID). (As built: every gitdrop command registers the repository on first use.)
- [x] (Superseded: `gitdrop setup` installs the hook now, see Milestone 6.) For this task, do not install hooks yet; print a clear next step stating hook installation is a separate operation/task or included only after safety checks in Task 6.
- [ ] Reject unsupported repository types and duplicate/conflicting registrations without changing the current registration.
- [x] Test repo root from subdirectory, duplicate init, no global config, and invalid repository. (`repo_discovery.txtar`, `setup_uninstall.txtar`, `timer.txtar`.)

### Task 5.3: Implement the limit command

**Files:** Create `internal/cli/config.go`, tests.

- [x] Add `gitdrop limit` (show the effective limit and where it comes from) and `gitdrop limit N [--global|--repo]` (default scope: repository when inside a registered repo, otherwise global). `config` is Git's command, so it is not used. (As built: `--global` and `--unset`; there is no `--repo`, because the repository is the default scope.)
- [x] Only the daily limit is settable; reject malformed values.
- [x] Validate a new config before atomic replacement; a failed update leaves old config unchanged.
- [x] Display effective and source values without printing full local filesystem details unless `--verbose` is added.
- [x] Test defaults, update, invalid integer, unknown key, and preserving other fields. (`limit.txtar`; there is only one key.)

### Task 5.4: Implement queue and plan

**Files:** Create `internal/cli/status.go`, `queue.go`, `plan.go`, tests.

- [x] `queue`: show today's UTC date, count/limit and remaining slots (counted from the repository), warnings for a day over its limit or for reservations and recovery records, and the commits dated in the future sorted by date, with commit IDs. (`status` is Git's command and passes through unchanged.) (As built: grouped by branch, in queue order, with `--json`.)
- [x] `plan`: accept a count of hypothetical pending commits and optionally repository ID; show allocation preview without reservation or Git mutation. (As built: `gitdrop plan [N]` for the current repository and branch.)
- [x] Use machine-stable ISO-8601 UTC timestamps; avoid locale-dependent dates. (`queue --json` uses RFC 3339 UTC.)
- [ ] Test empty state, full day, future queue, recovery warning, multiple repos, and read-only behavior by comparing files/refs before and after.

**Acceptance for milestone:** Users can set up state and inspect decisions; every inspection/plan command is read-only.

---

## Milestone 6: Managed hook installation and removal

### Task 6.1: Decide hook ownership and backup format

**Files:** Create `internal/hooks/types.go`, `internal/hooks/manager.go`, tests, `docs/supported-workflows.md`. Note: `.gitignore` currently ignores `/docs/**`; change it before adding these files.

- [x] Use the effective repository hooks directory from `core.hooksPath`; if relative, resolve according to Git's documented semantics or refuse if ambiguous.
- [x] Install only the hook the MVP needs: `pre-push`. Commit scheduling is done by `gitdrop commit`, not by commit hooks.
- [x] Add a unique marker comment and version to each managed hook. Hook content should only locate and execute `gitdrop hook <hook-name>`, forwarding arguments and exit status. (As built: the marker has no version number; the hook runs `gitdrop __pre-push`.)
- [x] Never overwrite a non-managed hook. Initial MVP behavior for existing hooks: refuse and explain the user must manually combine or move it; do not attempt arbitrary shell chaining.
- [x] Record hashes and backups for managed hooks before future updates. If a managed hook was edited by the user, uninstall refuses to remove it unless `--force-hooks` is explicit and prints the exact file path. (Status decision 27.)
- [x] Test missing hooks dir, custom hooks path, existing executable/non-executable file, symlink, changed marker, permissions, and duplicate install. (`setup_uninstall.txtar`.)

### Task 6.2: Make hook install transactional

- [x] Preflight every target path before creating any hook. If any target is occupied by unmanaged content, exit without changing any file.
- [x] Write all hook scripts to temporary files in the hooks directory, set executable mode, then atomically rename each into place.
- [ ] Persist registry and hook manifest with the same operation ID; on failure, restore only files created by this attempt and preserve unrelated files.
- [ ] Add interruption simulation around each rename/registry write and test repair behavior on next init/doctor.

### Task 6.3: Implement uninstall behavior

**Files:** Create `internal/cli/uninstall.go`, tests.

- [x] Default `gitdrop uninstall` unregisters current repo and removes only intact hooks whose marker and recorded hash match.
- [x] Do not delete global config, ledger, reservations, or recovery records by default.
- [x] Add explicit `--purge-state` only after showing a confirmation prompt listing the exact state directory; if noninteractive, require a separate `--yes` flag. (As built: the flag kept its existing name, `--purge`.)
- [x] Add `--force-hooks` for edited managed hooks only; never force-delete a symlink target or unrelated hook.
- [x] Test repeated uninstall, modified hook, state preservation, empty directories, and purge confirmation behavior.

**Acceptance for milestone:** Hook management never silently overwrites or deletes user hook content and can repair its own partial installation.

---

## Milestone 7: Commit scheduling and recovery

`gitdrop commit` allocates a timestamp and then runs the real `git commit` with both dates already set to it. There is no commit hook, no amend and no later rewrite, so commit IDs never change. The risk is confined to the short window between writing the reservation and finalizing it; every crash point inside it must be recoverable. Implement the transaction in small increments and test the crash points before adding convenience commands.

### Task 7.1: Run Git with the user's terminal attached (done in Task 1.3)

**Files:** extend `internal/git/runner.go`, tests. **Done** as part of the pass-through work.

- [x] Add `Runner.RunInteractive(ctx, dir, io, extraEnv, args...)` that connects stdin, stdout and stderr (for the commit editor, user hooks and signing prompts) and adds environment variables for that one call, still without a shell.
- [x] Return the exit code and a `CommandError` like `Run`, but without captured output.
- [x] Test environment pass-through, forwarded stdio, exit codes and cancellation.

### Task 7.2: Validate `gitdrop commit` arguments and repository state

**Files:** Create `internal/commit/args.go`, `validate.go`, tests.

- [x] Require global setup, repository registration, and a supported repository (`CheckSupported`), plus something to commit: staged changes, `-a` with tracked changes, `--allow-empty`, or `--amend`. Check this before reserving so the user is not prompted for a commit that cannot happen.
- [x] Parse the options gitdrop must understand (`-m`, `-F`, `-a`, `--allow-empty`, `--amend`, `-C/-c/--reuse-message/--reedit-message`, `--fixup`, `--squash`, and gitdrop's own `--date`/`--at`) and pass everything else to `git commit` unchanged.
- [x] Handle each mode as follows. (As built: `--fixup`/`--squash` keep the real time, or one second after a parent scheduled later.) Dates are always forced with both `--date=<raw>` (author) and `GIT_COMMITTER_DATE=<raw>` (committer) in Git's `<unix> <+hhmm>` form, because Git ignores `GIT_AUTHOR_DATE` for `--amend` and `-C`.

  | Mode | Counts? | Dates |
  |---|---|---|
  | new commit | yes; allocate | scheduled time, both dates (omitted when the time is "now") |
  | `--amend` | no; replaces HEAD | keep HEAD's author and committer dates (read with `ReadCommit`) |
  | `--amend` with `--date/--at` | moves the commit; check the new day with this commit's own old slot excluded | the new time, both dates |
  | `-C/-c <commit>` (new commit) | yes; allocate | scheduled time, both dates; message and author identity from `<commit>` |
  | `-C/-c` with `--amend` | no | keep HEAD's dates |
  | `--fixup=` / `--squash=` | no; exempt | real current time, no override |

- [x] Refuse Git's own `--date` and `--reset-author`, with a message pointing to gitdrop's `--date/--at`. Test each refusal leaves refs, index and worktree unchanged. (As built: `--date` is gitdrop's own option, so Git's cannot be passed. `--reset-author` is refused, tested in `commit_amend.txtar`.)
- [x] Ignore `GIT_AUTHOR_DATE` and `GIT_COMMITTER_DATE` inherited from the user's environment whenever gitdrop sets explicit dates; otherwise leave the environment alone.
- [x] Signing (`-S`) and signoff (`-s`) are allowed because the dates are fixed when the commit is created; document that signing needs the user's key available. (README, "Signing".)
- [x] Warn (Git already does) when amending a commit that has been pushed, and make sure `gitdrop push` refuses the resulting non-fast-forward unless told otherwise. (Status decisions 22 and 25; `diverge.txtar`, `push_options.txtar`.)
- [x] Test every row of the table, including that the amended commit's dates are unchanged, that `-C` takes the scheduled dates and not the old author date, and that a `fixup!` commit does not change the day's count. (`commit_amend.txtar`, `commit_reuse.txtar`, `commit_fixup_force.txtar`.)

### Task 7.3: Reserve, commit, finalize

**Files:** Create `internal/commit/commit.go`, `internal/cli/commit.go`, `internal/cli/force.go`, tests.

- [x] Under the state lock, load config, count the day's commits from the repository (author date, current user's email, non-merge, excluding fixup/squash/amend subjects and forced commits) and add pending reservations; build `schedule.LedgerItem`s from that and run `schedule.Allocate`. Write a `reserved` entry plus recovery record (branch, expected HEAD, process ID). Release the lock before invoking Git. (As built: one `reserved` queue entry with the branch and process ID; no expected HEAD.)
- [x] If the allocation overflowed, ask the user for the date and time through an injected chooser, with the default shown; accept `--date`/`--at` to skip the prompt; with no terminal use the default. The answer is re-validated by `Allocate` (a full explicit day is refused, never moved).
- [x] Run `git commit` through `RunInteractive`, adding `GIT_AUTHOR_DATE` and `GIT_COMMITTER_DATE` in Git's raw `<unix> +0000` form only when `SetDates` is true. (As built: the dates are always set, per "Dates on every gitdrop commit".)
- [x] On success, re-lock, verify the new HEAD's parent is the expected HEAD and both dates equal the scheduled time, record commit, parent and tree IDs, mark `committed`, remove the record. (As built: the entry records the new HEAD's ID and key and becomes `queued`. Parent and dates are not checked.)
- [x] On a nonzero exit (user hook rejected, editor aborted), verify HEAD is unchanged and cancel the reservation; if HEAD changed anyway, mark `recovery_required` and report. (As built: if HEAD moved to a commit carrying the reserved author time, that commit is recorded as this one (decisions 52 and 86); otherwise the reservation is canceled, and any other new commit is adopted on the next run.)
- [x] `gitdrop force -m MESSAGE` uses the same path with `Force` set; it is marked as an override and is still held back by the push guard until its time.
- [x] Test: commit under the cap keeps the real time; overflow default lands on the next free one-hour slot; explicit date and time; both dates equal and offset `+0000`; commit ID unchanged after the command; failing hook and aborted editor cancel the reservation; `force`; two repositories committing at once through separate processes respect their limits. (As built: `commit_failures.txtar` for the hook and editor; `TestConcurrentCommitsShareTheCap` runs six processes at once in linked worktrees of one repository, which share a cap. Without the state lock it fails on every run.)

### Task 7.4: Recovery and stale-record cleanup

**Files:** Create `internal/commit/recovery.go`; add recovery reporting to `gitdrop doctor`; add a recover command only if needed.

- [x] Deterministic table per persisted transition, using HEAD, the recorded IDs and the process ID (as built: a reservation whose process is gone is finalized if a commit with its reserved author second exists, and canceled otherwise; there is no `recovery_required`):
  - `reserved`, owner process gone, HEAD unchanged: cancel the reservation (nothing was committed).
  - `reserved` or `commit_created`, HEAD advanced by exactly one commit whose parent is the expected HEAD and whose dates equal the scheduled time: finalize the entry.
  - anything else: mark `recovery_required` and print manual steps with the recorded commit IDs.
- [x] A reservation whose owner process is still alive is left alone (the user may be in the editor).
- [ ] Plain-git commits need no adoption step: they are counted from the repository whenever gitdrop runs (see Counting). Ledger entries whose commit no longer exists anywhere (amended, reset or rebased away) are reported as stale by `doctor` and pruned only with an explicit command.
- [x] Never run `reset`, delete objects, or amend as automatic recovery. Reporting is read-only; repairs need an explicit command.
- [x] Test crash before commit, after commit, with an editor still open, an amended-away entry, and running recovery twice to prove idempotency. (`crash_recovery.txtar` kills gitdrop for real. The queue tests cover a dead process and an amended-away entry, and the random-history test reads the queue twice after every step.)

**Acceptance for milestone:** Commits are scheduled with their final dates, audited, and recoverable; no history is rewritten and unsupported flows fail with no changes.

---

## Milestone 8: Push safety

### Task 8.1: Define outgoing commit and eligibility model

**Files:** Create `internal/push/types.go`, `internal/push/commits.go`, tests.

**Interfaces:** `OutgoingCommits(ctx, repo, refspec) ([]Commit, error)`; `Evaluate(commits []Commit, ledger Ledger, now time.Time) (Decision, error)` where `Decision` includes allowed IDs, blocked IDs/reasons, and safe destination ref.

- [x] Parse push candidates and remote/local refs from Git's pre-push stdin protocol; do not trust only current HEAD.
- [x] For `gitdrop push`, require an explicit target branch or resolve only the current branch's configured upstream; refuse detached HEAD, delete refspecs, wildcard/mirror pushes, tag pushes, multiple destinations, and unrecognized force updates in MVP. (As built: `push [<remote> [<branch>]]`, the upstream, or `origin` under the same name for a new branch; `--all`; no refspecs; bare `--force` refused.)
- [x] Enumerate commits reachable from the local source ref but not from the known remote target ref without fetching.
- [x] For each outgoing commit, use the later of its author date and its committer date, and allow it only if that is not in the future. The commit's own dates are the source of truth; the ledger is not required, so commits made or rewritten with plain Git are judged the same way. Commits dated in the future are withheld with their date shown.
- [x] Ensure commit set is ordered parent-before-child and safe portion is contiguous. If an unsafe commit has descendants in the same outgoing range, do not push descendants around it. (As built: the first-parent rule, Status decision 2.)
- [x] Treat remote target unknown/stale where safety cannot be established as refuse-and-explain; do not silently fetch.
- [x] Test ancestor unsafe/tip safe, safe prefix then unsafe suffix, unknown remote, deleted remote ref, duplicate commit IDs, non-linear history, and unmanaged future-dated commit. (`push_fifo.txtar`, `prepush_edge.txtar`, and the random-history test.)

### Task 8.2: Implement native `gitdrop push`

**Files:** Create `internal/cli/push.go`, tests.

- [x] If every outgoing commit is eligible, invoke native `git push` with the resolved remote and exact refspec.
- [x] If only a contiguous prefix is safe, construct a ref update that pushes only that safe endpoint; refuse if this would require rewriting remote history or cannot be represented safely.
- [x] Clearly report withheld commits, scheduled UTC times, and how to retry later.
- [x] Forward Git's interactive input/output and exit status; never print credentials or alter remote configuration.
- [x] Test push success/failure using a local bare remote; verify the remote ref moves only to the allowed commit.

### Task 8.3: Implement `pre-push` hook guard

- [x] Parse all ref updates from stdin, including multiple lines; inspect every commit the push would introduce for each update.
- [x] Reject unsafe or ambiguous updates with a nonzero hook exit before native Git sends data.
- [x] Cover deletions and tags using explicit MVP policy: reject unsupported tag updates; allow branch deletion only if it introduces no commits and does not alter tool-managed safety state. (As built: tags are checked like branches, so a tag on a future commit is refused. A deletion sends nothing and passes.)
- [x] Test ordinary `git push`, multi-ref push with one unsafe branch, force push, tag push, delete ref, empty stdin, and malformed input. (`prepush_hook.txtar`, `prepush_edge.txtar`. Malformed input is refused: the guard fails closed.)
- [x] Verify hook failures do not alter local or remote refs.

**Acceptance for milestone:** Both wrapper and hook paths assess all commits and reject unsafe pushes before remote refs move.

---

## Milestone 9: Doctor, end-to-end behavior, documentation, and release

### Task 9.1: Implement `doctor`

**Files:** Create `internal/cli/doctor.go`, tests.

- [ ] Check Git executable/version, global initialization, config/ledger schema validity, state-directory permissions, lock availability, current repo registration, hooks path/ownership/hash, active reservations, and recovery-required records. (As built so far: Git version, gitdrop on PATH, `GITDROP_NOW`, registration, the hook, aliases that skip gitdrop, and held reservations.)
- [x] Separate pass, warning, and failure results; return nonzero only when required operation is unsafe or state is corrupt/unusable.
- [ ] Keep doctor read-only. Offer explicit next commands but do not auto-repair.
- [ ] Test each diagnostic and verify state bytes and Git refs are unchanged.

### Task 9.2: End-to-end test supported workflows

**Files:** Add `internal/integration/` or root integration tests; add reusable repo helpers if duplicated.

- [x] Initialize temp XDG config/state roots and two Git repos sharing one cap. (As built: each scenario script gets its own HOME, XDG and gitdrop directories. Caps are per repository now, so no two repositories share one.)
- [x] Exercise a normal commit at available capacity, a scheduled commit after the cap, status/queue output, an explicit date and time, and the force override.
- [x] Simulate interrupted `gitdrop commit` transactions and prove doctor/recovery reports the expected state. (`crash_recovery.txtar`.)
- [x] Push to a temporary bare remote and prove future-dated commits are blocked by both `gitdrop push` and direct `git push` hook.
- [x] Test that hook bypass and plain `git commit` limits are documented and no false guarantee is printed. (README "Boundaries and risks" and "Git passthrough".)
- [x] Run tests with `-race` where supported; use deterministic fake clock for unit tests and local filesystem Git repos for integration.

### Task 9.3: Complete user documentation

**Files:** Update `README.md`; create `docs/state-format.md`, `docs/supported-workflows.md`, `docs/recovery.md`. (As built: one top-level `REFERENCE.md` with all three, since `docs/` holds private notes and is not tracked.)

- [x] Explain the use case without promising contribution activity or social outcomes.
- [x] Document prerequisites, install/build, PATH setup, global/local init, and how Git discovers `gitdrop` as `gitdrop`.
- [x] Provide complete examples for config, status, queue, plan, ordinary commit, scheduled commit, force, safe push, doctor, and uninstall.
- [x] Document each state file and backup/restore implications; distinguish config from irreplaceable recovery/ledger state.
- [x] Document behavior for hook bypass, plain `git commit`, custom hooks, signing, amend, rebase, merge, cherry-pick, worktrees, shallow clone, detached HEAD, tags, force pushes, and unmanaged commits.
- [x] Explain time-zone date semantics (was UTC), cap behavior, reservation behavior on failed commits, and how `force` affects the cap and push checks.
- [x] Include manual recovery procedures with copy/paste-safe commands only after each command's assumptions are stated.
- [x] Add troubleshooting for missing executable/PATH, hook mismatch, config parse error, locked state, and recovery-required operation.

### Task 9.4: Release checks and license decision

- [x] Run `gofmt -w` over Go sources, `go vet ./...`, `go test ./...`, `go test -race ./...`, and `go build -o dist/gitdrop ./cmd/gitdrop` on supported Linux.
- [x] Inspect generated `--help` and every README command against implementation. (Found and fixed: the root, `commit` and `--date`/`--at` texts still said days are UTC; README still said there was no remote-change chooser.)
- [x] Verify a fresh install works with no GitHub credentials and an offline local repository. (A full session ran under `unshare -rn`, with only a downed loopback: setup, limit, overflow, queue, plan, push to a local bare remote, hook refusal, doctor, uninstall.)
- [x] Verify no command makes network calls except native Git push. (gitdrop has no network code; `net` is linked only through pflag and text/template. Traffic comes from Git: the push, the fetch after a rejected push, and passed-through commands such as `pull`.)
- [x] License decided: keep the existing GPL-3.0 `LICENSE`; confirm README metadata matches.
- [x] Record known limitations and supported Git/Go version floors in release notes. (`RELEASE_NOTES.md`; nothing tagged.)

**Acceptance:** A fresh user can install, initialize, schedule a supported commit, inspect the ledger, and have an unsafe push refused, with tested recovery instructions.

---

## Milestone 10: Git-compatible wrappers (after the MVP)

The MVP passes every other Git command through unchanged. These tasks add time handling to the commands that create commits or touch the remote, one at a time, each with its own design note and tests.

- [x] `gitdrop git <args>` escape hatch. Pulled forward: build it before the first reserved command (collision 7).
- [x] `rebase` / `pull --rebase`: add `--committer-date-is-author-date` so replayed commits keep committer date equal to author date. (As built for `rebase`. `pull --rebase` runs Git's rebase unchanged; see Status decision 4.)
- [x] `cherry-pick` and `revert`: allocate dates like `commit` where Git lets us set them (single commit via `GIT_COMMITTER_DATE`/`--date`); decide how to handle ranges. (Status decision 4.)
- [x] `merge` and `pull` (merge commits are not counted today): decide whether merge commits need a date at all. (Status decision 4: dated after both sides, never counted.)
- [x] `stash`, `am`, `commit-tree`: decide whether they need handling or stay pass-through. (Status decision 28: pass-through.)
- [x] Remote conflicts: when the remote has changes gitdrop does not have, stop and ask which to keep (remote, local Git, or gitdrop's version), then resolve explicitly. (Status decision 22.)
- [x] `gitdrop push --all-due` and the systemd user timer for catch-up (see "Running when the computer is off"). (Status decision 26.)
- [ ] Opt-in push relay: a local bare repository set as `pushurl`, whose `pre-receive` hook forwards each push to the real remote synchronously and accepts only if the remote accepted (collision 8).
- [x] Local pull requests: `gitdrop pr` (Status decision 7), added at the user's request on 2026-12-22.
- [ ] Opt-in IDE shim `gitdrop-git` for the IDE's "path to Git" setting (VS Code `git.path`, JetBrains): `commit` goes to gitdrop with the default slot and no prompt, everything else passes through byte for byte. It must never block waiting for input.

## Command Contract at MVP

| Command | Reads | Writes | Network | Refusal cases |
|---|---|---|---|---|
| `gitdrop setup --global [--timer\|--no-timer]` | Global config/state, systemd user units | Creates defaults if missing; offers the catch-up timer | None | Invalid existing schema; cannot write private state |
| `gitdrop setup [--no-hook]` (in a repo) | Git repo, global state | Repository registration and the managed `pre-push` hook | None | Unsupported repo or an existing hook gitdrop did not write |
| `gitdrop limit [N] [--global\|--unset]` | Config | Atomic config replacement when N or `--unset` is given | None | Non-positive/non-integer N |
| `gitdrop queue [--json]` | Config, queue, repo history | Queue file (reconciled with Git) | None | Missing/invalid state |
| `gitdrop plan [N]` | Config, queue, repo history | Queue file (reconciled with Git) | None | Invalid N; no allocation horizon |
| `gitdrop git <args>` | Whatever Git reads | Whatever Git writes | Whatever Git does | None: always plain Git, even for names gitdrop owns |
| `gitdrop <any other git command>` | Whatever Git reads | Whatever Git writes | Whatever Git does | None added by gitdrop; reserved gitdrop names never fall through; an alias for a name gitdrop owns is refused |
| `gitdrop commit [--date D [--at T]] [git commit options]` | Config, queue, repo/index | Queue entry + a real `git commit` with its final dates | None | Unsupported repo or option, explicit day full, past time |
| `gitdrop force [git commit options]` | Config, queue, repo/index | Queue entry + a real `git commit`, marked as an override | None | Unsupported repo or option |
| `gitdrop merge\|rebase\|cherry-pick\|revert\|pull [git options]` | Config, queue, repo | Queue entries + the Git command run with gitdrop's dates | `pull` fetches | Same as the Git command; a single `revert` also as `commit` |
| `gitdrop pr <create\|list\|view\|diff\|checkout\|comment\|edit\|close\|reopen\|merge>` | Pull request store, repo | Pull request store; `merge` updates the base branch through `merge-tree`/`commit-tree` | None | Unknown or closed pull request, a missing branch, conflicts, a merge commit under `--rebase`, a base branch that cannot be updated (dirty worktree, or moved during the merge) |
| `gitdrop push [remote [branch]] [--all\|--all-due]` | Config, queue, local/remote refs | Remote ref through Git | Git transport | Bare `--force`; Git's own refusals |
| `gitdrop doctor` | Config, queue, repo, hooks | Queue file (reconciled with Git) | None | Returns warnings/errors by diagnostic severity |
| `gitdrop uninstall [--purge]` | Repo registration, hook files | Removes only owned hooks and local registration; `--purge` also this repository's queue, pull requests and settings | None | None: a hook gitdrop did not write is left alone |

Exact positional syntax may be adjusted while preserving these contracts; update this table and tests in the same change.

## Cross-Cutting Verification Rules

- Unit tests pass clocks, paths, IO writers, Git runners, and state locations explicitly; avoid process-global state where possible.
- Integration tests use temporary directories and local Git repositories; never operate on the developer's real repo or remotes.
- Every mutating command gets at least one refusal-path test asserting which files, refs, index, and worktree remain unchanged.
- Every state transition test checks the JSON state and actual Git commit/ref values, not just printed output.
- Tests for read-only commands compare state file bytes and refs before/after.
- Any test that creates commits sets author/committer identity locally and sets dates explicitly so results are deterministic.
- No tests, command, or hook may rely on network availability; push integration uses a temporary local bare remote.
- Before a milestone is accepted: `gofmt`, targeted tests, then `go test ./...`; at final release also `go vet` and race tests.
- Do not weaken a failing safety test to match current behavior without updating this plan's decision and explaining the product impact.

## Delivery Order and Review Gates

1. Finish Milestone 0 before Go setup so naming and supported behavior are consistent.
2. Complete Milestones 1–3 and review package boundaries before persisting state.
3. Complete and review Milestone 4 independently; allocation logic should remain pure.
4. Complete setup/read-only commands and hook ownership (Milestones 5–6) before implementing commit mutation.
5. At the start of Milestone 7, review the transaction state machine and failure recovery design. Do not proceed if an interrupted operation can lose a commit or silently change user history.
6. Review push ref selection with local bare-remote integration tests before adding `pre-push` enforcement.
7. Finish diagnostics, user docs, and release criteria only after the implemented behavior matches the command contract.

Each milestone should leave the default branch buildable and should be committed in small units using the repository's chosen commit conventions. A change to a safety assumption requires updating this plan, README, tests, and command help together.
