# Trying gitdrop by hand

A checklist for testing gitdrop yourself: what to type and what you should
see. Everything happens in a throwaway sandbox, so none of your own
repositories are touched. If anything differs from what is written here, that
is worth reporting (see [When something looks wrong](#when-something-looks-wrong)).

## 1. Install

Needs Go 1.25+ and Git 2.41+.

```sh
go install ./cmd/gitdrop     # from this checkout; lands in $(go env GOPATH)/bin
gitdrop version              # gitdrop dev (<commit it was built from>)
```

Run `go install ./cmd/gitdrop` again after pulling new changes.

## 2. Make a sandbox

```sh
scripts/sandbox.sh                 # creates /tmp/gitdrop-sandbox
cd /tmp/gitdrop-sandbox/repo
```

It holds `remote.git` (a bare repository standing in for GitHub), `repo` (your
clone, set up with a limit of **3 commits a day** so the limit is quick to
reach) and `teammate` (a second clone, for pushing someone else's commits).

gitdrop counts days in **UTC** until you pick a zone. On a UTC+05:30 clock,
UTC's "today" runs from 05:30 to 05:30 local time. To count your own days
(the sandbox's `repo`, or any repository: the zone is global):

```sh
gitdrop limit --timezone Asia/Kolkata
```

After that, times show as `2026-12-23 02:00 +0530`, overflow commits start at
00:00 your time, and the commits gitdrop dates carry `+0530`. The examples
below show UTC; with a zone set you see your own dates and offsets instead.

## 3. Things to try

### 3.1 While today has room, a commit keeps the current time

```sh
echo 1 >> notes.txt; git add notes.txt; gitdrop commit -m "note 1"
```

You see `gitdrop: #1 queued for <now> UTC (1 of 3 on <today>)`. Make `note 2` and
`note 3` the same way (2 of 3, 3 of 3). A commit made in the same second as its
parent goes one second later ("after the commit it builds on"): a branch never
goes back in time. `gitdrop queue` lists the three commits as `ready`. (Paste
the three commands at once and a commit moved one or two seconds ahead shows as
`waiting` until that second passes; run `gitdrop queue` again.)

### 3.2 A full day asks you for a date

```sh
echo 4 >> notes.txt; gitdrop commit -am "note 4"
```

```
gitdrop: today (<today> UTC) has reached its limit of 3 commits.
Schedule for <tomorrow> 00:00 UTC? [Enter = yes, YYYY-MM-DD [HH:MM] = another time, q = cancel]:
```

Try each answer once: Enter (or `y`) takes the proposal; `q` prints `gitdrop: commit
canceled` and commits nothing; `2026-12-31 09:30` schedules exactly that; a
date alone takes that day's first free hourly slot. Without a terminal (a
script, an IDE) there is no question and the proposal is used.

`gitdrop plan 5` shows where the next five commits would go, changing nothing.

### 3.3 Choosing the time yourself

```sh
gitdrop commit --date 2026-12-31 -am "first slot that day"
gitdrop commit --date 2026-12-31 --at 14:30 -am "exactly 14:30 UTC"
```

Refused, with nothing committed: a past date; a time before the commit it
builds on; a full day named with `--date` (the hint offers `gitdrop force`);
a time another commit already has (run the 14:30 line twice).

### 3.4 Amend, fixup, force

- `gitdrop commit --amend -m "better message"`: `#N amended; still queued for
  <same time> (author date kept, so the count is unchanged)`.
- `gitdrop commit --amend --no-edit --date 2027-01-05`: moves the commit to
  that day; its old slot is freed.
- `gitdrop commit -a --fixup HEAD`: `(fixup: does not count)`.
- `gitdrop force -m "urgent"`: commits now even on a full day, `(forced past the
  limit: ...)`, and never counts.

Fixups and forced commits never take an hourly slot: they keep the real time,
or one second after the commit they build on if that one is later.

### 3.5 Pushing: only what is due leaves, oldest first

```sh
git push                     # plain Git: refused by gitdrop's pre-push hook
gitdrop push
```

Plain `git push` prints `gitdrop: refusing to push N commits scheduled for
later:` with the list, and the remote is unchanged. `gitdrop push` sends the
due commits and holds the rest: `main: pushed 3 commits to origin/main; 1
commit waits, next at <tomorrow> 00:00 UTC`.

To see the rest leave without waiting, move gitdrop's clock (for testing
only; Git itself keeps the real clock):

```sh
env GITDROP_NOW=2026-12-31T12:00:00Z gitdrop push
```

Tags and refspecs go through the hook too. `git tag v1 && gitdrop push origin v1`
works on a due commit; a tag on a waiting commit is refused with the same
`refusing to push` message.

In `gitdrop queue`, `ready` means `gitdrop push` sends it now, `waiting` means
scheduled for later, and `blocked` means due but stuck behind a waiting commit
(a branch only moves along its own history, so a merged-in commit waits for
its merge commit).

### 3.6 Someone else pushes

```sh
cd ../teammate
echo hi > team.txt; git add team.txt; git commit -m "teammate work"; git push
cd ../repo
gitdrop pull --no-rebase
git log --graph --format='%h %ad %s' --date=iso
```

The merge commit is dated just after your latest scheduled commit, so it waits
with them instead of letting them out early. The teammate's commit does not
count toward your limit. With `gitdrop pull --rebase` your commits keep their
scheduled times instead.

You can also skip the pull and just push. gitdrop notices the remote moved
(it fetches when the push is rejected), lists the teammate's commits and asks:

```sh
cd ../teammate
echo again > team.txt; git commit -qam "more teammate work"; git push
cd ../repo
gitdrop commit -am "mine"      # after an edit
gitdrop push
```

Answer `r` (yours on top, times kept), `m` (merge), `k` (keep theirs; yours
are saved as `refs/gitdrop/kept/...`), `o` (overwrite theirs) or `s` (skip).
Outside a terminal, pass `--rebase`, `--merge`, `--keep-remote` or
`--force-with-lease` instead.

### 3.7 Branches

- `gitdrop merge feature`: the merge commit is dated after both sides; merge
  commits never count.
- `gitdrop rebase main` (on a branch): every commit keeps its scheduled time,
  and `gitdrop queue` shows the same entry numbers on the new commits.
- `gitdrop cherry-pick <commit>`: the copy keeps the original's author time,
  so the two count once.
- `gitdrop revert HEAD`: new work, so it takes a slot and counts.

A merge that stops on a conflict: fix the files, `git add`, then `gitdrop
commit` (or `gitdrop merge --continue`).

### 3.8 Local pull requests

```sh
git switch -c docs
echo docs > docs.txt; git add docs.txt; gitdrop commit -m "add docs"
gitdrop pr create -t "Add docs"
gitdrop pr list
gitdrop pr view 1
gitdrop pr diff 1
gitdrop pr comment 1 -m "Looks good"
gitdrop pr merge 1           # or --squash / --rebase; -d deletes the branch
```

`pr create` prints `Created pull request #1: docs -> main (1 commit): Add
docs`. The merge happens without checking out `main` (if `main` is checked
out somewhere, its files follow). A pull request that conflicts is refused
with the file list, and nothing changes. These are records on this machine,
not GitHub pull requests.

### 3.9 Everything else is plain Git

`gitdrop status`, `gitdrop log --oneline`, `gitdrop switch -c x` behave exactly
like Git. `gitdrop git commit -m x` is a plain Git commit, not scheduled. After
`git config alias.ci commit`, `gitdrop ci` is refused, because it would skip
gitdrop. `gitdrop doctor` checks the setup. [COMMANDS.md](COMMANDS.md) lists
every command's edge cases if you want to try more.

### 3.10 The catch-up timer (optional, touches your real systemd)

This one installs a real systemd user timer, so try it only if you want one:

```sh
gitdrop setup --global            # asks; answer Enter to install
systemctl --user list-timers gitdrop-push.timer
journalctl --user -u gitdrop-push.service    # what each hourly run pushed
gitdrop uninstall --global        # removes it again
```

The timer runs `gitdrop push --all-due` for every registered repository,
including the sandbox's, so run `scripts/sandbox.sh --remove` first if you do
not want the sandbox pushed. It never asks questions: a branch whose remote
changed is skipped with a message in the journal, and so is a branch the
remote does not have yet (only `gitdrop push` creates one) and a branch whose
push remote is not a configured remote.

## 4. Clean up

```sh
scripts/sandbox.sh --remove       # unregisters the sandbox and deletes it
rm "$(go env GOPATH)/bin/gitdrop"  # only if you want gitdrop gone too
```

## When something looks wrong

Send:

1. `gitdrop version`
2. the command you ran and its full output
3. `gitdrop queue --json`, and if it is about the count, `gitdrop queue --explain`
   (every commit on the day and why it counts or not)
4. if it is about what gitdrop did with Git: the output of
   `GITDROP_TRACE=1 gitdrop <the same command>`, which logs every Git command
   gitdrop runs.

State lives in `~/.local/state/gitdrop/` (`registry.json`, and
`repos/<id>/queue.json` and `prs.json` per repository) and the config in
`~/.config/gitdrop/config.json`.

## Known limits right now

- A squash-merged pull request's commits count twice until the branch is
  deleted (`gitdrop pr merge N --squash -d` avoids it).
- A rebase keeps each commit's time, so a rebased commit can be dated before
  its new parent; it still leaves only together with that parent.
- In a repository without a remote, entries older than a branch's 50 newest
  commits are marked dropped.
- If your global Git config sets `core.hooksPath`, `gitdrop setup` installs
  the hook in that shared directory, so it guards every repository using it.
- Plain `git commit` (not through gitdrop) is not scheduled; it is counted the
  next time gitdrop runs.
- `push.default=matching` moves only branches with commits to send: a branch
  that is behind, or whose upstream has another name, is left out, where Git
  would try it.
- After a stopped `cherry-pick` of several commits, `--continue` does not
  re-date the remaining copies if they are out of order among themselves.
- In `gitdrop pr diff`, an option whose value is the next argument goes after
  the number or takes `=` (`--diff-filter=M`).
- In a big repository, every branch with commits the remote lacks costs one
  history walk per command; `git maintenance start` keeps a commit-graph that
  makes it about three times faster.
- An amended commit's original still counts while another branch has it.
- A commit pushed and then removed from the remote is remembered by its second
  only, so after a time-zone change it can fall on another day.
- The timer trusts the last fetch: with a push URL that differs from the fetch
  URL, it can create a branch the push URL lacks.
- A failed `gitdrop force` can take a plain commit made in the very same
  second.
