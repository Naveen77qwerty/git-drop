# Release notes

## Unreleased: first prototype

Not tagged yet. This is the state of `main` as of 2026-12-23.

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

A differential test runs 161 scenarios twice, once with `git` and once with `gitdrop`, and compares each step and the final repository. 37 of them also ran against GitHub. It found:

- **Tag and refspec pushes failed.** `gitdrop push origin v1`, `--tags`, `--delete` and `main:other` said `no local branch`. They now run as `git push` behind the pre-push guard, and are refused when the guard is missing or `--no-verify` would skip it. Several branch names and `HEAD` stay in the queue; `--follow-tags` sends only tags on the commits that leave; `+<ref>` is refused like `--force`.
- **Push config was ignored.** `remote.pushDefault` and `branch.<name>.pushRemote` (a fork workflow) sent commits to the upstream instead of the fork; `remote.<name>.push` refspecs were ignored. All three are followed now, and the queue measures a fork-workflow branch against the fork, so a commit already there is not pushed again.
- **An up-to-date rebase rewrote every commit**, so the branch needed a force push. It now changes nothing, as in Git.
- **A revert could not be finished with `gitdrop commit`** after a conflict or `revert -n`. It now takes a slot like any commit.
- **`rebase --ignore-date` skipped the schedule**, making queued commits due at once. It is refused now, like `commit --reset-author`.
- **Outside a repository**, every command printed its whole usage text. It now prints one line and exits 1.
- **`gitdrop -C <path> commit` was refused.** `-C` now works before gitdrop's own commands.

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

- **Git as the judge.** `TestGitCompat` runs 161 scenarios as `git` and as `gitdrop` and compares them. All pass locally, and the 37 remote ones pass against a GitHub repository. [COMMANDS.md](COMMANDS.md) lists the scenarios behind each command.
- **Tests.** Unit tests, plus 38 testscript scenarios against real temporary repositories and bare remotes. All pass under `go test -race`. Statement coverage is 86.8% across all packages, and 100% in `internal/schedule`.
- **Random-history test.** It drives commits, amends, rebases, merges, resets, pushes and remote divergence against an independent model of the rules. Each seed uses its own time zones. The latest run, with every action including remote divergence, was 20 seeds × 150 steps: 0 violations. One sample seed made 759 rule checks, 5 teammate pushes and 4 divergence resolutions.
- **Concurrency test.** Six worktrees commit at once and never exceed the shared limit. It passed 5 runs out of 5.
- **Offline run.** A full session (setup, limit, commit past the limit, queue, plan, push, hook refusal, doctor, uninstall) passed in a network namespace with no interfaces up.
- **Real GitHub repository.** The check used a test account's repository, with GitHub's API as the judge:
  - Only due commits arrived, with their SHAs and `+0530` dates intact.
  - Held commits stayed home, and a plain `git push` was refused.
  - A commit pushed from elsewhere led to a rejection, a fetch and the divergence choice; `--rebase` resolved it.
  - The contributions API placed a `00:30 +0530` commit on its own date, not the UTC one.
  - It also found the upstream-name bug fixed above.
