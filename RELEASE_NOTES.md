# Release notes

## Unreleased: first prototype

Not tagged yet. This is the state of `main` as of 2026-12-30.

### What it does

- **Daily limit.** Each repository allows 20 counted commits a day by default (`gitdrop limit`, per repository or global). Commits are counted from the repository itself, so plain `git commit` counts too. `--fixup` and `--squash` commits, merges and forced commits don't count.
- **Scheduling.** `gitdrop commit` keeps the current time while today has room. When today is full it asks for a date and time; the default is the next day with room, at hourly slots from 00:00. Without a terminal it takes the default. `--date` and `--at` pick a slot directly.
- **Time zones.** Days run in one IANA zone, UTC unless set. Each commit counts on the date its own offset shows, the way GitHub places commits.
- **Push queue.** Each branch's outgoing commits form a FIFO queue. `gitdrop push` sends only the due prefix, and the pre-push hook stops plain `git push` from sending future-dated commits or tags.
- **Remote changes.** When the remote has commits you lack, `push` asks whether to put yours on top, merge, keep theirs (yours are saved under `refs/gitdrop/kept/`), or overwrite with a lease.
- **Catch-up.** An optional hourly systemd user timer (`gitdrop setup --global --timer`) pushes what came due while the machine was off. It pushes only to remote branches that exist: a new branch needs one `gitdrop push` first.
- **Git compatibility.** gitdrop wraps merge, rebase, cherry-pick, revert and pull so dates stay in order, and keeps local pull requests (`gitdrop pr`). Every other command passes through to Git; `gitdrop git <args>` always runs plain Git.
- **Inspection.** `gitdrop queue [--json] [--explain DATE]`, `plan N` and `doctor`.

### Requirements

- Git 2.41 or newer (`git log --since-as-filter`, `git merge-tree --write-tree`).
- Go 1.25 or newer to build.
- Linux. That is where it is developed and tested. The catch-up timer needs systemd; elsewhere, run `gitdrop push --all-due` from cron.
- No network access and no GitHub credentials. The only network traffic comes from Git itself: the push, the fetch gitdrop runs after a rejected push, and commands you pass through, like `pull`.

### Fixed by the real-remote check

- `gitdrop push` no longer pushes a branch into an upstream with another name (`git switch -c feature origin/main`). The catch-up timer was affected too. Git's default refuses this, and now gitdrop does as well, unless `push.default` is `upstream`.

### Fixed by the Git compatibility test

A differential test runs 195 scenarios twice, once with `git` and once with `gitdrop`, and compares each step and the final repository. 67 of them also ran against GitHub. It found:

- **Tag and refspec pushes failed.** `gitdrop push origin v1`, `--tags`, `--delete` and `main:other` said `no local branch`. They now run as `git push` behind the pre-push guard, and are refused when the guard is missing or `--no-verify` would skip it. Several branch names and `HEAD` stay in the queue; `--follow-tags` sends only tags on the commits that leave; `+<ref>` is refused like `--force`.
- **Push config was ignored.** `remote.pushDefault` and `branch.<name>.pushRemote` (a fork workflow) sent commits to the upstream instead of the fork; `remote.<name>.push` refspecs were ignored. All three are followed now, and the queue measures a fork-workflow branch against the fork, so a commit already there is not pushed again.
- **An up-to-date rebase rewrote every commit**, so the branch needed a force push. It now changes nothing, as in Git.
- **A revert could not be finished with `gitdrop commit`** after a conflict or `revert -n`. It now takes a slot like any commit.
- **`rebase --ignore-date` skipped the schedule**, making queued commits due at once. It is refused now, like `commit --reset-author`.
- **Outside a repository**, every command printed its whole usage text. It now prints one line and exits 1.
- **`gitdrop -C <path> commit` was refused.** `-C` now works before gitdrop's own commands.

### Fixed by the GitHub pull-request check

Pull requests merged by GitHub itself (squash, rebase, merge commit, "Update branch", a protected branch, stacked pull requests) found:

