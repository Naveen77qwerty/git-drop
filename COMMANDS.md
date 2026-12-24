# gitdrop command guide

gitdrop is Git with a clock. You type `gitdrop` where you would type `git`.
Most commands go to Git untouched. A few get dates from a daily schedule,
and `push` sends commits only when their time has come.

This guide goes through every command: what gitdrop adds, when to use it,
how to use it, the edge cases, and when it refuses. Every claim names the
test that checks it. Most of those tests run each scenario twice, once with
`git` and once with `gitdrop`, and compare the results ([How this guide was
checked](#how-this-guide-was-checked)).

For state files, recovery and troubleshooting, see [REFERENCE.md](REFERENCE.md).
For installing, see the [README](README.md).

**Contents**

1. [How to read a command section](#how-to-read-a-command-section)
2. [Five ideas behind every command](#five-ideas-behind-every-command)
3. [Command map](#command-map)
4. Making commits: [commit](#gitdrop-commit) · [amend](#gitdrop-commit---amend) · [fixup and squash](#--fixup-and---squash) · [reusing a message](#-c--c-and---reuse-message) · [force](#gitdrop-force) · [revert](#gitdrop-revert)
5. Combining branches: [merge](#gitdrop-merge) · [rebase](#gitdrop-rebase) · [cherry-pick](#gitdrop-cherry-pick) · [pull](#gitdrop-pull)
6. Sending commits: [push](#gitdrop-push) · [fetch, clone, remote](#fetch-clone-and-remote)
7. [Local pull requests: pr](#gitdrop-pr)
8. The schedule: [queue](#gitdrop-queue) · [plan](#gitdrop-plan) · [limit](#gitdrop-limit)
9. Setting up: [setup](#gitdrop-setup) · [doctor](#gitdrop-doctor) · [uninstall](#gitdrop-uninstall)
10. [Everything else: commands passed to Git](#everything-else-commands-passed-to-git)
11. [Global options, aliases and help](#global-options-aliases-and-help)
12. [Exit codes and environment](#exit-codes-and-environment)
13. [Deliberate differences from Git](#deliberate-differences-from-git)
14. [How this guide was checked](#how-this-guide-was-checked)

---

## How to read a command section

Each command section has the same parts:

| Part | What it tells you |
|---|---|
| **Synopsis** | How to type it. |
| **What gitdrop adds** | The difference from the same Git command. If nothing is listed, it behaves like Git. |
| **Use it when** | The situations it is meant for. |
| **Examples** | Commands you can copy. |
| **Edge cases** | Situations that behave in a way you might not expect. |
| **When it does not work** | What gitdrop refuses, the message you see, and what to do instead. |
| **Checked by** | The tests behind the section. Names in `code` are scenarios in [compat_cases_test.go](internal/cli/compat_cases_test.go). Linked `.txtar` files are scripts in [testdata/script](internal/cli/testdata/script). |

A message is shown as gitdrop prints it, after `gitdrop: `. A `hint:` line
follows most refusals and names the next step.

---

## Five ideas behind every command

**1. The schedule.** Each repository has a daily limit: 20 commits unless you
change it. While today has room, a commit made with gitdrop keeps the current
time. Once today is full, the commit gets a time on the next day with room, on
the hour from 00:00. A commit is never dated before the commit it builds on.
gitdrop sets both dates (author and committer) when it creates the commit, so
it never rewrites anything later just to schedule it.

**2. What counts.** gitdrop counts from the repository itself, not from its
own notes. A commit counts on the date its own timestamp shows (the way
GitHub's contribution graph places it). These never count: merge commits,
`fixup!`, `squash!` and `amend!` commits, and commits made with
`gitdrop force`. Plain `git commit` commits do count, but they are not
scheduled. So only commits made through gitdrop keep a day under its limit.

**3. The day's time zone.** Days run from 00:00 to 24:00 in one zone: UTC
unless `gitdrop limit --timezone` picks another. The zone decides when
"today" starts and where 00:00 falls for overflow slots.

**4. The queue.** Each branch's local commits (the ones not on its remote yet)
form a first-in, first-out queue. `gitdrop push` sends the longest run of
*due* commits from the oldest, and stops at the first commit scheduled for
later. Each commit in the queue is in one of three states:

| State | Meaning |
|---|---|
| `ready` | Its time has come; `gitdrop push` sends it now. |
| `waiting` | Scheduled for later. |
| `blocked` | Due, but behind a waiting commit. The branch drains in order. |

**5. The guard.** `gitdrop setup` installs a pre-push hook. It refuses any
`git push` that would send a commit dated later than now: branches, tags,
mirror pushes, every ref. It is a safety net on this machine only.
`git push --no-verify`, another clone or a client without hooks is not guarded.

**And everything else goes to Git.** A command gitdrop does not handle runs as
`git` with the same arguments, input, output and exit status. `gitdrop git
<args>` always runs plain Git, even for a command gitdrop handles.

---

## Command map

| Command | gitdrop's part | Section |
|---|---|---|
| `commit` | Dates from the schedule; asks when today is full | [commit](#gitdrop-commit) |
| `force` | A commit that skips the limit and never counts | [force](#gitdrop-force) |
| `revert` | Each revert commit takes a slot | [revert](#gitdrop-revert) |
| `merge` | The merge commit is dated after both sides | [merge](#gitdrop-merge) |
| `rebase` | Replayed commits keep their scheduled times | [rebase](#gitdrop-rebase) |
| `cherry-pick` | The copy keeps the author date; its commit date follows the branch tip | [cherry-pick](#gitdrop-cherry-pick) |
| `pull` | A merge commit is dated after the branch tip | [pull](#gitdrop-pull) |
| `push` | Sends only due commits, oldest first | [push](#gitdrop-push) |
| `pr` | Pull requests kept on this machine | [pr](#gitdrop-pr) |
| `queue`, `plan`, `limit` | Show and set the schedule | [queue](#gitdrop-queue) |
| `setup`, `doctor`, `uninstall` | Install and check the guard and timer | [setup](#gitdrop-setup) |
| `git` | Always plain Git | [Global options](#global-options-aliases-and-help) |
| anything else | Passed to Git unchanged | [Everything else](#everything-else-commands-passed-to-git) |

---

# Making commits

## `gitdrop commit`

**Synopsis**

```sh
gitdrop commit [--date YYYY-MM-DD [--at HH:MM[:SS]]] [any git commit option]
```

**What gitdrop adds**

- Under today's limit, the commit keeps the current time and counts on today.
- When today is full, gitdrop asks at a terminal:
  `Schedule for 2026-12-24 00:00 UTC? [Enter = yes, YYYY-MM-DD [HH:MM] = another time, q = cancel]`.
  Without a terminal (a script, an IDE) it takes that default.
- `--date` picks the day; `--at` adds an exact time on it, both in gitdrop's zone.
- After each commit gitdrop prints where it went, for example
  `#3 queued for 2026-12-23 10:00 UTC (3 of 20 on 2026-12-23)`.
- Every other `git commit` option works as in Git: `-a`, `-m`, `-F`, `-F -`,
  pathspecs, `-i`, `-o`, `--allow-empty`, `--allow-empty-message`, `-s`,
  `--trailer`, `--author`, `--cleanup`, `--dry-run`, `-e` and the editor,
  `--no-verify`, `-q`, `-v`, `-S` (signing).

**Use it when** you make any commit you want counted and kept under the limit.

**Examples**

```sh
gitdrop commit -am "Fix the parser"            # today, if there is room
gitdrop commit -m "Docs" --date 2026-12-27      # on the 27th, first free slot
gitdrop commit -m "Docs" --date 2026-12-27 --at 14:30
git add -p && gitdrop commit                    # editor, as with git
echo "Message from a script" | gitdrop commit -F -
```

**Edge cases**

| Situation | What happens |
|---|---|
| Today is full and there is no terminal | The default slot is used: the next day with room, on the hour. |
| The parent commit is scheduled for later | The new commit is dated just after it (`after the commit it builds on`), so the branch stays in order. |
| `--date` names a day that is full | Refused, never moved. |
| `--date` is today and today has room | Kept at the current time. |
| `--at` falls in a daylight-saving gap | Refused: the time does not exist in that zone. |
| Nothing is staged | Git's own `nothing to commit` and exit status. No slot is used. |
| A commit-msg or pre-commit hook rejects it | Git's message and exit status. The slot is released. |
| Run in a subdirectory with relative pathspecs | Paths resolve from where you are, as in Git. |
| A linked worktree (`git worktree add`) | Works. All worktrees share one queue and one limit. |
| The first commit of a new repository | Works and counts. |
| Concluding a merge after a conflict | Works; the merge commit does not count. |
| Concluding a revert after a conflict, or after `revert -n` | Works; the commit takes a slot like any other. |
| `-S` signing | The signature covers the final dates. Signing happens now, even for a commit scheduled for next week. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `commit --date=2026-01-01T09:00` (Git's own `--date`) | `--date takes a calendar date as YYYY-MM-DD, got "2026-01-01T09:00" (gitdrop sets the commit dates; Git's own --date is not supported)` | `--date 2026-01-01 --at 09:00` |
| `commit --at 09:30` alone | `--at needs --date (YYYY-MM-DD)` | Add `--date`. |
| `commit --date 2026-12-01` (a past day) | `requested time is in the past: 2026-12-01 is before today (UTC)` | A date from today on. |
| `commit --date D` with D full | `D is full: the daily limit of 20 commits is reached` | Another date, or `gitdrop force`. |
| `commit --amend --reset-author` | `--reset-author is not supported: gitdrop sets the author date itself` | `commit --amend --date YYYY-MM-DD [--at HH:MM]` moves a commit. |
| on a detached HEAD | `HEAD is detached, so the commit would not be on any branch's queue` | `git switch <branch>` first, or `gitdrop git commit`. |
| during a rebase (not `--amend`, `--fixup` or `--squash`) | `a rebase is in progress; only --amend, --fixup and --squash are scheduled during a rebase` | Finish with `gitdrop rebase --continue`, or commit with `gitdrop git commit`. |
| during a cherry-pick | `a cherry-pick is in progress` | `gitdrop cherry-pick --continue` |
| in a shallow clone | `this is a shallow clone, so today's commits cannot be counted reliably` | `git fetch --unshallow` |
| outside a repository | `not inside a Git repository` | `cd` into one, or `gitdrop -C <path> commit`. |
| in a bare repository | `a bare repository has no working tree` | Use a normal clone. |
| at the day prompt, end of input or `q` | `no answer: commit canceled` / `commit canceled` | Give `--date` to skip the prompt. |

**Checked by** `commit-basic`, `commit-all`, `commit-message-file`,
`commit-message-stdin`, `commit-pathspec`, `commit-include`, `commit-only`,
`commit-from-subdir`, `commit-global-C`, `commit-allow-empty`,
`commit-empty-message`, `commit-nothing-staged`, `commit-several-m`,
`commit-signoff`, `commit-trailer`, `commit-author`, `commit-cleanup-verbatim`,
`commit-dry-run`, `commit-dry-run-nothing`, `commit-editor`,
`commit-no-verify`, `commit-msg-hook`, `commit-quiet-verbose`,
`commit-in-linked-worktree`, `refuse-git-date`, `refuse-detached-commit`,
`refuse-commit-mid-rebase`, `refuse-commit-mid-cherry-pick`, `refuse-shallow`;
[commit_today.txtar](internal/cli/testdata/script/commit_today.txtar),
[commit_overflow.txtar](internal/cli/testdata/script/commit_overflow.txtar),
[commit_prompt.txtar](internal/cli/testdata/script/commit_prompt.txtar),
[commit_date.txtar](internal/cli/testdata/script/commit_date.txtar),
[commit_failures.txtar](internal/cli/testdata/script/commit_failures.txtar),
[commit_refusals.txtar](internal/cli/testdata/script/commit_refusals.txtar),
[timezone.txtar](internal/cli/testdata/script/timezone.txtar),
[repo_discovery.txtar](internal/cli/testdata/script/repo_discovery.txtar).

## `gitdrop commit --amend`

**Synopsis**

```sh
gitdrop commit --amend [--no-edit | -m MSG] [--date YYYY-MM-DD [--at HH:MM]]
```

**What gitdrop adds**

- The commit keeps its author date, so it stays on its day and the count does
  not change. The committer date becomes the later of the old one and now.
- With `--date`, the amend *moves* the commit: it counts on the new day.
- If the commit is already on its upstream, gitdrop warns first:
  `HEAD is already on origin/main; the amend rewrites a pushed commit, so push it with --force-with-lease`.

**Use it when** you fix the last commit's content or message, or want to move
it to another day.

**Examples**

```sh
gitdrop commit --amend --no-edit            # add staged changes, same day
gitdrop commit --amend -m "Better message"
gitdrop commit --amend --date 2026-12-28    # move it to the 28th
gitdrop commit --amend --only -m "Reword"   # message only, ignore the index
```

**Edge cases**

| Situation | What happens |
|---|---|
| Amending a pushed commit | Allowed, as in Git, after the warning. The next `gitdrop push` sees that the branch and its remote have diverged (see [push](#gitdrop-push)). |
| Amending a forced commit | Stays forced and never counts. |
| Amending during an interactive rebase stop (`edit`) | Allowed: `--amend` is scheduled during a rebase. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `--amend` with no commit yet | `there is no commit to amend yet` | Make the first commit. |
| `--amend --reset-author` | `--reset-author is not supported: gitdrop sets the author date itself` | `--amend --date ...` |

**Checked by** `amend-no-edit`, `amend-message`, `amend-pushed`, `amend-only`,
`refuse-reset-author`, `push-after-amend`;
[commit_amend.txtar](internal/cli/testdata/script/commit_amend.txtar).

## `--fixup` and `--squash`

**Synopsis**

```sh
gitdrop commit --fixup <commit>          # also --fixup=amend:<c>, --fixup=reword:<c>
gitdrop commit --squash <commit>
gitdrop rebase -i --autosquash <base>
```

**What gitdrop adds.** `fixup!`, `squash!` and `amend!` commits keep the real
time and never count. They are meant to disappear into their target. After
`rebase --autosquash` folds them in, the result keeps the target's scheduled
time.

**Use it when** you correct an earlier commit and plan to fold the fix in
before pushing.

**Examples**

```sh
gitdrop commit --fixup HEAD~2
gitdrop commit --fixup=reword:HEAD~1     # new message only
gitdrop rebase -i --autosquash origin/main
```

**Edge cases**

| Situation | What happens |
|---|---|
| A fixup is pushed without being folded in | It leaves like any commit. It still never counts. |
| `--fixup` during a rebase | Allowed. |

**Checked by** `fixup-autosquash`, `squash-autosquash`, `fixup-amend`,
`fixup-reword`; [commit_fixup_force.txtar](internal/cli/testdata/script/commit_fixup_force.txtar).

## `-C`, `-c` and `--reuse-message`

**What gitdrop adds.** The message (and author) come from the named commit,
as in Git. The *dates* come from the schedule, so the new commit counts like
any other.

```sh
gitdrop commit -C HEAD@{1}          # reuse a message as it is
gitdrop commit -c ORIG_HEAD         # reuse and edit it
```

**Checked by** `reuse-C`, `reuse-c`, `reuse-message-long`;
[commit_reuse.txtar](internal/cli/testdata/script/commit_reuse.txtar).

## `gitdrop force`

**Synopsis**

```sh
gitdrop force [--date YYYY-MM-DD [--at HH:MM]] [git commit options]
```

**What gitdrop adds.** Like `gitdrop commit`, but the daily limit is not
checked. The commit keeps the current time (or the `--date`/`--at` you give).
It is marked forced in the queue and never counts toward any day, even after
an amend or a rebase. It still waits in the queue until its time.

**Use it when** today is full and this one commit must carry today's date
anyway, such as an urgent fix.

**Examples**

```sh
gitdrop force -am "Hotfix: restore login"
gitdrop force -m "Release notes" --date 2026-12-31 --at 23:00
```

**When it does not work.** The same refusals as `gitdrop commit`, apart from
a full day.

**Checked by** [commit_fixup_force.txtar](internal/cli/testdata/script/commit_fixup_force.txtar).

## `gitdrop revert`

**Synopsis**

```sh
gitdrop revert [git revert options] <commit>...
gitdrop revert --continue | --skip | --abort | --quit
```

**What gitdrop adds**

- Each revert commit takes a slot from the schedule, like `gitdrop commit`.
  A full day moves it to the next day with room.
- Several commits are reverted one commit at a time, each in its own slot:
  named commits in the order you give them, a range newest first.
- `--continue` after a conflict takes a slot too. So does a `gitdrop commit`
  after a conflict or after `revert -n`.

**Use it when** you undo a commit by adding a new one.

**Examples**

```sh
gitdrop revert HEAD
gitdrop revert HEAD~3..HEAD             # three revert commits, three slots
gitdrop revert -n HEAD~1 HEAD~2         # stage both, then:
gitdrop commit -m "Undo the experiment"
gitdrop revert -m 1 <merge-commit>      # undo a merge, keeping parent 1
```

**Edge cases**

| Situation | What happens |
|---|---|
| A conflict in the middle of a range | It stops, as Git does, and says what is left: `stopped at abc1234; still to revert: def5678 ...`. Resolve, run `gitdrop revert --continue`, then `gitdrop revert <the rest>`. |
| `--edit` | Opens the editor, as in Git. |
| A merge commit without `-m` | Git's own error. |

**When it does not work**

| You ran | Message |
|---|---|
| `gitdrop revert` with no commit | `name the commits to revert` |
| a range with nothing in it | `there is nothing to revert in <range>` |

**Checked by** `revert-one`, `revert-range`, `revert-several`,
`revert-no-commit`, `revert-merge`, `revert-conflict-continue`,
`revert-conflict-abort`, `revert-edit`;
[revert.txtar](internal/cli/testdata/script/revert.txtar),
[commit_refusals.txtar](internal/cli/testdata/script/commit_refusals.txtar).

---

# Combining branches

## `gitdrop merge`

**Synopsis**

```sh
gitdrop merge [git merge options] <commit>...
gitdrop merge --continue | --abort | --quit
```

**What gitdrop adds.** The merge commit is dated now, or just after the later
of the two sides if either is scheduled for later. That keeps the branch in
order. Merge commits never count.

**Use it when** you bring a branch in. Every `git merge` form works:
fast-forward, `--no-ff`, `--ff-only`, `--squash`, `--no-commit`, octopus,
`-s ours`, `-X theirs`, `--log`, an annotated tag,
`--allow-unrelated-histories`.

**Examples**

```sh
gitdrop merge feature
gitdrop merge --no-ff feature -m "Merge feature"
gitdrop merge --squash feature && gitdrop commit -m "Feature, squashed"
gitdrop merge a b c                     # octopus
```

**Edge cases**

| Situation | What happens |
|---|---|
| Fast-forward | No new commit, so there is nothing to date. |
| `--squash` | No merge commit; the `gitdrop commit` after it is an ordinary commit and counts. |
| `--no-commit` | Finish with `gitdrop commit`; the merge commit does not count. |
| A conflict | Git stops as usual. Resolve, then `gitdrop commit` or `gitdrop merge --continue`. `--abort` works as in Git. |
| The merged branch has commits scheduled for later | The merge commit is dated after them, so it waits in the queue behind them. |

**Checked by** `merge-ff`, `merge-no-ff`, `merge-ff-only-diverged`,
`merge-squash`, `merge-no-commit`, `merge-conflict-abort`,
`merge-conflict-continue`, `merge-conflict-commit`, `merge-octopus`,
`merge-strategy-ours`, `merge-option-theirs`, `merge-up-to-date`,
`merge-unrelated`, `merge-log`, `merge-annotated-tag`;
[merge.txtar](internal/cli/testdata/script/merge.txtar),
[merge_conflict.txtar](internal/cli/testdata/script/merge_conflict.txtar).

## `gitdrop rebase`

**Synopsis**

```sh
gitdrop rebase [git rebase options] [<upstream> [<branch>]]
gitdrop rebase --continue | --skip | --abort | --quit | --edit-todo
```

**What gitdrop adds**

- gitdrop runs `git rebase --committer-date-is-author-date`. Every replayed
  commit keeps its scheduled time instead of taking "now", and still counts
  once.
- Queue entries follow their commits to the new IDs. The author, time and
  subject identify them.
- A rebase with nothing to do leaves the commits alone, as Git does. A plain
  `--committer-date-is-author-date` would rewrite every commit anyway.

**Use it when** you replay your commits onto a newer base, clean up history
with `-i`, or fold in fixups. Every form works: `--onto`, `-i` (drop, reword,
squash, edit), `-x`/`--exec`, `--root`, `-r`/`--rebase-merges`,
`--update-refs`, `--autostash`, `--autosquash`, and a bare `gitdrop rebase`
onto the upstream.

**Examples**

```sh
gitdrop rebase origin/main
gitdrop rebase -i HEAD~5
gitdrop rebase --onto main old-base feature
gitdrop rebase -x "go test ./..." origin/main
```

**Edge cases**

| Situation | What happens |
|---|---|
| Already up to date | `Current branch ... is up to date`; no commit changes. |
| A conflict | Git stops as usual. Resolve, `git add`, `gitdrop rebase --continue`. `--skip` and `--abort` work. |
| Splitting a commit at an `edit` stop | `gitdrop commit --amend` works. A new `gitdrop commit -m` is refused during a rebase. Use `gitdrop git commit` for the extra commits; they count but are not scheduled. |
| `-x` commands | They run as plain Git. A commit they make is not scheduled. |
| Rebasing commits that are already pushed | New IDs, as in Git. The next push sees the divergence. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `rebase --ignore-date` or `--reset-author-date` | `--ignore-date would date every replayed commit now, skipping the schedule` | Plain `gitdrop rebase` keeps the times. Move one commit with `gitdrop commit --amend --date`, or use `gitdrop git rebase --ignore-date`. |

**Checked by** `rebase-basic`, `rebase-onto`, `rebase-conflict-continue`,
`rebase-conflict-skip`, `rebase-conflict-abort`, `rebase-i-drop`,
`rebase-i-reword`, `rebase-i-squash`, `rebase-exec`, `rebase-exec-fails`,
`rebase-root`, `rebase-merges`, `rebase-update-refs`, `rebase-autostash`,
`rebase-upstream-default`, `rebase-up-to-date`, `refuse-rebase-ignore-date`,
`refuse-rebase-reset-author-date`;
[rebase.txtar](internal/cli/testdata/script/rebase.txtar).

## `gitdrop cherry-pick`

**Synopsis**

```sh
gitdrop cherry-pick [git cherry-pick options] <commit>...
gitdrop cherry-pick --continue | --skip | --abort | --quit
```

**What gitdrop adds.** A copy keeps the original's author date, so a commit
and its copy count once. Its committer date is no earlier than the branch
tip, so the branch stays in order.

**Use it when** you copy commits from another branch. `-x`, `-n`, `-m 1`,
`-s`, ranges, `--keep-redundant-commits` and the conflict flow all work.

**Examples**

```sh
gitdrop cherry-pick abc1234
gitdrop cherry-pick main~3..main
gitdrop cherry-pick -x abc1234         # record "(cherry picked from ...)"
gitdrop cherry-pick -n abc1234 && gitdrop commit -m "Picked, adjusted"
```

**Edge cases**

| Situation | What happens |
|---|---|
| A conflict | Resolve, `git add`, then `gitdrop cherry-pick --continue`. |
| `-n`, then `gitdrop commit` | The commit is a new commit of yours: scheduled and counted. |
| The change is already on the branch | Git's own message and exit status. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `gitdrop commit` while a cherry-pick is stopped | `a cherry-pick is in progress` | `gitdrop cherry-pick --continue` keeps the original's date. A `gitdrop commit` would overwrite it, so it is refused. |

**Checked by** `cherry-pick-one`, `cherry-pick-range`, `cherry-pick-x`,
`cherry-pick-no-commit`, `cherry-pick-merge`,
`cherry-pick-conflict-continue`, `cherry-pick-conflict-skip`,
`cherry-pick-conflict-abort`, `cherry-pick-already-applied`,
`cherry-pick-keep-redundant`, `cherry-pick-signoff`,
`refuse-commit-mid-cherry-pick`;
[cherry_pick.txtar](internal/cli/testdata/script/cherry_pick.txtar).

## `gitdrop pull`

**Synopsis**

```sh
gitdrop pull [git pull options] [<remote> [<branch>]]
```

**What gitdrop adds**

- When the pull makes a merge commit, it is dated no earlier than the branch
  tip, so local commits scheduled for later stay in order. It never counts.
- When the pull rebases (`--rebase`, `pull.rebase`, or `branch.<name>.rebase`),
  the replayed commits keep their author dates. The queue follows them.

**Use it when** you bring the remote's commits in. `--ff-only`,
`--no-rebase`, `--rebase`, `--autostash` and the config settings all work.

**Examples**

```sh
gitdrop pull                     # as configured
gitdrop pull --rebase
gitdrop pull --ff-only
```

**Edge cases**

| Situation | What happens |
|---|---|
| Diverged, with no `pull.rebase` setting | Git's own "need to specify how to reconcile" refusal and exit status. |
| `--ff-only` and diverged | Git's refusal. |
| A conflict | Resolve as in Git. Finish a merge with `gitdrop commit`, a rebase with `gitdrop rebase --continue`. |
| `pull.rebase=true` but `branch.main.rebase=false` | The branch setting wins, as in Git. |

**Checked by** `pull-fast-forward`, `pull-merge`, `pull-rebase`,
`pull-ff-only-diverged`, `pull-diverged-unconfigured`, `pull-up-to-date`,
`pull-conflict`, `pull-config-rebase`, `pull-autostash` (all also against
GitHub); [pull.txtar](internal/cli/testdata/script/pull.txtar).

---

# Sending commits

## `gitdrop push`

**Synopsis**

```sh
gitdrop push [<remote> [<branch>...]] [options]
gitdrop push --all | --all-due
gitdrop push [<remote>] <tag | refspec>... [git push options]
```

**What gitdrop adds**

- **Branch pushes go through the queue.** For each branch, gitdrop pushes the
  longest run of due commits from the oldest and holds back the rest. Nothing
  is rewritten: the remote just gets fewer commits.
  `main: pushed 2 commits to origin/main; 1 commit waits, next at 2026-12-24 00:00 UTC`.
- **Other pushes run as `git push`.** That means tags, `--tags`, `--delete`,
  `--mirror`, `--prune`, `--atomic` and `<src>:<dst>` refspecs. The guard
  checks every commit they would send and refuses the whole push if any is
  scheduled for later.
- **When the remote has commits you lack** (a teammate pushed, or you amended
  or rebased pushed commits), gitdrop asks at a terminal what to do. Without a
  terminal it refuses unless you pass one of these:

  | Option | Effect |
  |---|---|
  | `--rebase` | Put your commits on top of theirs, keeping your times. |
  | `--merge` | Merge theirs in; the merge commit waits for your newest commit. |
  | `--keep-remote` | Take theirs. Yours are saved under `refs/gitdrop/kept/`. |
  | `--force-with-lease` | Overwrite theirs, if the remote is still where you last saw it. |

  A push the remote rejects is followed by a fetch, so a change made there
  since your last fetch is handled the same way.
- **It goes where `git push` would go.** gitdrop follows
  `branch.<name>.pushRemote` and `remote.pushDefault` (the fork workflow:
  pull from upstream, push to your fork). It also follows `push.default`: a
  branch is not pushed into an upstream with another name. With
  `remote.<name>.push` refspecs set (Gerrit's `HEAD:refs/for/main`, say),
  the push runs as `git push` so Git applies them. The queue measures each
  branch against that same remote, so `gitdrop queue` shows `main ->
  fork/main` in a fork workflow.

**Use it when** you want your due commits on the remote. Run it whenever you
like: it never sends anything early. `--all-due` is for the catch-up timer or
a cron job.

**Examples**

```sh
gitdrop push                         # current branch, due commits only
gitdrop push -u origin feature       # new branch, set its upstream
gitdrop push origin main feature     # several branches, each from its queue
gitdrop push origin HEAD             # HEAD = the current branch
gitdrop push --all                   # every branch with outgoing commits
gitdrop push --follow-tags           # plus annotated tags on the commits sent
gitdrop push origin v1.0             # a tag (runs as git push, guarded)
gitdrop push --tags
gitdrop push origin --delete old-branch
gitdrop push origin main:refs/heads/staging
gitdrop push --force-with-lease      # after amending a pushed commit
gitdrop push --dry-run               # "would push ..."
```

**Edge cases**

| Situation | What happens |
|---|---|
| Nothing outgoing | `main: nothing to push` |
| Only commits scheduled for later | `main: nothing ready yet; 2 commits wait, next at ...`, exit 0. |
| A due commit behind a waiting one | It stays (`blocked`). A branch drains in order along its own first-parent history. |
| A new branch with no upstream | Pushed to `origin` under the same name. `-u` sets the upstream. |
| `--follow-tags` | Sends annotated tags only on the commits that leave now. A tag on a waiting commit stays. |
| A tag on a commit scheduled for later | The guard refuses the push: `refusing to push 1 commit scheduled for later`. |
| Pushing to a URL instead of a remote name | Works. The guard assumes the URL has none of your commits and checks them all. |
| `-o`/`--push-option`, `-q`, `-v`, `--force-if-includes` | Passed to `git push`. |
| `--all` with no remote named | Each branch goes to its own push remote. (Git would use the current branch's remote for all of them.) |
| Pushing to a fork (`remote.pushDefault`, `pushRemote`) | The branch goes to the fork under its own name, as with `git push`. A commit already on the fork is done. New commits upstream don't block a push that fast-forwards the fork, and upstream commits the fork lacks go along. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `push --force` | `plain --force is refused: it can overwrite work on the remote` | `--force-with-lease`, or `gitdrop git push --force`. |
| `push origin +main` | `refspec "+main" forces the push, like --force: it can overwrite work on the remote` | `--force-with-lease`. |
| a diverged branch, no terminal | `main: origin/main has commits that main does not; nothing pushed` | Add `--rebase`, `--merge`, `--keep-remote` or `--force-with-lease`. |
| a branch whose upstream has another name | `feature: its upstream is origin/main, a branch with another name; nothing pushed` | `git branch --unset-upstream feature`, then `gitdrop push -u`; or `git config push.default upstream`. |
| a tag, refspec or `--tags` without the guard (the hook is missing, not executable, or not gitdrop's) | `this push runs as git push, and the pre-push guard that checks its dates is not installed` | `gitdrop setup`, or `gitdrop git push ...`. |
| `--no-verify` with a tag or refspec | `--no-verify would skip the pre-push guard that checks this push's dates` | `gitdrop git push --no-verify ...` |
| `--rebase`/`--merge`/`--keep-remote` with a tag or refspec | `--rebase, --merge and --keep-remote work on branch pushes, not on tags or refspecs` | Push the branch and the tag separately. |
| `--all` with a branch name, a tag or `--tags` | `--all pushes every branch through the queue; push tags and other refs separately` | Two pushes. |
| on a detached HEAD, no branch named | `HEAD is detached, so there is no branch to push` | `gitdrop push origin <branch>`. |
| a branch with no remote | `branch main has no remote to push to` | `git remote add origin <url>`. |
| a push remote that does not exist | `main pushes to remote "nosuch", which does not exist` | Fix `branch.main.pushRemote` or `remote.pushDefault`. |
| a branch with no commits yet | `main has no commits yet, so there is nothing to push` | Commit first. |

**Plain `git push`.** The guard runs `gitdrop __pre-push` and refuses a push
that would send a commit dated later than now. It lists the commits and the
earliest time one is due. `git push --no-verify` skips it.

**Checked by** `push-simple`, `push-up-to-date`, `push-new-branch`,
`push-after-amend`, `push-rejected-teammate`, `push-dry-run`, `push-all`,
`push-explicit-branch`, `push-refspec`, `push-tag`, `push-tags-flag`,
`push-delete`, `push-head`, `push-two-branches`, `push-follow-tags`,
`push-push-default`, `push-branch-push-remote`, `push-fork-upstream-moved`,
`push-remote-push-refspec`,
`plain-push-through-hook`, `refuse-push-force`, `refuse-push-plus-refspec`,
`refuse-push-upstream-name` (all also against GitHub);
[push_fifo.txtar](internal/cli/testdata/script/push_fifo.txtar),
[push_fork.txtar](internal/cli/testdata/script/push_fork.txtar),
[push_options.txtar](internal/cli/testdata/script/push_options.txtar),
[push_passthrough.txtar](internal/cli/testdata/script/push_passthrough.txtar),
[push_queue_forms.txtar](internal/cli/testdata/script/push_queue_forms.txtar),
[push_upstream_name.txtar](internal/cli/testdata/script/push_upstream_name.txtar),
[diverge.txtar](internal/cli/testdata/script/diverge.txtar),
[prepush_hook.txtar](internal/cli/testdata/script/prepush_hook.txtar),
[prepush_edge.txtar](internal/cli/testdata/script/prepush_edge.txtar).

## `fetch`, `clone` and `remote`

These go to Git unchanged. `fetch` and `remote` change nothing gitdrop
keeps: the queue recomputes what is outgoing the next time it is read. A clone
made with `gitdrop clone` is a plain clone. Run `gitdrop setup` in it to
install the guard (gitdrop registers it on first use anyway).

**Checked by** `fetch`, `fetch-prune`, `clone`, `remote-and-ls-remote` (all
also against GitHub).

---

# Local pull requests

## `gitdrop pr`

**Synopsis**

```sh
gitdrop pr create [--head <branch>] [--base <branch>] [-t TITLE] [-m BODY]
gitdrop pr list [--state open|merged|closed|all]
gitdrop pr view <n>
gitdrop pr diff <n> [git diff options]
gitdrop pr edit <n> [-t TITLE] [-m BODY] [--base <branch>]
gitdrop pr comment <n> -m TEXT
gitdrop pr checkout <n>
gitdrop pr merge <n> [--merge | --squash | --rebase] [-m MSG] [-d]
gitdrop pr close <n> | gitdrop pr reopen <n>
```

**What it is.** Pull requests kept on this machine, in gitdrop's state.
Nothing is uploaded. A push does not create or update a pull request on
GitHub or any other host.

**How merging works.** `pr merge` works like a hosting service's merge
button. The result is computed in Git's object store without checking
anything out, and the base branch moves to it. If the base is checked out,
here or in a linked worktree, it is fast-forwarded in place.

| Method | Result | Counts? |
|---|---|---|
| `--merge` (default) | A merge commit | Never |
| `--squash` | One commit with all the changes | Takes a slot from the schedule |
| `--rebase` | The commits replayed onto the base, keeping their times | As before (each counts once) |

**Use it when** you want a review step (commits, diff, comments) before a
branch lands, even working alone.

**Examples**

```sh
gitdrop switch -c feature && gitdrop commit -am "Add search"
gitdrop pr create -t "Search" -m "Adds the search box"
gitdrop pr view 1
gitdrop pr diff 1 --stat
gitdrop pr comment 1 -m "Rename the flag"
gitdrop pr merge 1 --squash -d      # squash, then delete the branch
```

**Edge cases**

| Situation | What happens |
|---|---|
| `--base` not given | The main branch. If gitdrop cannot tell which one that is, it asks you to name it. |
| `--title` not given | The only commit's subject, or else the branch name. |
| The base is checked out with local changes that conflict | Refused: `cannot update main in <path>: ...`; nothing changes. |
| `pr diff` | `git diff base...head`: what the branch adds since it forked. |
| A merged pull request | `pr view` and `pr diff` still show what was merged. |

**When it does not work**

| You ran | Message |
|---|---|
| `pr create` on the base branch itself | `a pull request needs two different branches` |
| `pr create` with nothing new on the branch | `feature has no commits that main does not already have` |
| `pr create` twice for the same branches | `pull request #1 already proposes feature -> main` |
| `pr create` on a detached HEAD | `HEAD is detached; name the branch to propose with --head` |
| `pr merge` with conflicts | `feature conflicts with main in: a.txt, b.txt` (nothing changes) |
| `pr merge --rebase` of a branch with a merge commit | `pull request #1 contains a merge commit (abc1234); use --merge or --squash` |
| `pr merge` of a closed or merged one | `pull request #1 is merged, not open` |
| `pr reopen` of an open one | `pull request #1 is open, not closed` |
| a number that does not exist | `there is no pull request #7` |
| `pr comment` without `-m` | `give the comment with -m` |
| the branch was deleted | `branch feature no longer exists` |

**Checked by** [pr_lifecycle.txtar](internal/cli/testdata/script/pr_lifecycle.txtar),
[pr_merge.txtar](internal/cli/testdata/script/pr_merge.txtar),
[pr_squash.txtar](internal/cli/testdata/script/pr_squash.txtar),
[pr_rebase.txtar](internal/cli/testdata/script/pr_rebase.txtar),
[pr_conflict.txtar](internal/cli/testdata/script/pr_conflict.txtar),
[pr_worktree.txtar](internal/cli/testdata/script/pr_worktree.txtar).
These have no Git counterpart to compare with.

---

# The schedule

## `gitdrop queue`

**Synopsis**

```sh
gitdrop queue [--all] [--json] [--explain [YYYY-MM-DD]]
```

Shows each branch's queue: the local commits not yet on the remote, oldest
first, with the time each may leave and its state (`ready`, `waiting`,
`blocked`). The header shows today's count against the limit.

| Option | Effect |
|---|---|
| `--all` | Also list branches with nothing outgoing. |
| `--json` | The same as JSON, for editors and scripts. |
| `--explain [DATE]` | How a day (today by default) was counted: every commit on it, and why it counts or not. |

**Use it when** you want to know what the next push will send, or why a day
is full. Check it after rewriting history (rebase, reset, amend).

**When it does not work:** `a DATE goes with --explain`;
`not a date (YYYY-MM-DD): "..."`.

**Checked by** [queue_json.txtar](internal/cli/testdata/script/queue_json.txtar),
[queue_explain.txtar](internal/cli/testdata/script/queue_explain.txtar),
[push_fifo.txtar](internal/cli/testdata/script/push_fifo.txtar).

## `gitdrop plan`

```sh
gitdrop plan [N]        # N from 1 to 1000, default 5
```

Shows the times the next N commits made with `gitdrop commit` on this branch
would get. Nothing changes. Use it before a burst of commits to see where
they will land. A bad N gives `N must be a number from 1 to 1000, got "..."`.

## `gitdrop limit`

**Synopsis**

```sh
gitdrop limit                    # show
gitdrop limit N                  # this repository
gitdrop limit --global N         # default for repositories without their own
gitdrop limit --unset            # back to the default
gitdrop limit --timezone ZONE    # e.g. Asia/Kolkata, UTC (every repository)
```

**What it does.** Every repository starts at the global default (20). The
time zone applies to every repository. Changing it never moves commits
already made: each keeps the date its own timestamp shows.

**Edge cases.** Lowering the limit below today's count does not undo
anything. New commits go to the next day with room. Daylight-saving days are
handled: overflow slots skip the hour the clocks jump over, and a time that
happens twice takes the earlier one.

**When it does not work**

| You ran | Message |
|---|---|
| `limit 0` or `limit abc` | `the limit must be a positive whole number, got "0"` |
| `limit --timezone X` with a number | `--timezone cannot be combined with a limit, --global or --unset` |
| `limit --unset 5` | `--unset takes no number and cannot be combined with --global` |
| `limit --timezone Mars/Olympus` | `timezone "Mars/Olympus" is not a known IANA time zone (like "Asia/Kolkata" or "UTC")` |

**Checked by** [limit.txtar](internal/cli/testdata/script/limit.txtar),
[timezone.txtar](internal/cli/testdata/script/timezone.txtar).

---

# Setting up

## `gitdrop setup`

**Synopsis**

```sh
gitdrop setup [--no-hook] [--force-hooks]          # in a repository
gitdrop setup --global [--timer | --no-timer]      # anywhere
```

**What it does**

- In a repository: registers it and installs the pre-push guard. gitdrop
  registers a repository on first use anyway. The hook is what makes plain
  `git push`, and gitdrop's own tag and refspec pushes, safe.
- `--global`: sets up gitdrop's config and state. It also offers the
  catch-up timer, a systemd user timer that runs `gitdrop push --all-due`
  every hour and once after the machine was off. `--timer` installs it
  without asking; `--no-timer` does not ask.

**Edge cases**

| Situation | What happens |
|---|---|
| A pre-push hook gitdrop did not write | Never replaced. Add `gitdrop __pre-push "$@" \|\| exit 1` to it yourself, or use `--no-hook`. |
| gitdrop's hook was edited | Refused unless `--force-hooks`, which keeps your version as a backup. |
| `core.hooksPath` is set | The hook goes where Git looks for hooks. |
| No systemd (macOS, Windows, containers) | No timer. Run `gitdrop push --all-due` from cron or by hand. |

**When it does not work**

| You ran | Message |
|---|---|
| a foreign hook exists | `a pre-push hook already exists at <path> and gitdrop did not write it` |
| gitdrop's hook was changed | `the pre-push hook at <path> was changed since gitdrop wrote it` |
| `--global --no-hook` | `--no-hook is about a repository; --global sets up gitdrop itself` |
| `--timer --no-timer` | `choose one of --timer and --no-timer` |

**Checked by** [setup_uninstall.txtar](internal/cli/testdata/script/setup_uninstall.txtar),
[timer.txtar](internal/cli/testdata/script/timer.txtar).

## `gitdrop doctor`

Checks the setup and prints one line per check (`ok`, a warning, or a
failure with the fix). It looks at:

- gitdrop's config and state;
- whether the state directory can be read by other users;
- the catch-up timer;
- `GITDROP_NOW` (a fixed clock, for tests only);
- the repository's registration and limit;
- the pre-push hook: missing, not gitdrop's, edited, or not executable;
- commits kept by `push --keep-remote`, with the commands to restore or drop
  them.

Run it when something looks wrong. The steps that follow are in
[REFERENCE.md](REFERENCE.md#when-something-looks-wrong).

## `gitdrop uninstall`

**Synopsis**

```sh
gitdrop uninstall [--force-hooks] [--purge [--yes]]    # in a repository
gitdrop uninstall --global                             # the timer
```

**What it does.** Removes gitdrop's pre-push hook (only if gitdrop wrote it)
and unregisters the repository. The queue history and local pull requests
are kept unless you add `--purge`, which asks first (`--yes` skips the
question). Commits are never touched: scheduled commits keep their dates.
`--global` removes the catch-up timer and keeps everything else.

**Edge cases.** If gitdrop's hook was edited since gitdrop wrote it,
uninstall leaves it in place and says so (`Left pre-push hook ... alone: it
was changed since gitdrop wrote it`); `--force-hooks` removes it anyway. A
hook gitdrop did not write is never touched.

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `--purge` with no terminal and no `--yes` | `--purge deletes this repository's queue, local pull requests and settings (...)` | Add `--yes`. |
| `--global --purge` | `--purge is about a repository; --global removes the catch-up timer` | Two commands. |

**Checked by** [setup_uninstall.txtar](internal/cli/testdata/script/setup_uninstall.txtar).

---

# Everything else: commands passed to Git

Any command gitdrop does not handle runs as `git` with the same arguments,
input, output and exit status. gitdrop adds no output of its own. These were
compared with plain Git, output and exit code included:

| Group | Commands | Notes |
|---|---|---|
| Looking around | `status`, `log`, `diff`, `show`, `blame`, `grep`, `describe`, `shortlog` | Identical output. |
| Branches and tags | `branch`, `switch`, `checkout`, `tag` | Deleting a branch drops its queue entries. |
| Working tree | `add`, `restore`, `reset`, `mv`, `rm`, `clean`, `stash`, `sparse-checkout` | `reset` can drop commits: those that leave every branch and remote stop counting, and their queue entries are marked dropped. A stash is on no branch, so it never counts or leaves. |
| Patches | `format-patch`, `am`, `apply` | `am` keeps each patch's author date. `am --ignore-date` dates commits now: they count but are not scheduled. |
| Worktrees | `worktree` | Linked worktrees share one queue and one limit. |
| Other | `bisect`, `notes`, `archive`, `config`, `init`, `fsck`, `gc`, `ls-remote` | No effect on gitdrop. |
| Unknown commands | `gitdrop nosuch` | Git's own `'nosuch' is not a git command` and exit status. |

**The one thing to know: plain commits are counted, not scheduled.** A commit
made with plain Git counts on its day, but nothing stops it from taking the
day over the limit. That includes `gitdrop git commit`, an IDE's commit
button, `am --ignore-date`, `commit-tree` and `rebase -x` commands. The guard
still holds it back if it is dated in the future.

**Checked by** `status`, `log`, `diff`, `show`, `branch`, `switch-checkout`,
`tag`, `stash`, `reset`, `restore`, `mv-rm`, `clean`, `notes`, `worktree`,
`bisect`, `blame-grep-describe`, `archive`, `format-patch-am`, `apply`,
`config-alias`, `unknown-command`, `stdin`, `exit-codes`, `init`, `fsck-gc`,
`sparse-checkout`; [passthrough.txtar](internal/cli/testdata/script/passthrough.txtar).

---

# Global options, aliases and help

**Global options before a pass-through command** work as in Git: `-C <path>`,
`-c key=value`, `--git-dir`, `--work-tree`, `--no-pager`, `-P`.

**Before one of gitdrop's own commands**, only `-C <path>` works. Several
`-C` options build on each other, as in Git. Other global options would have
to reach every Git command gitdrop runs, so they are refused:
`gitdrop commit accepts only -C <path> before it, not -c user.name=x`. Use
`git config` for settings instead.

```sh
gitdrop -C ~/src/app commit -m "From anywhere"    # works
gitdrop -C ~/src/app status                        # works (Git)
gitdrop -c user.name=x commit -m "..."             # refused
```

**Aliases.** A Git alias for a command gitdrop handles is refused, because
running it as plain Git would skip gitdrop:
`"ci" is a Git alias for "commit", which gitdrop handles itself; running it as plain Git would skip gitdrop`.
Run `gitdrop commit`, or `gitdrop git ci` for plain Git. Aliases for other
commands, and shell aliases (`!...`), work. `help.autocorrect` cannot turn a
typo into a plain `git commit`: gitdrop asks Git for suggestions only.

**`gitdrop git <args>`** always runs plain Git, even `gitdrop git commit` or
`gitdrop git push --force`. It is the escape hatch for anything gitdrop
refuses.

**Help.** `gitdrop --help` and `gitdrop <its own command> --help` show
gitdrop's help. For `merge`, `rebase`, `cherry-pick`, `revert` and `pull`,
`-h` shows gitdrop's page too. Git's option list is `gitdrop git merge -h`.
`gitdrop help log` and `gitdrop status -h` go to Git.

**Checked by** `global-C`, `global-c`, `global-no-pager`, `global-git-dir`,
`commit-global-C`, `help-of-pass-through`, `config-alias`,
`refuse-commit-alias`; [passthrough.txtar](internal/cli/testdata/script/passthrough.txtar).

---

# Exit codes and environment

| Exit status | Meaning |
|---|---|
| `0` | Success. Also `push` when nothing is ready yet. |
| `1` | A refusal or failure of one of gitdrop's own commands (safety, unsupported state, Git failure, not in a repository). |
| `2` | A malformed command line for one of gitdrop's own commands (unknown flag, bad `--date`). |
| Git's status | Pass-through commands and the wrapped Git commands (`merge`, `rebase`, `cherry-pick`, `revert`, `pull`, a push run as `git push`) return Git's own exit status, `128` included. |

| Variable | Effect |
|---|---|
| `GITDROP_CONFIG`, `GITDROP_STATE` | Use these directories for config and state (isolated setups, tests). |
| `XDG_CONFIG_HOME`, `XDG_STATE_HOME` | The usual defaults for those directories. |
| `GITDROP_NOW` | Fix gitdrop's clock (tests only; `doctor` warns). |
| `GIT_TERMINAL_PROMPT=0` | Set by the timer, so a push never waits for a password. |

---

# Deliberate differences from Git

Each is refused on purpose and comes with a hint and a way out
(`gitdrop git ...` runs plain Git):

| Git accepts | gitdrop | Why |
|---|---|---|
| `commit --date=<any date>` | Takes `--date YYYY-MM-DD [--at HH:MM]` only | gitdrop sets the dates. |
| `commit --amend --reset-author` | Refused | It would re-date the commit outside the schedule. |
| `rebase --ignore-date`, `--reset-author-date` | Refused | They would date every replayed commit now, making queued commits due at once. |
| `commit` on a detached HEAD | Refused | The commit would be on no branch's queue. |
| `commit` in the middle of a rebase (not amend/fixup/squash) | Refused | Use `rebase --continue`. |
| `commit` while a cherry-pick is stopped | Refused | It would lose the original's date. |
| `commit` in a shallow clone | Refused | The day's count would be incomplete. |
| `push --force`, `push <remote> +<ref>` | Refused | They can overwrite the remote's work. Use `--force-with-lease`. |
| tag and refspec pushes without the guard, or with `--no-verify` | Refused | Nothing would check their dates. |
| an alias for `commit`, `push`, ... | Refused | It would run plain Git and skip gitdrop. |
| `-c`, `--git-dir`, ... before gitdrop's own commands | Refused (`-C` works) | They would not reach the Git commands gitdrop runs. |

Differences in output, not in result:

- `push` prints its own summary per branch instead of Git's ref table.
- A wrapped command that needs `-h` shows gitdrop's help, not Git's option list.

---

# How this guide was checked

**Plain Git as the judge.** `TestGitCompat`
([compat_test.go](internal/cli/compat_test.go)) runs 161 scenarios. Each
runs twice, in identical repositories with identical inputs: once as `git`,
once as `gitdrop`. It then compares:

- each step's success or failure, plus the exact output and exit code where
  the scenario asks for it;
- the final repository: branches, tags, HEAD, upstream state
  (ahead/behind), index, status, working tree, a merge, rebase, cherry-pick
  or revert in progress, the stash, and the remote's refs.

Commits are compared by content: tree, message, author, committer and
parents. The dates gitdrop sets are therefore not counted as differences. A
copy that differs only in its dates is reported, and that is how the rebase
bug below was found. The 12 refusal scenarios check that gitdrop refuses
cleanly: the expected message, and nothing changed.

**Against GitHub.** The 37 scenarios that push, pull or fetch also ran
against a real GitHub repository on a test account. They used per-run ref
names, ran in parallel, and the run deleted its refs afterwards. All 37
passed.

**Bugs this found and fixed** (each with a test that failed first):

1. Pushing a tag, `--tags`, `--delete` or a refspec failed with
   `no local branch`. These now run as `git push` behind the guard.
2. `remote.pushDefault` and `branch.<name>.pushRemote` were ignored. In a
   fork workflow, `gitdrop push` went to the upstream instead of the fork.
   `remote.<name>.push` refspecs were ignored too.
3. An up-to-date `gitdrop rebase` rewrote every commit to stamp its date.
   The branch then fell out of step with its remote and needed a force push.
4. Committing after a conflicted `revert` or after `revert -n` was refused
   as "a cherry-pick in progress".
5. `rebase --ignore-date` slipped past the schedule. It is now refused like
   `commit --reset-author`.
6. Outside a repository, every command printed its whole usage text.
7. `-C <path>` before gitdrop's own commands was refused.

**Run it yourself**

```sh
go test ./internal/cli -run TestGitCompat                  # local, about 10 s
GITDROP_COMPAT_REPORT=/tmp/diff.txt go test ./internal/cli -run TestGitCompat
# Against a real remote (needs push access; refs are cleaned up):
GITDROP_COMPAT_REMOTE=https://github.com/<you>/<scratch-repo> \
  go test ./internal/cli -run TestGitCompat
```

The script tests (`go test ./internal/cli -run TestScripts`) cover what has
no Git counterpart: the schedule, the queue, the prompt, the guard, pull
requests, setup and the timer. [TESTING.md](TESTING.md) describes the
random-history and concurrency tests.
