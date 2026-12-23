# gitdrop

Git with a clock: a local-first wrapper that schedules commit timestamps, tracks each branch's outgoing commits in FIFO order, and pushes only the due prefix.

`gitdrop` is intended to sit in front of Git during local work. Git remains the source of truth for commits, refs, branches, merges, and remotes. gitdrop adds a per-repository schedule and queue around the Git commands that create or move commits. Other Git commands are passed to the native `git` executable.

> Code freely. Schedule intelligently. Push safely.

## Project status

**Working CLI prototype.** The project has an executable, local JSON state, scheduling and queue logic, Git command wrappers, local pull requests, and integration scenarios that use real temporary Git repositories. It is early software: the command surface and scheduling policy are still being exercised and may change.

Implemented command families:

- `gitdrop commit`, `force`, and `revert`
- `gitdrop merge`, `rebase`, `cherry-pick`, and `pull`
- `gitdrop pr` for local pull request records and merges
- `gitdrop queue`, `plan`, `push`, and `limit`
- `gitdrop setup`, `doctor`, and `uninstall`
- passthrough for other Git commands, plus the explicit `gitdrop git <args...>` escape hatch

## Install and run from source

Requirements: Go 1.25 or newer and Git 2.41 or newer (gitdrop counts commits with `git log --since-as-filter` and merges pull requests with `git merge-tree --write-tree`). The prototype is developed and tested on Linux.

```sh
go install ./cmd/gitdrop
gitdrop version
```

`go install` puts the binary in `$(go env GOPATH)/bin`; make sure that is on `PATH`. `gitdrop version` names the commit the binary was built from. Use `gitdrop <command>` as shown here; the product command is one word.

**To try it by hand, follow [TESTING.md](TESTING.md):** `scripts/sandbox.sh` makes a throwaway repository with a local stand-in for GitHub, and the checklist says what to type and what you should see.

Set up a repository:

```sh
cd path/to/repository
gitdrop setup
gitdrop limit
gitdrop queue
```

The first gitdrop command in a repository also registers it in the user's state. `setup` installs a pre-push guard unless `--no-hook` is supplied. Existing hooks are left untouched.

## How the schedule works

- The default limit is **20 counted commits per UTC day per repository**. `gitdrop limit N` sets the current repository's limit. `gitdrop limit --global N` changes the default for repositories without an override. `gitdrop limit --unset` removes the current repository's override.
- When today's repository count is below the limit, a normal `gitdrop commit` uses the current time. Once the day is full, it assigns a future slot on the next day with room. The interactive prompt lets you choose a date and time; in noninteractive use, gitdrop selects the next available slot.
- `gitdrop commit --date YYYY-MM-DD --at HH:MM[:SS]` requests an exact UTC slot. A full date or a time in the past is refused instead of silently moved.
- Scheduled slots are ordered by branch ancestry: a child commit cannot be earlier than its parent. The FIFO push queue also stops at the first commit that is not due.
- A scheduled commit is created with its final author and committer dates. No later amend is needed just to schedule it, so the initial commit ID stays stable.
- The repository's commit history is reconciled with gitdrop's local queue. Amend, rebase, reset, cherry-pick, and other Git operations can change commit IDs or ancestry; gitdrop tries to follow those changes using commit metadata and the current graph. Ambiguous matching can produce duplicate or missing queue entries, so inspect `gitdrop queue` after history rewrites.
- `gitdrop force` creates a commit at the current time or the supplied `--date`/`--at` without consuming the daily limit. The queue marks it as forced. It still follows branch FIFO order and push due-time checks.
- Merge commits do not consume the daily commit limit. Their committer date is kept at or after both parent histories so a merge cannot move a branch tip ahead of a scheduled parent.
- Fixup and squash commits retain their real timestamps and are excluded from the daily count. After they are squashed/rebased, the resulting commits are reconciled from the Git history.

## Commands

### Commits and branch operations

```sh
gitdrop commit -m "Add feature"
gitdrop commit --date 2026-12-28 --at 14:30 -m "Schedule later"
gitdrop commit --amend --no-edit
gitdrop commit --fixup HEAD
gitdrop force -m "Override today's cap"
gitdrop merge feature
gitdrop rebase main
gitdrop cherry-pick <commit>
gitdrop revert <commit>
gitdrop pull
```

These commands run native Git with gitdrop's time and queue behavior. Git options are passed through where supported. `gitdrop commit` refuses Git's own `--date` and `--reset-author`, because they conflict with the scheduler; use gitdrop's `--date` and `--at` instead. `--amend` keeps the existing scheduled timestamp unless an explicit gitdrop date is supplied. `--fixup` and `--squash` are not counted as lasting commits.

Merge, rebase, cherry-pick, revert, and pull retain their Git operation semantics. On conflicts, resolve files and use the corresponding gitdrop command with Git's `--continue` or `--abort` option. Rebase replayed commits retain their author dates, and queue reconciliation associates rewritten IDs with previous entries where possible.

### Queue and push

```sh
gitdrop queue
gitdrop queue --all
gitdrop queue --json
gitdrop plan 8
gitdrop push
gitdrop push --all
gitdrop push --all-due
```