- **The timer re-created merged branches.** After GitHub deleted a merged branch and `fetch --prune` removed it here, the hourly `push --all-due` pushed the local branch again every hour. Such a branch is now marked `(gone)` in `queue`, and the timer skips it.
- **`gitdrop push origin feature2` went to the upstream's name**, and `-u` did not move the upstream, so pushing a renamed branch was refused. A named branch now goes to its own name and `-u` makes that the upstream, as in Git.
- **A rejected push left `origin/HEAD` behind.** gitdrop's follow-up fetch fetched everything, and Git 2.48+ then creates `refs/remotes/origin/HEAD`. It now fetches only the rejected branch.
- **Editors' push options were unknown.** `--porcelain`, `--progress`, `--thin`, `-4`, `--signed`, `--branches`, `--repo` and the like now go to Git.

### Fixed by the audit

- **The catch-up timer could not push.** The pre-push hook ran `gitdrop` from PATH, and systemd's PATH lacks `~/go/bin`, where `go install` puts it, so every push the timer made failed at the hook. IDEs started from the desktop hit the same. The hook now falls back to gitdrop's full path. Run `gitdrop setup` again in repositories set up before this.
- **Single-branch clones reported pushes that never happened.** In a clone that fetches only some branches, a pushed branch stayed outgoing and every later push said "pushed" again. Such a push is now refused with the `git remote set-branches --add` fix.
- **The timer failed every hour because of a local-only repository.** gitdrop registers every repository it is used in; one with no remote made `push --all-due` exit 1 on each run. The timer now skips it.
- **A duplicate `gitdrop pr create`**, and 19 other `pr` refusals about the state of a pull request or branch (and `revert`'s "nothing to revert"), printed the whole usage text and exited 2. They now print one line and exit 1.
- **The guard let a held commit out to a URL.** `git push <url> main` skipped every commit already on any remote's tracking refs, so a commit you had backed up elsewhere went out early. A URL is now checked on its own.
- **The timer pushed whatever sat at a registered path.** A deleted clone failed the timer every hour; a repository now at a moved one's old path was pushed and registered. Both are skipped with one line now. Run from a Git alias in a linked worktree, the timer also took every repository for that one; it no longer does.
- **`--force-with-lease` could drop a teammate's commit.** On a branch that had merged the remote's new commit behind a commit that waits, the lease push sent an older due commit as a forced update. A lease now overwrites only a branch that no longer contains its remote branch.
- **A `.mailmap` entry for your own address switched the limit off.** Your commits were compared by their mapped address with your unmapped one, so none counted. Both sides are mapped now.
- **A commit interrupted after Git wrote it lost its record.** Ctrl-C at the wrong moment canceled the reservation, so a forced commit began to count. The commit is now recorded as reserved.
- **A reworded fixup pushed a day over its limit.** A `--fixup` or `--squash` commit whose subject was edited into a normal one counted without a slot. It is now recorded as forced.
- **`commit --dry-run --no-dry-run` made an unscheduled commit.** gitdrop took it for a dry run while Git made the commit. The dry-run options now resolve as in Git.
- **`commit --amend -C <old>` backdated the commit**, to the reused commit's day, and `--no-date` let a reused date replace the slot. The amended commit now keeps its own date, and `--no-date` only takes back an earlier `--date`.
- **`revert -s A B` reverted both under one slot.** `-s` (sign-off) was read as taking a value. Each revert gets its own slot again.
- **`cherry-pick -m 1 <merge>` added a counted commit without a slot.** It is refused now; `cherry-pick -n -m 1`, then `gitdrop commit`, gives the copy a slot.
- **`pull --rebase=no` was taken for a rebase**, so its merge commit was not dated after the local commits. Git's false values now mean a merge.
- **Setup could overwrite, and uninstall delete, your own pre-push hook** when it carried gitdrop's marker line but no checksum. Only the exact old gitdrop hook is replaced now; anything else is kept unless `--force-hooks`.
- **`pr merge` moved a base branch that was being rebased** in another working tree, so the rebase or the merge was lost. It is refused now, as `git branch -f` refuses it.
- **A branch with no commits of its own was never pushed.** Staging fast-forwarded to main, or a release branch cut from `origin/main`, said "nothing to push". An explicit push now moves or creates its remote branch.
- **The timer pushed past a review step.** On a remote whose `remote.<name>.push` sends pushes to review (Gerrit's `refs/for/main`), it pushed straight to the branch. It skips such remotes now.
- **`--keep-remote` could undo a teammate's work in another working tree.** It moved a branch checked out there without updating its files. It refuses that now, as `git branch -f` does.
- **Using gitdrop in a linked worktree could stop the timer for the repository.** The registry followed the worktree, and once it was removed the timer skipped the repository. A worktree or a `cp -r` copy no longer takes the entry over.
- **Commands started at once in a new repository could each give it a different ID.** Its ID is now created under the state lock, so they agree.
- **`--no-push-option -o x` sent no push option**, and `--no-follow-tags --follow-tags` followed no tags: gitdrop reordered them. They now reach Git in the order given.
- **`gitdrop merge -` and a bare `gitdrop merge` could date the merge before its other side.** That side now sets the floor too.
- **`doctor` said `ok` for an old pre-push hook** that the timer could not run (it finds gitdrop on PATH only). It now says to run `gitdrop setup`.
- **`gitdrop rebase -m main` could date every replayed commit now.** `-m` was read as taking a value, so gitdrop took the rebase for a no-op and left out `--committer-date-is-author-date`. Only options known to change nothing can make a rebase a no-op now.
- **`commit -z` was taken for a commit.** Git reads `-z` as `--porcelain`, a dry run; so does gitdrop now. A fuzz test now runs random `commit` command lines through gitdrop's parser and through Git and fails when they disagree.
- **A `cp -r` copy shared the original's queue.** A command there could drop the original's entries (a forced commit then started to count), and `uninstall` there unregistered the original. A copy now gets its own ID the first time gitdrop runs in it, and the timer treats it as a repository of its own.
- **One hung push could stop the timer for every repository.** The service now stops a run after 30 minutes, and the next hour tries again. Run `gitdrop setup --global --timer` once to rewrite the unit.
- **Commits already on the remote could show as outgoing.** Git cuts its walk of "what the remote lacks" short when commit dates run backwards, which scheduled commits cause. The queue now measures each branch from its merge bases with the remote, which are exact.

### Fixed by reviewing the audit

A review of the audit's fixes found:

- **The timer published branches you never pushed.** `push --all-due` pushed every branch with due commits, so `git switch -c experiment` and one commit put `origin/experiment` on the remote within the hour, and a fork branch deleted after its merge came back every hour. Only an explicit `gitdrop push` creates a remote branch now; the timer takes over after that.
- **`push.default=nothing` was ignored.** `gitdrop push` with no branch named pushed anyway, where `git push` refuses. It refuses too now, in Git's words.
- **Someone else's clock could block a push to a URL or a new remote.** With nothing to say what such a remote holds, the guard checked every commit, a teammate's future-dated one included. It now checks only yours (author or committer, after `.mailmap`).
- **A commit waiting in its editor could take over another terminal's commit.** When its message was then left empty, gitdrop reported the other commit as its own (`#1 queued`) and stored it twice; `commit --amend` reported a false "amended". The aborted command now releases its slot and leaves the other commit alone.
- **`uninstall` left the hook behind after `core.hooksPath` changed** (Husky, say). That old hook ran again once the setting went away, and failed every push once gitdrop was removed. Uninstall now also removes it from where setup put it, inside the repository.
- **Abbreviated and clustered options got past the wrappers.** Git reads `rebase --ignore-d` as `--ignore-date`, `merge --cont` as `--continue` and `revert -sn` as `-s -n`; gitdrop missed them, so `rebase --ignore-d` dated replayed commits now and made scheduled ones due at once, and `rebase --cont` failed. The wrappers now read options as Git does.

### Fixed by the second review

A second review round, plus a timing run on a large repository, found:

- **An edited hook could outlive `--force-hooks`.** After an uninstall left an edited hook in `.git/hooks` and `core.hooksPath` then moved, `uninstall --force-hooks` no longer looked there. It always checks Git's default folder now.
- **Every command walked every branch's history, pushed or not.** In a repository with 20,000 commits, 300 remote branches and 21 pushed local branches, `gitdrop queue` took 0.33 s; a branch whose tip the remote already has now costs no walk, and the same command takes 0.05 s.
- **A failed commit could still claim a plain `git commit`.** The earlier fix left a window: a commit made with plain Git, or by `gitdrop force`, while an editor stood open was reported as the waiting command's (`#4 queued`, `#3 amended`). A moved HEAD is now taken only if it carries the time gitdrop reserved for it.
- **Two worktrees at the date prompt could take the same second.** Both pressed Enter on the same offer and got commits with one author time, which is how gitdrop tells commits apart. A time another commit holds is refused now, and the prompt then offers a free slot instead of the refused one. `y` and `yes` accept an offer, like Enter.
- **`gitdrop commit --date` was ignored when concluding a merge,** and is refused now (merge commits never count). **`--fixup=reword:` with nothing staged bypassed gitdrop** and used the real clock; it is scheduled like any fixup now.
- **Option values were read as revisions.** `gitdrop revert --no-edit -sX ours HEAD` failed on `ours`, and `gitdrop merge -qm msg` dated the merge too early. Each wrapper now reads its options from one table per command. revert and cherry-pick take long options only by their full names, as Git does, and `gitdrop revert` with no commit shows Git's usage. When several picked commits are out of date order, the copies are dated so none comes before its parent.
- **`push.default` `matching`, `current` and `upstream` were not followed.** `matching` pushed only the current branch, `current` refused a branch whose upstream had another name, and `upstream` pushed to a remote that was not the upstream's. Each now does what `git push` does. The timer no longer fails every hour on a branch whose push remote is a typo or a URL; it skips it with one line.
- **Another terminal's commits were labelled as gitdrop's.** A commit made in another worktree while `gitdrop merge`, `cherry-pick`, `pull` or `pr merge` ran was shown as theirs. And a pull recorded the remote's merge commits as queue entries: 50 entries for a pull over 50 upstream merges, and every merge in the newest 1000 commits for a first pull into an empty repository. Both are fixed.
- **`pr` edge cases.** `pr diff 1 <path>` failed; `pr merge --rebase` refused an orphan branch as "a merge commit"; `pr merge -d` failed after merging when the base was checked out in another worktree; a re-run after a killed `pr merge` made an empty squash commit or stopped on a conflict with its own commits; and `pr list` rewrote `prs.json` on every run. All fixed.

### Fixed by testing against the lab repository

Each earlier report was replayed against `gitdrop-lab` and fresh clones of it; these were confirmed and fixed, each with a test that fails on the code before the fix.

- **A future-dated commit could be published early.** A commit of yours on another remote-tracking branch (a stale ref of a deleted branch, another remote's, the fetch URL's when the push URL differs) or below a 1000-commit queue went out unchecked when push moved a branch. Push now waits while any of your commits the destination branch lacks is dated later.
- **Pushes went to the wrong branch.** With a tag named like a branch, the branch became `heads/<name>`, and `push --all` created `refs/heads/heads/<name>`. `push --all` (and the timer) pushed into a branch's upstream instead of its own name, as `git push --all` does; under `push.default=upstream`, feature work landed on `main`. `push --merge` merged a local branch named `origin/main` instead of the remote one.
- **`pr merge -d` could lose work.** With `branch.<base>.mergeOptions=--squash`, the base never moved, yet the pull request was marked merged and its branch deleted. And a branch that gained commits during the merge was deleted with them. Both fixed.
- **Limits were exceeded.** A commit at 23:59:59 could roll into tomorrow and put it over its limit. Two concurrent squash merges took the same slot. `commit --amend --date` made a forced commit count, refused a fixup on a full day, and could date a merge before its second parent.
- **Plain Git ran past a full day.** `gitdrop -C <repo> ci`, `-c alias.x=commit`, an alias of an alias, and `help.autocorrect` in the `-C` repository each made a plain `git commit`; `revert -` and `cherry-pick -` ran as plain Git. All refused or scheduled now. `revert` also refuses a detached HEAD and a shallow clone, as `commit` does.
- **Smaller fixes.** An explicit push of a branch behind its remote fails, as with Git; a push gitdrop could never see land (a custom fetch destination) is refused; `push --keep-remote` twice in one second works; `merge -m -` is dated correctly; a squash moved to a later day says so; and the queued line, an invalid `GITDROP_NOW`, a skipped DST time and `uninstall` from a worktree all say what really happened.

### Known limits

- **The hook is a safety net, not enforcement.** `git push --no-verify`, another clone, another machine or a client without hooks can push early.
- **The limit is per clone.** Two clones of one repository each allow the full limit.
- **Plain `git commit` is not scheduled.** It counts, but it can take a day over the limit.
- **Squash merges count twice for a while.** A squash-merged local pull request counts twice until its branch is deleted (`gitdrop pr merge N --squash -d` avoids it).
- **Rebased commits keep their times.** A rebased commit can be dated before its new parent. It still leaves only together with that parent.
- **No remote, short history.** In a repository without a remote, queue entries older than a branch's 50 newest commits are marked dropped.
- **Shared hooks directory.** A global `core.hooksPath` puts the hook in that shared directory, so it guards every repository that uses it.
- **Inspection commands write state.** `queue`, `plan`, `limit` and `doctor` refresh gitdrop's queue file. They never change Git. (`pr list`, `pr view` and `pr diff` only read.)
- **`push.default=matching` is partial.** Only branches with commits to send are moved: a branch that is behind, or whose upstream has another name, is left out, where Git would try it.
- **`cherry-pick --continue` keeps the tip's date.** After a stopped pick of several commits, the remaining copies are not re-dated if they are out of order among themselves.
- **`pr diff` option values.** An option whose value is the next argument goes after the number or takes `=` (`--diff-filter=M`).
- **Big repositories.** Every branch with commits the remote lacks costs one history walk per command; a commit-graph (`git maintenance start`) makes it about three times faster.
- **Copies still count.** An amended commit's original still counts while another branch has it, as both would be published.
- **Remembered commits and time zones.** A commit pushed and then removed from the remote is remembered by its second only; after a zone change it can fall on another day.
- **The timer trusts the last fetch.** With a push URL that differs from the fetch URL, it can create a branch the push URL lacks.
- **Contribution graphs are not promised.** GitHub applies its own rules (email association, default branch, forks), so gitdrop cannot promise how commits show there.

### Verification

- **Git as the judge.** `TestGitCompat` runs 195 scenarios as `git` and as `gitdrop` and compares them, commits by content and identity. All pass locally, and the 67 remote ones, pull requests merged by GitHub included, pass against a GitHub repository (again on 2026-12-25, after the second review round). [COMMANDS.md](COMMANDS.md) lists the scenarios behind each command.
- **After the lab round (2026-12-30).** The 67 remote compatibility scenarios pass against `gitdrop-lab`; the fixed reports were replayed live there and behave; `go test -race ./...` passes; six new random-history seeds (2001–2006, 250 steps) pass.
- **Tests.** Unit tests, plus 115 testscript scenarios against real temporary repositories and bare remotes. All pass under `go test -race`. Statement coverage was 88.6% across all packages on 2026-12-25 (86.8% the day before), and 100% in `internal/schedule`. The Git-compatibility and random-history tests now pass in coverage runs too; they used to fail there on a warning from Go.
- **Commit options fuzzed against Git.** `FuzzParseCommitAgreesWithGit` runs random `commit` command lines (exact, abbreviated and negated options, values that look like options) through gitdrop's parser and through `git commit`, and fails when they disagree on whether a commit is made, amends, or is a fixup. About 30,000 lines found one difference (`-z`), now fixed; 60,000 more on 2026-12-25 after the wrapper and commit fixes, and 19,000 after the second review round, found none.
- **Random-history test.** It drives commits, amends, rebases, merges, resets, pushes and remote divergence against an independent model of the rules. Each seed uses its own time zones. A run of 64 seeds × 200 steps on 2026-12-25 found one bug (commits already on the remote shown as outgoing, decision 74); after the fix, all 64 passed, and they passed again after each of the two review rounds. One sample seed made 759 rule checks, 5 teammate pushes and 4 divergence resolutions.
- **Concurrency tests.** Six worktrees commit at once and never exceed the shared limit (5 runs out of 5). Eight commands starting at once in each of five new repositories agree on one ID per repository.
- **Offline run.** A full session (setup, limit, commit past the limit, queue, plan, push, hook refusal, doctor, uninstall) passed in a network namespace with no interfaces up.
- **Real GitHub repository.** The check used a test account's repository, with GitHub's API as the judge:
  - Only due commits arrived, with their SHAs and `+0530` dates intact.
  - Held commits stayed home, and a plain `git push` was refused.
  - A commit pushed from elsewhere led to a rejection, a fetch and the divergence choice; `--rebase` resolved it.
  - The contributions API placed a `00:30 +0530` commit on its own date, not the UTC one.
  - It also found the upstream-name bug fixed above.
