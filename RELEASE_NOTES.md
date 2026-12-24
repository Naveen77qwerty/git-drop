# Release notes

## Unreleased: first prototype

Not tagged yet. This is the state of `main` as of 2026-12-24.

### What it does

- **Daily limit.** Each repository allows 20 counted commits a day by default (`gitdrop limit`, per repository or global). Commits are counted from the repository itself, so plain `git commit` counts too. `--fixup` and `--squash` commits, merges and forced commits don't count.
- **Scheduling.** `gitdrop commit` keeps the current time while today has room. When today is full it asks for a date and time; the default is the next day with room, at hourly slots from 00:00. Without a terminal it takes the default. `--date` and `--at` pick a slot directly.
- **Time zones.** Days run in one IANA zone, UTC unless set. Each commit counts on the date its own offset shows, the way GitHub places commits.
- **Push queue.** Each branch's outgoing commits form a FIFO queue. `gitdrop push` sends only the due prefix, and the pre-push hook stops plain `git push` from sending future-dated commits or tags.
- **Remote changes.** When the remote has commits you lack, `push` asks whether to put yours on top, merge, keep theirs (yours are saved under `refs/gitdrop/kept/`), or overwrite with a lease.
- **Catch-up.** An optional hourly systemd user timer (`gitdrop setup --global --timer`) pushes what came due while the machine was off.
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

A differential test runs 194 scenarios twice, once with `git` and once with `gitdrop`, and compares each step and the final repository. 67 of them also ran against GitHub. It found:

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

### Known limits

- **The hook is a safety net, not enforcement.** `git push --no-verify`, another clone, another machine or a client without hooks can push early.
- **The limit is per clone.** Two clones of one repository each allow the full limit.
- **Plain `git commit` is not scheduled.** It counts, but it can take a day over the limit.
- **Squash merges count twice for a while.** A squash-merged local pull request counts twice until its branch is deleted (`gitdrop pr merge N --squash -d` avoids it).
- **Rebased commits keep their times.** A rebased commit can be dated before its new parent. It still leaves only together with that parent.
- **No remote, short history.** In a repository without a remote, queue entries older than a branch's 50 newest commits are marked dropped.
- **Shared hooks directory.** A global `core.hooksPath` puts the hook in that shared directory, so it guards every repository that uses it.
- **Inspection commands write state.** `queue`, `plan`, `limit` and `doctor` refresh gitdrop's queue file. They never change Git.
- **Contribution graphs are not promised.** GitHub applies its own rules (email association, default branch, forks), so gitdrop cannot promise how commits show there.

### Verification

- **Git as the judge.** `TestGitCompat` runs 194 scenarios as `git` and as `gitdrop` and compares them, commits by content and identity. All pass locally, and the 67 remote ones, pull requests merged by GitHub included, pass against a GitHub repository. [COMMANDS.md](COMMANDS.md) lists the scenarios behind each command.
- **Tests.** Unit tests, plus 66 testscript scenarios against real temporary repositories and bare remotes. All pass under `go test -race`. Statement coverage was 86.8% across all packages on 2026-12-24, and 100% in `internal/schedule`.
- **Commit options fuzzed against Git.** `FuzzParseCommitAgreesWithGit` runs random `commit` command lines (exact, abbreviated and negated options, values that look like options) through gitdrop's parser and through `git commit`, and fails when they disagree on whether a commit is made, amends, or is a fixup. About 30,000 lines found one difference (`-z`), now fixed.
- **Random-history test.** It drives commits, amends, rebases, merges, resets, pushes and remote divergence against an independent model of the rules. Each seed uses its own time zones. A run of 64 seeds × 200 steps on 2026-12-25 found one bug (commits already on the remote shown as outgoing, decision 74); after the fix, all 64 passed. One sample seed made 759 rule checks, 5 teammate pushes and 4 divergence resolutions.
- **Concurrency tests.** Six worktrees commit at once and never exceed the shared limit (5 runs out of 5). Eight commands starting at once in each of five new repositories agree on one ID per repository.
- **Offline run.** A full session (setup, limit, commit past the limit, queue, plan, push, hook refusal, doctor, uninstall) passed in a network namespace with no interfaces up.
- **Real GitHub repository.** The check used a test account's repository, with GitHub's API as the judge:
  - Only due commits arrived, with their SHAs and `+0530` dates intact.
  - Held commits stayed home, and a plain `git push` was refused.
  - A commit pushed from elsewhere led to a rejection, a fetch and the divergence choice; `--rebase` resolved it.
  - The contributions API placed a `00:30 +0530` commit on its own date, not the UTC one.
  - It also found the upstream-name bug fixed above.
