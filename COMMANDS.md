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
6. Sending commits: [push](#gitdrop-push) · [fetch, clone, remote](#fetch-clone-and-remote) · [pull requests on GitHub](#working-with-pull-requests-on-github)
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
  Without a terminal (a script, an IDE) it takes that default. `y` or
  `yes` accepts it too. If the answer is refused (the day is full, or another
  worktree's commit took that time meanwhile), the prompt offers a slot that
  is free now.
- `--date` picks the day; `--at` adds an exact time on it, both in gitdrop's
  zone. A time another commit of the repository already has is refused
  (`requested time is taken by another commit`): that second is how gitdrop
  finds a commit again.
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
| At 23:59:59 with that second taken | The next free second would be tomorrow, so the commit goes to the next day with room; with `--date <today>` and no `--at` it is refused (`no free time slot on that day`). |
| `--at` falls in a daylight-saving gap | Refused: the time does not exist in that zone. |
| Nothing is staged | Git's own `nothing to commit` and exit status. No slot is used. |
| A commit-msg or pre-commit hook rejects it | Git's message and exit status. The slot is released. |
| Git is interrupted after writing the commit (Ctrl-C, a closed pipe) | The commit keeps its reserved slot and queue entry. Git's exit status is returned. |
| Another command commits (gitdrop or plain Git) while this one waits in its editor, and this message is then left empty | Git aborts. This command releases its slot and the other commit keeps its own entry: gitdrop takes a commit as this command's only if it carries the author time reserved for it. The same holds for `--amend`. |
| Two worktrees at the date prompt accept the same offer | The first gets it. The second is told the time is taken and offered a slot that is free now. |
| Run in a subdirectory with relative pathspecs | Paths resolve from where you are, as in Git. |
| A linked worktree (`git worktree add`) | Works. All worktrees share one queue and one limit. |
| The first commit of a new repository | Works and counts. |
| Concluding a merge after a conflict | Works; the merge commit does not count. |
| Concluding a revert after a conflict, or after `revert -n` | Works; the commit takes a slot like any other. |
| `-S` signing | The signature covers the final dates. Signing happens now, even for a commit scheduled for next week. |
| A `.mailmap` maps your own address to another | Your commits still count: your address is mapped the same way before the comparison. |
| `--dry-run --no-dry-run`, `--short --no-short` | As in Git, the last one wins and the commit is made, scheduled as usual. A status format (`--short`, `--porcelain`, `--long`, or `-z`, which means `--porcelain`) still means a dry run after `--no-dry-run`. |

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
| `commit --date D --at T` when another commit has that time | `requested time is taken by another commit: D T UTC` | Another time, or `--date D` alone for the next free slot. |
| `commit --date` or `--at` while concluding a merge | `--date and --at do not apply when concluding a merge: a merge commit never counts, and it is dated after both sides` | `gitdrop commit` (or `--no-edit` to keep Git's message). |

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
[commit_mailmap.txtar](internal/cli/testdata/script/commit_mailmap.txtar),
[commit_prompt.txtar](internal/cli/testdata/script/commit_prompt.txtar),
[commit_date.txtar](internal/cli/testdata/script/commit_date.txtar),
[commit_failures.txtar](internal/cli/testdata/script/commit_failures.txtar),
[commit_killed.txtar](internal/cli/testdata/script/commit_killed.txtar),
[crash_recovery.txtar](internal/cli/testdata/script/crash_recovery.txtar),
[commit_refusals.txtar](internal/cli/testdata/script/commit_refusals.txtar),
[timezone.txtar](internal/cli/testdata/script/timezone.txtar),
[repo_discovery.txtar](internal/cli/testdata/script/repo_discovery.txtar),
[commit_race.txtar](internal/cli/testdata/script/commit_race.txtar),
[commit_prompt_answers.txtar](internal/cli/testdata/script/commit_prompt_answers.txtar),
[commit_prompt_race.txtar](internal/cli/testdata/script/commit_prompt_race.txtar),
[commit_at_taken.txtar](internal/cli/testdata/script/commit_at_taken.txtar),
[merge_conclude_date.txtar](internal/cli/testdata/script/merge_conclude_date.txtar).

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
| Amending a forced commit | Stays forced and never counts, also when moved with `--date`, which then works on a full day. |
| `--amend --date` on a fixup (`fixup!`, `squash!`, `amend!`) | Stays a fixup: no slot, so a full day does not refuse it. |
| `--amend --date` on a merge commit | Refused: `--date and --at do not apply to a merge commit`. A merge never counts and is dated after both sides. |
| `--amend --date` on another author's commit | Moved; the queued line says `another author: does not count`, as `queue --explain` does. |
| Amending during an interactive rebase stop (`edit`) | Allowed: `--amend` is scheduled during a rebase. |
| `--amend --author "Someone Else <...>"` | The entry follows the amended commit. It stops counting toward your limit, since it is no longer yours (the message still says the count is unchanged). |
| `--amend --date D --at T` with the time the commit already has | Allowed: the time is taken by this very commit, not another. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `--amend` with no commit yet | `there is no commit to amend yet` | Make the first commit. |
| `--amend --reset-author` | `--reset-author is not supported: gitdrop sets the author date itself` | `--amend --date ...` |

**Checked by** `amend-no-edit`, `amend-message`, `amend-pushed`, `amend-only`,
`refuse-reset-author`, `push-after-amend`;
[commit_amend.txtar](internal/cli/testdata/script/commit_amend.txtar),
[commit_amend_author.txtar](internal/cli/testdata/script/commit_amend_author.txtar),
[commit_at_taken_self.txtar](internal/cli/testdata/script/commit_at_taken_self.txtar),
[commit_amend_date_kinds.txtar](internal/cli/testdata/script/commit_amend_date_kinds.txtar),
[commit_queued_line.txtar](internal/cli/testdata/script/commit_queued_line.txtar).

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
gitdrop commit --fixup=reword:HEAD~1     # new message only (nothing staged needed)
gitdrop rebase -i --autosquash origin/main
```

**Edge cases**

| Situation | What happens |
|---|---|
| A fixup is pushed without being folded in | It leaves like any commit. It still never counts. |
| `--fixup` during a rebase | Allowed. |
| Its subject is edited into a normal one (in the editor, or by a later `--amend`) | It is recorded as forced: still not counted, since it took no slot. |
| `--fixup=reword:<c>` with nothing staged | Works: Git opens the editor for the new message, and the commit is scheduled like any fixup. |
| A plain `--fixup` with nothing staged | Git's own `nothing to commit`. No slot is held. |

**Checked by** `fixup-autosquash`, `squash-autosquash`, `fixup-amend`,
`fixup-reword`, `fixup-autosquash-push`, `squash-reset-soft-push`,
`squash-pushed-then-lease` (the last three also against GitHub);
[commit_fixup_force.txtar](internal/cli/testdata/script/commit_fixup_force.txtar),
[commit_fixup_reworded.txtar](internal/cli/testdata/script/commit_fixup_reworded.txtar),
[commit_fixup_amend_reword.txtar](internal/cli/testdata/script/commit_fixup_amend_reword.txtar).

## `-C`, `-c` and `--reuse-message`

**What gitdrop adds.** The message (and author) come from the named commit,
as in Git. The *dates* come from the schedule, so the new commit counts like
any other. With `--amend`, the amended commit keeps its own date, not the
named commit's. `--no-date` only takes back an earlier `--date`; it never
lets the named commit's date through.

```sh
gitdrop commit -C HEAD@{1}          # reuse a message as it is
gitdrop commit -c ORIG_HEAD         # reuse and edit it
gitdrop commit --amend -C HEAD~3    # another message; the date stays
```

**Checked by** `reuse-C`, `reuse-c`, `reuse-message-long`;
[commit_reuse.txtar](internal/cli/testdata/script/commit_reuse.txtar),
[commit_reuse_date.txtar](internal/cli/testdata/script/commit_reuse_date.txtar).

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
| `-s` (`--signoff`) before the commits | Adds the sign-off; each commit still gets its own slot. |
| An option with a value (`-X ours`, `-m 1`, or a cluster like `-sX ours`) | Read as Git reads it, so the value is never taken for a commit to revert. |
| No commit named, or an abbreviated option (`--cont`) | Goes to Git unchanged: Git's usage and exit status 129. Git takes no abbreviated long options for `revert`. No slot is used. |
| `revert -` (the branch checked out before) | Scheduled like any revert. |
| On a detached HEAD, or in a shallow clone | Refused, as `gitdrop commit` refuses: `HEAD is detached ...`, `this is a shallow clone ...`. `--no-commit` still works. |

**When it does not work**

| You ran | Message |
|---|---|
| a range with nothing in it | `there is nothing to revert in <range>` |

**Checked by** `revert-one`, `revert-range`, `revert-several`,
`revert-no-commit`, `revert-merge`, `revert-conflict-continue`,
`revert-conflict-abort`, `revert-edit`, `revert-no-commits`;
[revert.txtar](internal/cli/testdata/script/revert.txtar),
[revert_abbrev.txtar](internal/cli/testdata/script/revert_abbrev.txtar),
[revert_signoff.txtar](internal/cli/testdata/script/revert_signoff.txtar),
[revert_refusals.txtar](internal/cli/testdata/script/revert_refusals.txtar),
[revert_dash.txtar](internal/cli/testdata/script/revert_dash.txtar),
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
| Options with values (`-m <msg>`, `-qm msg`, `-X theirs`, `--mess=...`) and abbreviations (`--cont`) | Read as Git reads them, so a message is never taken for a branch to merge, `-m -` included. |
| Concluding a conflicted merge with `gitdrop commit --date` | Refused: a merge commit never counts and is dated after both sides. Leave `--date` out. |
| Another worktree commits while the merge waits in its editor (`--edit`) | That commit keeps its own label in `gitdrop queue`; only the merge commit is labelled `gitdrop merge`. |

**Checked by** `merge-ff`, `merge-no-ff`, `merge-ff-only-diverged`,
`merge-squash`, `merge-no-commit`, `merge-conflict-abort`,
`merge-conflict-continue`, `merge-conflict-commit`, `merge-octopus`,
`merge-strategy-ours`, `merge-option-theirs`, `merge-up-to-date`,
`merge-unrelated`, `merge-log`, `merge-annotated-tag`, `squash-merge-push`
(also against GitHub);
[merge.txtar](internal/cli/testdata/script/merge.txtar),
[merge_conflict.txtar](internal/cli/testdata/script/merge_conflict.txtar),
[merge_floor.txtar](internal/cli/testdata/script/merge_floor.txtar),
[merge_abbrev.txtar](internal/cli/testdata/script/merge_abbrev.txtar),
[merge_conclude_date.txtar](internal/cli/testdata/script/merge_conclude_date.txtar),
[merge_dash_value.txtar](internal/cli/testdata/script/merge_dash_value.txtar),
[recorded_other_commits.txtar](internal/cli/testdata/script/recorded_other_commits.txtar).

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
  `--committer-date-is-author-date` would rewrite every commit anyway. Only
  a rebase with no options beyond `-q`, `-v`, `-n`, `--stat`, `-m`,
  `--apply`, `--[no-]verify` and `--[no-]autostash` can count as nothing to
  do; with any other option gitdrop lets Git decide, and keeps the times.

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
| `--no-committer-date-is-author-date` | Overrides gitdrop's flag, as it would in Git: replayed commits get now as their committer date. Each keeps its author date, so a commit scheduled for later is still held by the queue and the guard. |
| Abbreviated options (`--cont`, `--ign...`) | Read as Git reads them: `--cont` continues and `--ignore-d` is refused like `--ignore-date`. The same goes for `merge --cont`, `revert -sn` (`-s -n`) and `pull --no-reb` or `-qr`. Git refuses abbreviated long options for `revert` and `cherry-pick` (`revert --cont` prints Git's usage), so they fail under gitdrop too. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `rebase --ignore-date` or `--reset-author-date`, or an abbreviation (`--ignore-d`) | `--ignore-date would date every replayed commit now, skipping the schedule` | Plain `gitdrop rebase` keeps the times. Move one commit with `gitdrop commit --amend --date`, or use `gitdrop git rebase --ignore-date`. |

**Checked by** `rebase-basic`, `rebase-onto`, `rebase-conflict-continue`,
`rebase-conflict-skip`, `rebase-conflict-abort`, `rebase-i-drop`,
`rebase-i-reword`, `rebase-i-squash`, `rebase-exec`, `rebase-exec-fails`,
`rebase-root`, `rebase-merges`, `rebase-update-refs`, `rebase-autostash`,
`rebase-upstream-default`, `rebase-up-to-date`, `refuse-rebase-ignore-date`,
`refuse-rebase-reset-author-date`;
[rebase.txtar](internal/cli/testdata/script/rebase.txtar),
[rebase_abbrev.txtar](internal/cli/testdata/script/rebase_abbrev.txtar),
[rebase_merge_flag.txtar](internal/cli/testdata/script/rebase_merge_flag.txtar),
[rebase_no_committer_date.txtar](internal/cli/testdata/script/rebase_no_committer_date.txtar).

## `gitdrop cherry-pick`

**Synopsis**

```sh
gitdrop cherry-pick [git cherry-pick options] <commit>...
gitdrop cherry-pick --continue | --skip | --abort | --quit
```

**What gitdrop adds.** A copy keeps the original's author date, so a commit
and its copy count once. Its committer date is no earlier than the branch
tip, so the branch stays in order. Git gives every copy of one cherry-pick
the same committer date, so when a later pick's author date comes before an
earlier one's, gitdrop raises that shared date: no copy is dated before its
parent.

**Use it when** you copy commits from another branch. `-x`, `-n`, `-s`,
ranges, `--keep-redundant-commits` and the conflict flow all work. A merge
is copied with `-n -m 1`, then `gitdrop commit`.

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
| `--continue` after a stop | The remaining copies are dated no earlier than the branch tip. If they are out of order among themselves, nothing raises the date for them. |
| An abbreviated long option (`--main 1`) | Goes to Git, which takes no abbreviations for `cherry-pick` and refuses it. Spell it out: `-m 1` or `--mainline 1`. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `gitdrop commit` while a cherry-pick is stopped | `a cherry-pick is in progress` | `gitdrop cherry-pick --continue` keeps the original's date. A `gitdrop commit` would overwrite it, so it is refused. |
| `cherry-pick -m 1 <merge>` (also `-xm 1`; without `-n`) | `a copy of a merge is a new commit that would count without a slot` | `gitdrop cherry-pick -n -m 1 <merge>`, then `gitdrop commit`. Merges never count, so the copy is new work, not the copy of a counted commit. |

**Checked by** `cherry-pick-one`, `cherry-pick-range`, `cherry-pick-x`,
`cherry-pick-no-commit`, `cherry-pick-merge`,
`cherry-pick-conflict-continue`, `cherry-pick-conflict-skip`,
`cherry-pick-conflict-abort`, `cherry-pick-already-applied`,
`cherry-pick-keep-redundant`, `cherry-pick-signoff`,
`refuse-commit-mid-cherry-pick`, `refuse-cherry-pick-mainline`;
[cherry_pick.txtar](internal/cli/testdata/script/cherry_pick.txtar),
[cherry_pick_merge.txtar](internal/cli/testdata/script/cherry_pick_merge.txtar),
[cherry_pick_order.txtar](internal/cli/testdata/script/cherry_pick_order.txtar).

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
| `--rebase=no`, `=off`, `=0`, `=false` | A merging pull, as in Git: the merge commit is dated after the local commits. |
| Abbreviated or clustered options (`--reb`, `--no-reb`, `-qr`) | Read as Git reads them. |
| The pull brings in the remote's merge commits | They are not recorded as gitdrop's: only a merge commit the pull itself makes is. |

**Checked by** `pull-fast-forward`, `pull-merge`, `pull-rebase`,
`pull-ff-only-diverged`, `pull-diverged-unconfigured`, `pull-up-to-date`,
`pull-conflict`, `pull-config-rebase`, `pull-autostash`, `pull-squash`,
`pull-other-branch`, `pull-rebase-merges`, `pull-no-ff` (all also against
GitHub); [pull.txtar](internal/cli/testdata/script/pull.txtar),
[pull_rebase_no.txtar](internal/cli/testdata/script/pull_rebase_no.txtar),
[pull_abbrev.txtar](internal/cli/testdata/script/pull_abbrev.txtar),
[pull_upstream_merges.txtar](internal/cli/testdata/script/pull_upstream_merges.txtar).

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

  A push the remote rejects is followed by a fetch of that one branch, so a
  change made there since your last fetch is handled the same way.
- **A branch you name goes to its own name**, as with `git push`:
  `gitdrop push origin feature` updates `origin/feature` whatever
  `feature`'s upstream is, and `-u` makes that the upstream (replacing an
  old one). With no branch named, the branch goes to its upstream.
- **It goes where `git push` would go.** gitdrop follows
  `branch.<name>.pushRemote` and `remote.pushDefault` (the fork workflow:
  pull from upstream, push to your fork). With `remote.<name>.push`
  refspecs set (Gerrit's `HEAD:refs/for/main`, say), the push runs as
  `git push` so Git applies them. The queue measures each branch against
  that same remote, so `gitdrop queue` shows `main -> fork/main` in a fork
  workflow.
- **It follows `push.default`** when no branch is named:

  | `push.default` | `gitdrop push` |
  |---|---|
  | `simple` (Git's default) | To the upstream, but never into an upstream with another name. |
  | `current` | To the branch's own name, whatever its upstream. |
  | `upstream` | To the upstream; a push to another remote is refused. |
  | `matching` | Every branch the remote has under the same name. |
  | `nothing` | Refused: name the branch. |

- **Git's other push options pass through**: `--porcelain`, `--progress`,
  `--no-progress`, `--thin`, `--no-thin`, `--verify`, `-4`, `-6`,
  `--signed[=<when>]`, `--no-signed`, `--recurse-submodules=<how>`,
  `--no-recurse-submodules`, `--receive-pack`, `--exec`, `--no-push-option`
  and `--no-follow-tags`. `--branches` is `--all`, and `--repo=<remote>` is
  the `<remote>` argument. An IDE's `push --progress --porcelain` works:
  with `--porcelain`, gitdrop's own lines go to stderr, so stdout holds only
  Git's machine-readable output. (Its `<from>` is a commit ID when only part
  of the branch is due.)

**Use it when** you want your due commits on the remote. Run it whenever you
like: it never sends anything early. `--all-due` is for the catch-up timer or
a cron job; it pushes only to remote branches that already exist, so a new
branch waits for your first `gitdrop push`.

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
| A new branch with no upstream | Pushed to `origin` under the same name. `-u` sets the upstream. The timer does not create it: push it once yourself. |
| `--follow-tags` | Sends annotated tags only on the commits that leave now. A tag on a waiting commit stays. |
| A tag on a commit scheduled for later | The guard refuses the push: `refusing to push 1 commit scheduled for later`. |
| Pushing to a URL instead of a remote name | Works. No remote-tracking ref says what a URL holds, so the guard checks every commit the push sends, minus what the branch there already has. Of those it checks only your own (authored or committed by you, after `.mailmap`): a teammate's commit with a wrong future date does not block the push, and a commit you scheduled with `--author` is still held. A copy on another remote proves nothing about the URL. The same holds for a remote that was never fetched (a new, empty repository). |
| `-o`/`--push-option`, `-q`, `-v`, `--force-if-includes` | Passed to `git push`. |
| `--all` with no remote named | Each branch goes to its own push remote, under its own name, as with `git push --all`, whatever its upstream is called. (Git would use the current branch's remote for all of them.) |
| `push origin feature` when `feature`'s upstream has another name | Goes to `origin/feature`, as `git push` does. Only a push with no branch named goes to the upstream (and is refused when its name differs). |
| `-u` on a branch that already has an upstream | The branch just pushed becomes the upstream, as with `git push -u`. |
| A branch whose remote branch was deleted (its pull request merged, then `fetch --prune`) | `queue` shows `feature -> origin/feature (gone)`. After a squash or rebase merge its commits are on no remote branch, so they look outgoing again. `push --all-due` (the timer) leaves the branch alone: `feature: origin/feature is gone (deleted on the remote); not pushed`. `push --all`, `push` on that branch, or `push origin feature` push it again, as `git push` would. |
| `push --all-due` (the timer) on a branch the remote does not have (never pushed, or a fork branch deleted after its merge and pruned) | Not pushed: `experiment: origin/experiment does not exist yet; not pushed (run gitdrop push to create it)`. Only an explicit push creates a remote branch; after that the timer pushes to it. The timer trusts the last fetch: a branch deleted on the remote but not yet pruned here (`fetch.prune` is off by default) is still pushed to, which re-creates it; `git fetch --prune` avoids that. |
| `push.default=nothing` | `gitdrop push` and `gitdrop push origin` are refused in Git's words: `you didn't specify any refspecs to push, and push.default is "nothing"`, with the hint to name the branch (`gitdrop push origin main`). A named branch, `--all`, the timer, and `remote.<name>.push` refspecs work as with `git push`. |
| `push.default=matching` | `gitdrop push` and `gitdrop push <remote>` push every branch the remote has under the same name (as last fetched), each with only its due commits, to the current branch's push remote or the one named. Branches the remote lacks are left out; a diverged one is refused (asked at a terminal) while the others still go, and the push exits 1. Not matched, unlike Git: a branch that drains into another remote or whose upstream has another name, and a branch with nothing outgoing. |
| `push.default=current` or `upstream` | `current` sends the branch to its own name whatever its upstream is. `upstream` sends it to its upstream, and a push that names no branch to another remote is refused in Git's words (`you are pushing to remote 'other', which is not the upstream of your current branch 'feat' …`), with the hint `gitdrop push other feat`. |
| `push --all-due` (the timer) on a branch whose push remote is not a configured remote (a typo, a URL) | Skipped with one line, `feature: pushes to "orign", which is not a configured remote; not pushed (fix branch.feature.pushRemote or remote.pushDefault)`, and the run exits 0. An explicit push still fails. |
| A clone that fetches only some branches (`git clone --single-branch`, or `--depth` followed by `git fetch --unshallow`) | Pushing a branch its fetch refspec leaves out is refused: `feat: this clone does not fetch origin/feat, so gitdrop could not tell what reached it; nothing pushed`. Git would push it but update no remote-tracking ref, so gitdrop could never see the commits arrive. Run `git remote set-branches --add origin feat` (and `git fetch origin` if the branch already exists there), then push again. |
| A push the remote refuses (a protected branch, a server hook) | Git's message and exit status. gitdrop fetches just that branch afterwards, to see whether someone pushed in the meantime. |
| `push --all-due` (the timer) when a registered repository's directory is gone, or holds another repository now | One line, `== /path: no such directory (deleted, or on a disk that is not mounted); not pushed` or `== /path: not this repository any more (it moved, or another took its place); not pushed`, and the run goes on. The other repository is not pushed or registered. Any gitdrop command in the moved repository records its new path. |
| `push --all-due` from a Git alias in a linked worktree (Git sets `GIT_DIR` there) | Each registered repository is still pushed as itself. |
| `push --all-due` (the timer) on a remote with `remote.<name>.push` refspecs (Gerrit's `refs/for/main`) | Not pushed: `main: origin maps pushes through remote.origin.push; not pushed (run gitdrop push)`. The timer pushes straight to the branch, which such a remote does not want. `gitdrop push` follows the refspecs, as `git push` does; `push --all` ignores them, as `git push --all` does. |
| A branch whose commits are all on the remote under another branch (staging fast-forwarded to main, `git switch -c release origin/main --no-track`) | `push` moves or creates its remote branch: `release: pushed to origin/release (no new commits)`, and `-u` sets the upstream. `--all` and the timer leave such a branch alone, so a branch with no commits of its own is never published on its own. |
| A commit of yours, scheduled for later, that the destination branch lacks but another remote-tracking ref has (a stale ref of a deleted branch, another remote's, the fetch URL's when the push URL differs), or that sits below 1000 newer outgoing commits | It waits like any other: `main: nothing ready yet; 1 commit waits, next at ...`. Moving the branch would publish it there. A teammate's commit with a wrong clock does not hold the push. |
| A branch behind its remote branch | An explicit push is refused, as `git push` rejects it: `main: origin/main has commits that main does not; nothing pushed`, hint `gitdrop pull`. `--all` and the timer pass it by. |
| `--keep-remote` twice within one second | The second run saves under `refs/gitdrop/kept/<branch>-<time>-2`. |
| `--merge` with a local branch named like the remote-tracking one (`origin/main`) | The remote-tracking branch is merged, not the local one. |
| `--keep-remote` for a branch checked out in another working tree | Refused: `cannot move feature: cannot force update the branch 'feature' used by worktree at <path>`. Run the push in that working tree, where its files follow the branch. |
| `--force-with-lease` on a branch that still contains its remote branch (it merged the remote's new commits) | The usual push: nothing is overwritten, and commits that wait keep everything above them home. The lease only matters after an amend or a rebase. |
| Pushing to a fork (`remote.pushDefault`, `pushRemote`) | The branch goes to the fork under its own name, as with `git push`. A commit already on the fork is done. New commits upstream don't block a push that fast-forwards the fork, and upstream commits the fork lacks go along. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `push --force` | `plain --force is refused: it can overwrite work on the remote` | `--force-with-lease`, or `gitdrop git push --force`. |
| `push origin +main` | `refspec "+main" forces the push, like --force: it can overwrite work on the remote` | `--force-with-lease`. |
| a diverged branch, no terminal | `main: origin/main has commits that main does not; nothing pushed` | Add `--rebase`, `--merge`, `--keep-remote` or `--force-with-lease`. |
| a branch whose upstream has another name | `feature: its upstream is origin/main, a branch with another name; nothing pushed` | `git branch --unset-upstream feature`, then `gitdrop push -u`; or set `push.default` to `upstream` (into the upstream) or `current` (to its own name). `--all` pushes it to its own name. |
| a clone that fetches the branch into another ref (`remote.origin.fetch = +refs/heads/*:refs/remotes/myorigin/*`) | `main: this clone fetches origin/main into refs/remotes/myorigin/main, not refs/remotes/origin/main, so gitdrop could not tell what reached it; nothing pushed` | `git config remote.origin.fetch '+refs/heads/*:refs/remotes/origin/*'`, then `git fetch origin`. |
| a tag, refspec or `--tags` without the guard (the hook is missing, not executable, or not gitdrop's) | `this push runs as git push, and the pre-push guard that checks its dates is not installed` | `gitdrop setup`, or `gitdrop git push ...`. |
| `--no-verify` with a tag or refspec | `--no-verify would skip the pre-push guard that checks this push's dates` | `gitdrop git push --no-verify ...` |
| `--rebase`/`--merge`/`--keep-remote` with a tag or refspec | `--rebase, --merge and --keep-remote work on branch pushes, not on tags or refspecs` | Push the branch and the tag separately. |
| `--all` with a branch name, a tag or `--tags` | `--all pushes every branch through the queue; push tags and other refs separately` | Two pushes. |
| on a detached HEAD, no branch named | `HEAD is detached, so there is no branch to push` | `gitdrop push origin <branch>`. |
| a branch with no remote | `branch main has no remote to push to` (the timer skips a repository with no remote instead) | `git remote add origin <url>`. |
| a push remote that is not a configured remote (a typo, or a URL) | `main pushes to "nosuch", which is not a configured remote` | Point `branch.main.pushRemote` or `remote.pushDefault` at a remote name, or use `gitdrop git push`. |
| a branch with no commits yet | `main has no commits yet, so there is nothing to push` | Commit first. |
| `--no-tags`, `--no-atomic` and other negations of gitdrop's own push options | `unknown flag: --no-tags` | Leave the option out. |

**Plain `git push`.** The guard runs `gitdrop __pre-push` and refuses a push
that would send a commit dated later than now. It lists the commits and the
earliest time one is due. `git push --no-verify` skips it.

**Checked by** `push-simple`, `push-up-to-date`, `push-new-branch`,
`push-after-amend`, `push-rejected-teammate`, `push-dry-run`, `push-all`,
`push-explicit-branch`, `push-refspec`, `push-tag`, `push-tags-flag`,
`push-delete`, `push-head`, `push-two-branches`, `push-follow-tags`,
`push-push-default`, `push-branch-push-remote`, `push-fork-upstream-moved`,
`push-remote-push-refspec`, `push-repo-option`, `push-set-upstream-head`,
`push-colon-delete`, `push-protected-branch`, `push-porcelain-progress`,
`push-branches-flag`, `push-transport-options`, `push-no-follow-tags`,
`branch-rename-with-upstream`, `plain-push-through-hook`,
`refuse-push-force`, `refuse-push-plus-refspec`,
`refuse-push-upstream-name` (all also against GitHub);
[push_gone_upstream.txtar](internal/cli/testdata/script/push_gone_upstream.txtar),
[push_fifo.txtar](internal/cli/testdata/script/push_fifo.txtar),
[push_fork.txtar](internal/cli/testdata/script/push_fork.txtar),
[push_options.txtar](internal/cli/testdata/script/push_options.txtar),
[push_option_order.txtar](internal/cli/testdata/script/push_option_order.txtar),
[push_lease_contained.txtar](internal/cli/testdata/script/push_lease_contained.txtar),
[push_tip_on_remote.txtar](internal/cli/testdata/script/push_tip_on_remote.txtar),
[push_passthrough.txtar](internal/cli/testdata/script/push_passthrough.txtar),
[push_porcelain.txtar](internal/cli/testdata/script/push_porcelain.txtar),
[push_queue_forms.txtar](internal/cli/testdata/script/push_queue_forms.txtar),
[push_upstream_name.txtar](internal/cli/testdata/script/push_upstream_name.txtar),
[push_single_branch.txtar](internal/cli/testdata/script/push_single_branch.txtar),
[push_all_due_no_remote.txtar](internal/cli/testdata/script/push_all_due_no_remote.txtar),
[push_all_due_registry.txtar](internal/cli/testdata/script/push_all_due_registry.txtar),
[push_all_due_git_dir.txtar](internal/cli/testdata/script/push_all_due_git_dir.txtar),
[push_all_due_refspec.txtar](internal/cli/testdata/script/push_all_due_refspec.txtar),
[diverge.txtar](internal/cli/testdata/script/diverge.txtar),
[diverge_keep_worktree.txtar](internal/cli/testdata/script/diverge_keep_worktree.txtar),
[prepush_hook.txtar](internal/cli/testdata/script/prepush_hook.txtar),
[prepush_edge.txtar](internal/cli/testdata/script/prepush_edge.txtar),
[prepush_url.txtar](internal/cli/testdata/script/prepush_url.txtar),
[prepush_path.txtar](internal/cli/testdata/script/prepush_path.txtar),
[prepush_own_commits.txtar](internal/cli/testdata/script/prepush_own_commits.txtar),
[push_all_due_new_branch.txtar](internal/cli/testdata/script/push_all_due_new_branch.txtar),
[push_all_due_bad_push_remote.txtar](internal/cli/testdata/script/push_all_due_bad_push_remote.txtar),
[push_tag_same_name.txtar](internal/cli/testdata/script/push_tag_same_name.txtar),
[push_future_elsewhere.txtar](internal/cli/testdata/script/push_future_elsewhere.txtar),
[push_truncated_lane.txtar](internal/cli/testdata/script/push_truncated_lane.txtar),
[push_all_other_upstream.txtar](internal/cli/testdata/script/push_all_other_upstream.txtar),
[push_behind.txtar](internal/cli/testdata/script/push_behind.txtar),
[push_custom_fetch_dest.txtar](internal/cli/testdata/script/push_custom_fetch_dest.txtar),
[diverge_merge_shadowed.txtar](internal/cli/testdata/script/diverge_merge_shadowed.txtar),
[diverge_keep_twice.txtar](internal/cli/testdata/script/diverge_keep_twice.txtar),
[push_default_nothing.txtar](internal/cli/testdata/script/push_default_nothing.txtar),
[push_default_matching.txtar](internal/cli/testdata/script/push_default_matching.txtar),
[push_default_modes.txtar](internal/cli/testdata/script/push_default_modes.txtar).

## `fetch`, `clone` and `remote`

These go to Git unchanged. `fetch` and `remote` change nothing gitdrop
keeps: the queue recomputes what is outgoing the next time it is read. A clone
made with `gitdrop clone` is a plain clone. Run `gitdrop setup` in it to
install the guard (gitdrop registers it on first use anyway).

`fetch --prune` matters to the queue in one way: a branch whose remote branch
it removes is marked `(gone)`, and the timer stops pushing it (see
[pull requests on GitHub](#working-with-pull-requests-on-github)).

**Checked by** `fetch`, `fetch-prune`, `fetch-all-remotes`,
`fetch-refspec-and-tag`, `clone`, `remote-and-ls-remote` (all also against
GitHub).

---

# Working with pull requests on GitHub

gitdrop's own [`pr`](#gitdrop-pr) keeps pull requests inside your clone. Most
teams use GitHub's. Everything in this section ran against a real GitHub
repository, with the merges done by GitHub's API, and was compared with plain
Git doing the same steps.

**The usual flow**

```sh
gitdrop switch -c feature
gitdrop commit -am "first step"         # scheduled like any commit
gitdrop push -u origin feature          # the due part goes now, the rest when due
# open the pull request; GitHub merges it and deletes the branch
gitdrop switch main
gitdrop pull                            # main gets the merge
gitdrop fetch --prune                   # forget the deleted remote branch
gitdrop branch -D feature               # -D: see the table
```

**Edge cases**

| Situation | What happens | What to do |
|---|---|---|
| **Squash merge** | `main` gets one new commit with the branch's changes. Your commits are not in it, so `branch -d feature` refuses ("not fully merged"), with Git and gitdrop alike. | `gitdrop branch -D feature`. |
| **Rebase merge** | GitHub copies your commits onto `main`, as new commits with itself as committer. Same as a squash for `branch -d`. | `branch -D`. |
| **Merge commit** | Your commits are in `main`. `branch -d` works. | Nothing special. |
| **The branch deleted on GitHub, then pruned here** | `queue` marks it `(gone)`. After a squash or rebase merge its commits look outgoing again. The timer never pushes a gone branch, so it does not re-create it every hour. | Delete the local branch. To bring the remote branch back, push it by name. |
| **Commits still waiting when the pull request is merged** | GitHub merges what was pushed. Once the remote branch is gone, the timer leaves the waiting commits alone too. | Push before asking for the merge (`gitdrop queue` shows what waits), or move the later commits to a new branch. |
| **GitHub's "Update branch"** | GitHub merges `main` into your branch. Your next push finds the branch diverged: it asks at a terminal and refuses elsewhere, as Git's push is rejected. | `gitdrop pull --no-rebase` (or `--rebase`), then push. |
| **Stacked pull requests** (`feature2` built on `feature`), `feature` squash-merged | `feature2` still contains `feature`'s old commits. | `gitdrop rebase --onto origin/main feature feature2`, then `gitdrop push --force-with-lease`. Each commit keeps its time. |
| **Reverting a merged pull request** | `gitdrop revert -m 1 <merge>` makes a scheduled revert commit, which pushes like any other. | Nothing special. |
| **Checking out a pull request** | `gitdrop fetch origin pull/123/head:pr-123` and `gitdrop switch pr-123` work as in Git. | For a pull request from a fork, its commits are on no `origin` branch, so `push --all` would push `pr-123` to `origin` as a new branch (the timer would not: it never creates one). Delete it when done. |
| **A protected branch** | The push is refused by GitHub (`GH006: Protected branch update failed`) with Git's exit status. Nothing changes locally. | Open a pull request instead. |

**Checked by** `pr-squash-merge`, `pr-rebase-merge`, `pr-merge-commit`,
`pr-stacked-after-squash`, `pr-update-branch`, `pr-head-ref`,
`revert-pr-merge`, `push-protected-branch` (each against GitHub, and
against a local remote with a merger's clone standing in for GitHub);
[push_gone_upstream.txtar](internal/cli/testdata/script/push_gone_upstream.txtar).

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
| The base is being rebased (or bisected) in a working tree | Refused: `cannot move main: cannot force update the branch 'main' used by worktree at <path>`; nothing changes. Finish or abort the rebase first. |
| `pr diff` | `git diff base...head <args>`: what the branch adds since it forked. The range goes first, so a path needs no `--` (`gitdrop pr diff 3 src/main.go`). An option whose value is the next argument goes after the number or with `=` (`--diff-filter=M`). |
| A merged pull request | `pr view` and `pr diff` still show what was merged. `pr list`, `pr view` and `pr diff` only read the pull requests; they never rewrite `prs.json`. |
| `pr merge --rebase` of an orphan branch (it starts at its own root commit) | Every commit is replayed onto the base, keeping its scheduled time. `--merge` and `--squash` refuse such a branch, as `git merge` refuses unrelated histories. |
| `pr merge -d` when the branch gained commits while the merge ran | Merged, and the branch is kept: `Kept branch feature: it gained commits since the merge started`. |
| `pr merge` with `branch.<base>.mergeOptions` set (`--squash`, `--no-commit`) | Ignored for the base's fast-forward, so the base really moves. |
| `pr merge --squash` on a full day | The squash takes the next day with room, and says so: `Merged ... (squash), scheduled for 2026-12-23 00:00 UTC: today is full`. Two squashes at once never share a slot. |
| `pr merge -d` while the branch is checked out | Merged, and the branch is kept with a reason: `Kept branch feature: it is checked out in <path>`, or, run from that working tree while another has the base, `Kept branch feature: it is checked out here, and main is checked out in <path>`. |
| `pr merge` again after it was killed midway | Finishes: the pull request is marked merged, with no empty squash commit and no duplicate rebased commits. Like `git rebase`, `--rebase` skips any commit whose change the base already has. |
| A branch already merged with `git merge` | `pr merge` marks the pull request merged and makes no commit. |
| Commits made in another working tree while `pr merge` runs | Keep their own labels in `gitdrop queue`; only the merge's commits are labelled with the pull request. |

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
[pr_merge_rebasing.txtar](internal/cli/testdata/script/pr_merge_rebasing.txtar),
[pr_worktree.txtar](internal/cli/testdata/script/pr_worktree.txtar),
[pr_diff_paths.txtar](internal/cli/testdata/script/pr_diff_paths.txtar),
[pr_list_readonly.txtar](internal/cli/testdata/script/pr_list_readonly.txtar),
[pr_merge_orphan.txtar](internal/cli/testdata/script/pr_merge_orphan.txtar),
[pr_merge_delete_here.txtar](internal/cli/testdata/script/pr_merge_delete_here.txtar),
[pr_merge_rerun.txtar](internal/cli/testdata/script/pr_merge_rerun.txtar),
[pr_merge_other_commits.txtar](internal/cli/testdata/script/pr_merge_other_commits.txtar),
[pr_merge_merge_options.txtar](internal/cli/testdata/script/pr_merge_merge_options.txtar),
[pr_merge_head_moved.txtar](internal/cli/testdata/script/pr_merge_head_moved.txtar),
[pr_squash_race.txtar](internal/cli/testdata/script/pr_squash_race.txtar),
[pr_squash_full_day.txtar](internal/cli/testdata/script/pr_squash_full_day.txtar).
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
| gitdrop's hook was edited | Refused unless `--force-hooks`, which keeps your version as a backup. A hook with gitdrop's marker line but no checksum line counts as edited unless it is exactly the form older gitdrop wrote. |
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
[setup_hook_old_edited.txtar](internal/cli/testdata/script/setup_hook_old_edited.txtar),
[register_worktree.txtar](internal/cli/testdata/script/register_worktree.txtar),
[timer.txtar](internal/cli/testdata/script/timer.txtar).

## `gitdrop doctor`

Checks the setup and prints one line per check (`ok`, a warning, or a
failure with the fix). It looks at:

- gitdrop's config and state;
- whether the state directory can be read by other users;
- the catch-up timer;
- `GITDROP_NOW` (a fixed clock, for tests only);
- the repository's registration and limit;
- the pre-push hook: missing, not gitdrop's, edited, older than the one
  `setup` writes now, or not executable;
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

**Edge cases**

| Situation | What happens |
|---|---|
| gitdrop's hook was edited since gitdrop wrote it | Left in place: `Left pre-push hook ... alone: it was changed since gitdrop wrote it`. `--force-hooks` removes it anyway. |
| A hook gitdrop did not write | Never touched. |
| `core.hooksPath` changed since setup (Husky's `.husky`, say) | Uninstall also removes gitdrop's hook from where setup put it (`.git/hooks/pre-push`), by the same rules, as long as that place is inside the repository. After a move the old place is left alone: another repository may be there now. |
| An edited hook that an earlier uninstall left in `.git/hooks` | Git's default folder is always checked, so `gitdrop uninstall --force-hooks` still finds and removes it. |
| A `cp -r` copy | A repository of its own (it gets its own ID the first time gitdrop runs there), so uninstall in it leaves the original registered and its queue alone. |

**When it does not work**

| You ran | Message | Instead |
|---|---|---|
| `--purge` with no terminal and no `--yes` | `--purge deletes this repository's queue, local pull requests and settings (...)` | Add `--yes`. |
| `--global --purge` | `--purge is about a repository; --global removes the catch-up timer` | Two commands. |

**Checked by** [setup_uninstall.txtar](internal/cli/testdata/script/setup_uninstall.txtar),
[uninstall_hooks_path.txtar](internal/cli/testdata/script/uninstall_hooks_path.txtar),
[uninstall_copy.txtar](internal/cli/testdata/script/uninstall_copy.txtar),
[uninstall_worktree.txtar](internal/cli/testdata/script/uninstall_worktree.txtar),
[copy_own_id.txtar](internal/cli/testdata/script/copy_own_id.txtar).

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
`sparse-checkout`, `switch-dirty-tree`, `checkout-paths-from-branch`,
`checkout-remote-branch`, `switch-remote-branch`, `switch-orphan-push` (the
last three also against GitHub); [passthrough.txtar](internal/cli/testdata/script/passthrough.txtar).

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
Run `gitdrop commit`, or `gitdrop git ci` for plain Git. The check reads the
config with the same global options Git gets (`-C <repo>`, `-c alias.x=...`)
and follows an alias of an alias. Aliases for other commands, and shell
aliases (`!...`), work. `help.autocorrect` cannot turn a typo into a plain
`git commit`: gitdrop asks Git for suggestions only.

**`gitdrop --version`** prints Git's version on stdout, as `git --version` does, and gitdrop's own on stderr; `gitdrop version` prints only gitdrop's.

**`gitdrop git <args>`** always runs plain Git, even `gitdrop git commit` or
`gitdrop git push --force`. It is the escape hatch for anything gitdrop
refuses.

**Help.** `gitdrop --help` and `gitdrop <its own command> --help` show
gitdrop's help. For `merge`, `rebase`, `cherry-pick`, `revert` and `pull`,
`-h` shows gitdrop's page too. Git's option list is `gitdrop git merge -h`.
`gitdrop help log` and `gitdrop status -h` go to Git.

**Checked by** `global-C`, `global-c`, `global-no-pager`, `global-git-dir`,
`commit-global-C`, `help-of-pass-through`, `config-alias`,
`refuse-commit-alias`, `outside-repository`; [passthrough.txtar](internal/cli/testdata/script/passthrough.txtar),
[passthrough_alias_bypass.txtar](internal/cli/testdata/script/passthrough_alias_bypass.txtar), [now_invalid.txtar](internal/cli/testdata/script/now_invalid.txtar), [version_flag.txtar](internal/cli/testdata/script/version_flag.txtar).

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
| `GITDROP_TRACE=1` | Log every Git command gitdrop runs, with its duration, to stderr. |
| `GIT_TERMINAL_PROMPT=0` | Set by the timer, so a push never waits for a password. |

---

# Deliberate differences from Git

Each is refused on purpose and comes with a hint and a way out
(`gitdrop git ...` runs plain Git):

| Git accepts | gitdrop | Why |
|---|---|---|
| `commit --date=<any date>` | Takes `--date YYYY-MM-DD [--at HH:MM]` only | gitdrop sets the dates. |
| `commit --amend --reset-author` | Refused | It would re-date the commit outside the schedule. |
| `rebase --ignore-date`, `--reset-author-date` (or abbreviated, `--ignore-d`) | Refused | They would date every replayed commit now, making queued commits due at once. |
| `commit` on a detached HEAD | Refused | The commit would be on no branch's queue. |
| `commit` in the middle of a rebase (not amend/fixup/squash) | Refused | Use `rebase --continue`. |
| `commit` while a cherry-pick is stopped | Refused | It would lose the original's date. |
| `commit` in a shallow clone | Refused | The day's count would be incomplete. |
| `commit --date` while concluding a merge | Refused | A merge commit never counts and is dated after both sides. |
| `push --force`, `push <remote> +<ref>` | Refused | They can overwrite the remote's work. Use `--force-with-lease`. |
| tag and refspec pushes without the guard, or with `--no-verify` | Refused | Nothing would check their dates. |
| an alias for `commit`, `push`, ... | Refused | It would run plain Git and skip gitdrop. |
| `-c`, `--git-dir`, ... before gitdrop's own commands | Refused (`-C` works) | They would not reach the Git commands gitdrop runs. |

Differences in result, where gitdrop does something Git would not:

| Situation | Git | gitdrop | Why |
|---|---|---|---|
| `push` on a branch with no upstream | Refuses (unless `push.autoSetupRemote`) | Pushes to `origin` under the branch's name | A new branch's queue drains there, the timer's pushes included. |
| `push --all` | Each branch to its own name on one remote | Each branch to its own name on its own push remote | A branch's queue drains into its push remote. |
| `push --all-due` (the timer) on a branch whose remote branch is gone | (no such option) | Skips it with a message | Otherwise it re-creates every merged pull request's branch each hour. |
| `push --all-due` (the timer) on a branch the remote does not have | (no such option) | Skips it with a message | Only your own push publishes a branch, so work in progress is not made public within the hour. |
| `push --all-due` (the timer) on a branch whose push remote is not a configured remote | (no such option) | Skips it with a message | One typo must not fail the timer every hour. |
| `push` with `push.default=matching` | Every same-name branch, a branch that is behind included (rejected) | Only branches with outgoing commits whose lane drains into that remote under the same name | The queue moves only branches with commits to send. |

Differences in output, not in result:

- `push` prints its own summary per branch instead of Git's ref table.
- A wrapped command that needs `-h` shows gitdrop's help, not Git's option list.

---

# How this guide was checked

**Plain Git as the judge.** `TestGitCompat`
([compat_test.go](internal/cli/compat_test.go)) runs 195 scenarios. Each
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
bug below was found. Each commit, tree and staged file keeps its own
content-based name in the comparison, so two different commits with the same
message are told apart. The 13 refusal scenarios check that gitdrop refuses
cleanly: the expected message, and nothing changed.

**Against GitHub.** The 67 scenarios that push, pull or fetch also ran
against real GitHub repositories: first a test account's, then a public
scratch repository where GitHub itself merged the pull requests (squash,
rebase, merge commit, "Update branch") and enforced branch protection. They
used per-run ref names, ran in parallel, and each run deleted its refs and
pull-request branches afterwards. A full run on 2026-12-25, after the
audit fixes, passed 66 of 67: `pr-head-ref`'s plain `git fetch` of
`pull/<n>/head` ran before GitHub had created that ref, on the `git` side,
so it was not a gitdrop difference. The harness now waits for the ref, and
all seven pull-request scenarios then passed. An earlier run had one such
miss too, in `pull-merge`'s plain `git pull`, and reruns passed. Full runs
after each of the two review rounds, also on 2026-12-25, passed all 67.

**Two flaws in the test itself, found and fixed on 2026-12-24.** Its state
snapshot replaced every hex string with `H`, which also erased the commit,
tree and blob names it was meant to compare: until then, two commits with
the same subject looked equal. And on a shared remote, a scenario named
`fetch` also read the refs of `fetch-prune`, since one name started the
other. Neither hid a gitdrop bug: with both fixed, every scenario passes
again.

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
8. In a fork workflow the queue measured against the upstream, so commits
   already on the fork were pushed again on every run, and new upstream
   commits made a fork push look diverged.
9. After GitHub merged a pull request and deleted its branch, the timer
   pushed the local branch again every hour, re-creating it.
10. `gitdrop push origin feature2` after renaming a branch was refused,
    because it went to the old upstream's name. `-u` did not move the
    upstream either.
11. A push GitHub refused (a protected branch) left a new
    `refs/remotes/origin/HEAD` behind: gitdrop's follow-up fetch fetched
    everything.
12. `--porcelain`, `--progress`, `--signed`, `--branches`, `--repo` and the
    other push options editors send were unknown flags.

A whole-repository audit after these runs found and fixed more, each also
with a test that failed first: the timer and the guard, the daily count
(`.mailmap`, reworded fixups, interrupted commits, reused messages, dry-run
options), `revert -s`, `cherry-pick -m`, `pull --rebase=no`, `pr merge`
during a rebase, `--keep-remote` across working trees, and others. A review of
that audit fixed the rest: the timer creating remote branches,
`push.default=nothing`, the guard on URL pushes, abbreviated wrapper options,
a commit taking over another terminal's commit, and uninstall after a
`core.hooksPath` change. A second review round fixed what that one left:
option values read as revisions, the fingerprint rule for a commit taken
over while its editor stood open, two prompts taking one second,
`push.default` `matching`, `current` and `upstream`, commands labelling
another terminal's commits, pulls recording the remote's merges, five `pr`
edge cases, and a history walk per branch on every command.
[plan.md](plan.md) lists them as decisions 43 to 108.

**Run it yourself**

```sh
go test ./internal/cli -run TestGitCompat                  # local, about 10 s
GITDROP_COMPAT_REPORT=/tmp/diff.txt go test ./internal/cli -run TestGitCompat
# Against a real remote (needs push access; refs are cleaned up):
GITDROP_COMPAT_REMOTE=https://github.com/<you>/<scratch-repo> \
GITDROP_COMPAT_EMAIL=<id>+<you>@users.noreply.github.com \
  go test ./internal/cli -run TestGitCompat -parallel 4 -timeout 30m
```

Use a scratch repository: the pull-request scenarios open, merge and delete
real pull requests there. They call GitHub's API with `curl` and `jq`, taking
the token from `git credential fill`, so the credential helper that lets Git
push must also answer for `https://github.com`. GitHub writes the account's
own email into the commits its merge buttons make (the squash commit's
author, a rebase merge's committer), whatever `GITDROP_COMPAT_EMAIL` says.

The script tests (`go test ./internal/cli -run TestScripts`) cover what has
no Git counterpart: the schedule, the queue, the prompt, the guard, pull
requests, setup and the timer. The README's
[Development and testing](README.md#development-and-testing) section shows
how to run the random-history, concurrency, fuzz and coverage checks.
