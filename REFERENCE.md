# gitdrop reference

The README explains what gitdrop does. This page is for when you need the details: which files it keeps, what each Git workflow does under gitdrop, how to recover, and what to do when something looks wrong.

## Files gitdrop keeps

### Config

`config.json` lives in `$GITDROP_CONFIG`, else `$XDG_CONFIG_HOME/gitdrop`, else `~/.config/gitdrop`. It is written only by `gitdrop limit` and `gitdrop setup --global`.

```json
{
  "schema_version": 1,
  "daily_limit": 20,
  "timezone": "Asia/Kolkata",
  "repositories": {
    "3f6c…": { "root": "/home/you/code/app", "daily_limit": 5 }
  }
}
```

Repositories are keyed by their `gitdrop.id`, not their path, so an override follows a repository you move. Unknown fields are refused on purpose, so a typo cannot silently fall back to a default. `timezone` must be an IANA name; `Local` is refused, because a day must mean the same thing on every machine.

### State

The state lives in `$GITDROP_STATE`, else `$XDG_STATE_HOME/gitdrop`, else `~/.local/state/gitdrop`. Directories are `0700` and files `0600`.

| File | What it holds | If it is lost |
|---|---|---|
| `lock` | Empty. A running command holds an OS lock on it. | Nothing. The OS releases the lock when the process ends, so there is never a stale lock to delete. |
| `registry.json` | Registered repositories: id, last known root, hook path. `push --all-due` and the timer walk this list. | Repositories re-register on their next gitdrop command. The timer skips them until then. |
| `repos/<id>/queue.json` | Every commit gitdrop has seen leave this clone. Each entry has its sequence number, kind (commit, force, fixup, merge, …), state (reserved, queued, pushed, dropped, canceled), key, scheduled time, and whether it was forced. | Mostly rebuilt from Git on the next run: commits are counted from the repository, not from this file. **Lost:** forced marks (forced commits start counting) and the labels shown in `queue`. |
| `repos/<id>/prs.json` | Local pull requests, their comments and merges. | **Lost for good.** This is the one file Git cannot rebuild. |
| `repos/<id>/reservations/<seq>.lock` | Held while a `gitdrop commit` runs (Git, its editor, its hooks). | Nothing; it only exists during a commit. |

**Backup:** copy the whole state directory while no gitdrop command runs. **Restore:** put it back. The next command reconciles it with Git.

### In each repository

- `gitdrop.id` in `.git/config`: a random id. Linked worktrees share it, so they share one queue and one limit. A copy made with `cp -r` starts with the original's id, but gets its own the first time gitdrop runs in it (gitdrop sees that the original still holds the repository elsewhere). From then on the copy is a repository of its own, with its own queue and the default limit.
- `hooks/pre-push` (or wherever `core.hooksPath` points): the guard. It ends with a checksum line; see README, "Setup and diagnostics".
- `refs/gitdrop/kept/<branch>-<time>`: your commits, saved by `push --keep-remote`. They are not on a branch, so they don't count and are never pushed. `doctor` lists them.

### systemd (only with the catch-up timer)

`gitdrop-push.service` and `gitdrop-push.timer` in `$XDG_CONFIG_HOME/systemd/user`. Both start with a marker line. gitdrop never touches a unit without it.

## Git workflows under gitdrop