Queue states:

- **ready**: `gitdrop push` sends it now: it is due, everything before it is due, and it is on (or behind) the newest due commit of the branch's own first-parent history.
- **waiting**: its scheduled time is in the future.
- **blocked**: due now, but stuck behind a waiting commit. A branch only moves along its own first-parent history, so a merged-in commit that is due waits for its merge commit.

`gitdrop push` pushes the longest due prefix of the selected branch using an explicit refspec. `--all` checks every local branch in the current repository; `--all-due` checks all registered repositories. It never pushes a later child around an earlier waiting parent. `--dry-run` shows the native Git push without updating the remote.

The pre-push hook installed by `gitdrop setup` checks every ref update and the commits that update would introduce. A normal `git push` is rejected if it would send a future-dated commit. `git push --no-verify`, removal of the hook, another clone, or another machine can bypass local enforcement.

### Local pull requests

`gitdrop pr` stores pull request records locally; it does not create a GitHub/GitLab pull request or contact a hosting service.

```sh
gitdrop pr create --base main --title "Add feature"
gitdrop pr list
gitdrop pr view 1
gitdrop pr diff 1
gitdrop pr comment 1 -m "Please review the error path"
gitdrop pr merge 1              # or --squash / --rebase; -d deletes the branch
```

The local PR workflow can propose, inspect, comment on, close/reopen, checkout, and merge branch changes. Its merge methods are merge, squash, and rebase. A conflict is surfaced for local resolution; the original branches and commits remain available for inspection.

### Setup and diagnostics

```sh
gitdrop setup [--no-hook]
gitdrop doctor
gitdrop uninstall [--purge]
```

`setup` registers the repository and optionally installs a managed pre-push hook. It refuses to overwrite a hook it did not create. `uninstall` removes gitdrop's hook and registration; queue history, local PR data, and per-repository settings are retained unless `--purge` is explicitly given.

### Git passthrough

```sh
gitdrop status
gitdrop checkout -b feature
gitdrop log --oneline --graph --all
gitdrop git commit -m "Use plain Git explicitly"
gitdrop -C ../other-repo status
```

Commands gitdrop does not own are passed to Git with the process's input/output streams and exit status. `gitdrop git` always bypasses gitdrop routing, even when the next command name is one gitdrop handles. Git aliases that resolve to a gitdrop-owned command are refused when they would silently bypass scheduling.

## State and privacy

Config, repository registrations, queue metadata, and local PR records are stored in the current user's XDG config/state directories (with home-directory fallbacks). The environment variables `GITDROP_CONFIG` and `GITDROP_STATE` can override these paths, which is useful for tests and isolated setups. No GitHub credentials are stored or required.

The repository's `.git` directory remains the source for branches, commits, remotes, and merge state. gitdrop does not copy the repository into a second object store. Local PR comments and metadata live in gitdrop's state and are not uploaded.

## Boundaries and risks

- A future-dated commit is an ordinary Git commit, not a timer job. The commit exists locally immediately; only the push queue waits until its time.
- The queue is local to one machine. Two clones can independently allocate slots for the same repository and exceed a combined cross-machine cap.
- Git history rewrites change commit IDs. Signatures can be invalidated; descendants, branches, tags, and collaborators may need coordination. gitdrop does not rewrite history merely to schedule a new commit, but native amend/rebase/squash operations still have normal Git consequences.
- Commit-date reconciliation can be ambiguous when history is heavily rewritten or commits share metadata. Review queue output after a rebase, reset, or amend.
- Local pull requests are local records. A push to a remote does not automatically create or update a hosting-provider PR.
- GitHub contribution display has rules beyond timestamps, including email association, repository and branch eligibility, and provider processing. gitdrop cannot promise a contribution will appear.
- Hooks are a safety layer, not a security boundary. A user can bypass them, and state is not coordinated between clones.
- Remote changes are handled by Git's normal fetch/pull/merge/rebase behavior. gitdrop does not yet provide a separate cloud/local conflict chooser; use Git's conflict resolution and inspect the resulting queue.
- VS Code extension and graph/tree UI are later work. The queue JSON is intended to support editor integrations, but no extension is included yet.

## Development and testing

```sh
go test ./...
go test -race ./...
go vet ./...
```

The CLI integration tests are the scenario scripts in `internal/cli/testdata/script/`. Each is a readable story (the commands someone types and what they must see) run against temporary repositories and local bare remotes. To debug one:

```sh
go test ./internal/cli -run 'TestScripts/push_fifo' -v -testwork
```

`-v` prints every command with its output; `-testwork` keeps the working directory so you can inspect the repositories.

Two environment variables help when debugging by hand:

- `GITDROP_NOW=2026-12-31T12:00:00Z` fixes gitdrop's clock (RFC 3339), for example to push commits scheduled for later without waiting. For testing only; `doctor` warns while it is set.
- `GITDROP_TRACE=1` logs every Git command gitdrop runs, with its duration, to stderr.

See [plan.md](plan.md) for the implementation map and [LICENSE](LICENSE) for licensing.