| You do | What happens |
|---|---|
| `gitdrop commit` | Scheduled and counted. Today if there is room, else the next day with room (asked at a terminal). |
| `gitdrop commit --amend` | Keeps the author date, so the commit stays on its day and the count does not change. With `--date`, it moves the commit and counts it on the new day. Amending a pushed commit warns first. |
| `--fixup` / `--squash` | Real time, never counted. |
| `gitdrop force` | Not counted, but still held back until its time. |
| `-C` / `-c` | Reuses the message and author, not the date: scheduled like any commit. |
| `-S` / `-s` | Works. The signature covers the final dates, and the key is needed at commit time. |
| plain `git commit` (also IDE buttons) | Counted (gitdrop counts from the repository), **not scheduled**, so it can take a day over the limit. The hook still holds it back if it is dated in the future. |
| `gitdrop merge`, `gitdrop pull` | The merge commit is dated now, or just after the later side if that side is scheduled later. It never counts. Merge commits a pull brings in from the remote are not recorded as yours. |
| `gitdrop rebase`, `pull --rebase` | Commits keep their author dates (so each counts once). `gitdrop rebase` also keeps the committer date equal to the author date, unless you pass `--no-committer-date-is-author-date`; a commit scheduled for later is held either way. An up-to-date rebase changes nothing. `rebase --ignore-date` is refused: it would date every replayed commit now. |
| `gitdrop cherry-pick` | The copy keeps the author date, so a commit and its copy count once. Several picks out of date order get a committer date late enough that no copy comes before its parent. |
| `gitdrop revert` | Each revert commit gets its own slot. A range is reverted one commit at a time. A `gitdrop commit` that finishes a conflicted revert, or follows `revert -n`, takes a slot too. |
| `git am`, `git stash`, `git commit-tree` | Passed through. `am --ignore-date` behaves like a plain commit. |
| `git reset`, deleting a branch | Commits that leave every branch and remote ref stop counting. Their queue entries are marked dropped. |
| linked worktrees | One repository: one id, one queue, one limit. |
| shallow clone | `gitdrop commit` refuses until `git fetch --unshallow`, because the count would be incomplete. |
| detached HEAD | `gitdrop commit` refuses: the commit would be on no branch's queue. `gitdrop git commit` is plain Git. |
| tags, `--tags`, `--delete`, refspecs | `gitdrop push` runs them as `git push`; the hook refuses any that would send a future commit. Without the hook, or with `--no-verify`, gitdrop refuses them. |
| `remote.pushDefault`, `branch.<name>.pushRemote`, `remote.<name>.push` | Followed, as by `git push`: a fork workflow pushes to the fork, and the queue measures against the fork. |
| `push.default` (`simple`, `current`, `upstream`, `matching`, `nothing`) | Followed, as by `git push`, for a push that names no branch (COMMANDS.md, "push"). |
| `git push` to a URL, or to a remote never fetched | The hook checks only your own commits there (author or committer, after `.mailmap`): nothing says what that remote already has, and a teammate's wrong clock must not block you. |
| `gitdrop -C <path> <command>` | Works. Other global options (`-c`, `--git-dir`) are refused before gitdrop's own commands. |
| `gitdrop push --force`, `gitdrop push origin +main` | Refused. Use `--force-with-lease`. |
| a branch whose upstream has another name (`git switch -c feature origin/main`) | `push` refuses, like Git's default, so feature work never lands on `main`. `push --all` sends it to `origin/feature`, as `git push --all` does; the timer waits until `origin/feature` exists. `git branch --unset-upstream feature`, then `gitdrop push -u`, pushes it as `origin/feature`. |
| a branch behind its remote branch | `push` refuses, as Git rejects it; `gitdrop pull` first. `--all` and the timer pass it by. |
| a commit of yours scheduled for later that is on another remote branch (a stale ref, another remote) | It still waits: moving a branch to it would publish it there. |
| `gitdrop push origin feature` | Goes to `origin/feature`, whatever `feature`'s upstream is, as in Git. `-u` makes that the upstream. |
| a branch whose remote branch was deleted (a merged pull request, then `fetch --prune`) | `queue` shows it `(gone)`. The timer (`push --all-due`) skips it; an explicit push re-creates it. |
| a branch you never pushed | The timer leaves it alone (`does not exist yet; not pushed`): only `gitdrop push` creates a remote branch. After that first push the timer takes over. |
| the remote has commits you lack | `push` asks: yours on top, merge, keep theirs, or overwrite (README, "Queue and push"). |
| your own pre-push hook | `setup` leaves it alone and asks you to add `gitdrop __pre-push "$@" || exit 1` to it, or to run `setup --no-hook`. |
| `git push --no-verify`, another clone, another machine, a client without hooks | **Not guarded.** The hook is a local safety net, not an enforcement point. |

## Recovery

**gitdrop was killed during a commit.** Nothing to do. The next gitdrop command finds the commit by its reserved author second and records it, or cancels the reservation if no commit was made. While Git or its editor is still running, the slot stays held.

**A commit failed** (a hook refused it, the message was empty, Git hit an error). The slot it held is released at once, so the next commit can take it. If another terminal committed while this one's editor was open, that commit keeps its own entry: gitdrop takes a commit as this one's only if it carries the reserved author time.

**"another gitdrop command is still running".** A live process holds the lock. Find it with `pgrep -a gitdrop`. It may be a timer run that is still pushing. (An editor left open does not hold it: a `gitdrop commit` waiting in its editor holds only its own slot.) The lock goes away when that process ends. There is no lock file to delete.

**A commit got the wrong time.** If it is the newest commit and not pushed:

```sh
gitdrop commit --amend --no-edit --date 2026-12-31 --at 09:00
```

To bring it forward to today, `--date` today works if today has room. Older commits: `gitdrop rebase -i`, then amend each one at its stop.

**Push something before its time.** gitdrop does not do that by design. `gitdrop git push --no-verify` is plain Git and skips the guard, so the remote then holds a future-dated commit.

**Get back commits saved by `--keep-remote`:**

```sh
git for-each-ref refs/gitdrop/kept/          # list them
git branch rescued refs/gitdrop/kept/main-20261223-101500
git update-ref -d refs/gitdrop/kept/main-20261223-101500   # when done
```

**`queue.json` is damaged.** gitdrop names the file in its error. Move it aside (`mv queue.json queue.json.bad`); the next command rebuilds the queue from Git. Forced marks are lost, so forced commits will count.

**Remove gitdrop completely:**

```sh
gitdrop uninstall --purge --yes     # in each repository: hook, registration, state
gitdrop uninstall --global          # the catch-up timer
rm -r ~/.config/gitdrop ~/.local/state/gitdrop
```

Commits are never touched. Scheduled commits keep their dates, and plain `git push` sends them whenever you like once the hook is gone.

## When something looks wrong

| Symptom | Cause and fix |
|---|---|
| A push from an IDE, a GUI or the catch-up timer fails with `gitdrop: not found` | The hook was written by a gitdrop from before 2026-12-24, which ran `gitdrop` from PATH only; the timer's PATH (systemd's) and a GUI's often lack `~/go/bin`. The push is refused (the guard fails closed). Run `gitdrop setup` in the repository again: the new hook falls back to gitdrop's full path. A hook you wrote yourself needs the full path in its `gitdrop __pre-push` line. |
| `doctor`: "the pre-push hook … was changed since gitdrop wrote it" | Someone edited it. Check that it still runs `gitdrop __pre-push`, or `gitdrop setup --force-hooks` to restore gitdrop's (yours is kept as a backup). |
| `invalid config …` | The message names the file and the field. Unknown fields are refused on purpose. |
| A commit you just made shows as waiting for a second | A commit is dated at least one second after the commit it builds on, so a second commit made within the same second is dated one second ahead. It is due a moment later. |
| The count looks wrong | `gitdrop queue --explain [DATE]` lists every commit on the day and why it counts or not. A commit falls on the date its own offset shows: a `+0530` commit made at 01:00 counts on that date even if your zone is UTC. |
| Times show in the wrong zone | `gitdrop limit --timezone <IANA name>`. |
| The timer pushed nothing | `journalctl --user -u gitdrop-push.service`. Usually credentials (the timer cannot answer prompts; README, "Catch-up timer") or a branch whose remote changed. That branch is left for you to resolve with `gitdrop push`. The journal also names branches the timer skips on purpose: one the remote does not have yet (`does not exist yet`; push it once yourself), one whose remote branch is gone, and one whose push remote is not a configured remote. |
| `commit`: "requested time is taken by another commit" | Another commit of the repository (maybe from another worktree) already has that exact second, and the second is how gitdrop finds a commit again. Pick another time, or give `--date` alone for the next free slot. |
| `push`: "has commits that main does not" | The remote moved, or you amended or rebased pushed commits. Run `gitdrop push` at a terminal to choose, or pass `--rebase`, `--merge`, `--keep-remote` or `--force-with-lease`. |
| Every command takes a second or more in a big repository | Each command walks the history of every local branch that has commits the remote lacks (a branch the remote already has costs nothing). Without a commit-graph that walk is slow. In a test with 20,000 commits, 300 remote branches and 20 branches ahead, `gitdrop queue` took 1.6 s, and 0.5 s after `git commit-graph write --reachable`. `git maintenance start` keeps the graph current. |

`GITDROP_TRACE=1 gitdrop <command>` logs every Git command gitdrop runs, with its duration.
