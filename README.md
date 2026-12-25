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

[COMMANDS.md](COMMANDS.md) is the command guide: every command, when and how to use it, its edge cases, and when it refuses, each checked against plain Git. [REFERENCE.md](REFERENCE.md) has the details: the files gitdrop keeps, what each Git workflow does under it, recovery, and troubleshooting.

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

- The default limit is **20 counted commits per day per repository**. `gitdrop limit N` sets the current repository's limit. `gitdrop limit --global N` changes the default for repositories without an override. `gitdrop limit --unset` removes the current repository's override.
- **Days run in one time zone**, UTC unless you pick another: `gitdrop limit --timezone Asia/Kolkata` (any IANA name; it applies to every repository, and `gitdrop setup` names your system zone if it differs). The zone decides "today", where 00:00 falls for overflow slots, the offset written into the commits gitdrop dates (`+0530`), and how times are shown (`2026-12-23 02:00 +0530`).
- **A commit counts on the date its own timestamp shows**, which is how GitHub places commits on the contribution graph. A plain `git commit` made on a machine whose clock says `+0530` counts on its `+0530` date even when gitdrop's zone is UTC. Changing the zone never moves commits already made; it only affects new ones.
- **Daylight saving:** overflow slots skip wall-clock times that do not exist (the hour the clocks jump over); a time that happens twice takes the earlier one. An explicit `--at` in the skipped hour is refused, never moved.
- When today's repository count is below the limit, a normal `gitdrop commit` uses the current time. Once the day is full, it assigns a future slot on the next day with room. The interactive prompt lets you choose a date and time (Enter or `y` accepts the offer); in noninteractive use, gitdrop selects the next available slot.
- `gitdrop commit --date YYYY-MM-DD --at HH:MM[:SS]` requests an exact slot, as a date and wall-clock time in the configured zone. A full date, a time in the past, or a time another commit already has is refused instead of silently moved. (A commit's author second is how gitdrop finds it again, so no two commits share one.)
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
gitdrop queue --explain [YYYY-MM-DD]
gitdrop plan 8
gitdrop push
gitdrop push --all
gitdrop push --all-due
```

Queue states:

- **ready**: `gitdrop push` sends it now: it is due, everything before it is due, and it is on (or behind) the newest due commit of the branch's own first-parent history.
- **waiting**: its scheduled time is in the future.
- **blocked**: due now, but stuck behind a waiting commit. A branch only moves along its own first-parent history, so a merged-in commit that is due waits for its merge commit.

`gitdrop push` pushes the longest due prefix of the selected branch using an explicit refspec. `--all` checks every local branch in the current repository; `--all-due` checks all registered repositories, and pushes only to remote branches that already exist (a new branch waits for your first `gitdrop push`). It never pushes a later child around an earlier waiting parent. `--dry-run` shows the native Git push without updating the remote.

Pushes that are not of local branches (a tag, `--tags`, `--delete`, `--mirror`, `--prune`, `--atomic`, a `<src>:<dst>` refspec) run as `git push`, where the pre-push guard checks every commit they would send; gitdrop refuses them when the guard is not installed or `--no-verify` would skip it. Several branch names (`gitdrop push origin main feature`) and `HEAD` stay in the queue, and `--follow-tags` sends only the annotated tags on the commits that leave. A `+<ref>` refspec is refused like `--force`. The push goes where `git push` would: `branch.<name>.pushRemote` and `remote.pushDefault` are followed (the queue then measures against the fork), and with `remote.<name>.push` refspecs set the push runs as `git push`. A branch you name goes to its own name (`gitdrop push origin feature`), and `-u` makes that its upstream. Git's other push options (`--porcelain`, `--progress`, `--signed`, ...) are passed through.

A branch is pushed to its upstream only when the upstream has the same name, as with Git's default `push.default=simple`. A branch made with `git switch -c feature origin/main` tracks `origin/main`, so `gitdrop push` refuses rather than put feature work on `main`. Run `git branch --unset-upstream feature`, then `gitdrop push -u`, to push it as `origin/feature`. With `git config push.default upstream`, it pushes into the upstream on purpose. The other modes work as with `git push` too: `current` pushes to the branch's own name, `matching` pushes every branch the remote already has, and `nothing` refuses a push that names no branch.

**When the remote has commits you don't** (a teammate pushed, or you amended or rebased commits you had already pushed), a push can't be a fast-forward. gitdrop shows both sides and asks which version wins:

| Choice | Flag | What happens |
|---|---|---|
| yours on top (gitdrop's version) | `--rebase` | your commits are replayed onto the remote's, keeping their scheduled times, then the due ones are pushed |
| both | `--merge` | the remote's commits are merged in; the merge commit is dated after your newest commit, so it waits with them |
| the remote's (cloud version) | `--keep-remote` | your branch is reset to the remote; your commits are saved as `refs/gitdrop/kept/<branch>-<time>` (`git branch <name> <ref>` brings them back) |
| yours only (local Git version) | `--force-with-lease` | the remote branch is replaced with your due commits; theirs leave the remote |

Without a terminal gitdrop refuses and names these flags. `--rebase` and `--merge` work on the current branch. If the remote rejects a push because it changed since your last fetch, gitdrop fetches and treats it the same way. Amending a commit that is already pushed prints a warning first.

The pre-push hook installed by `gitdrop setup` checks every ref update and the commits that update would introduce. A normal `git push` is rejected if it would send a future-dated commit. On a push to a URL, or to a remote never fetched, nothing says what the remote already has, so the guard checks only your own commits there (author or committer, after `.mailmap`): a teammate's wrong clock cannot block you. `git push --no-verify`, removal of the hook, another clone, or another machine can bypass local enforcement.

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
gitdrop setup [--no-hook] [--force-hooks]
gitdrop setup --global [--timer | --no-timer]
gitdrop doctor
gitdrop uninstall [--purge [--yes]] [--force-hooks]
gitdrop uninstall --global
```

`setup` registers the repository and optionally installs a managed pre-push hook. It refuses to overwrite a hook it did not create, and never replaces or removes a symbolic link. The hook's last line is a checksum of the rest. If you edit gitdrop's hook, `setup` will not replace it and `uninstall` will not remove it unless you pass `--force-hooks`; a forced replace keeps your version as `pre-push.gitdrop-backup-<time>`. `uninstall` removes gitdrop's hook and registration (it also looks where `setup` put the hook if `core.hooksPath` changed since, as Husky does); queue history, local PR data, and per-repository settings are retained unless `--purge` is explicitly given. `--purge` asks first; without a terminal it needs `--yes`. `doctor` also reports an edited or non-executable hook, a state directory other users can read, and commits kept by `push --keep-remote`.

`gitdrop queue --explain [DATE]` shows how a day was counted. It lists each commit on that day: its time with offset, its author, and why it counts or not (counted, a copy counted once, fixup, forced, another author, remembered by the queue, reserved).

**Catch-up timer.** A scheduled commit already carries its final date, so a machine that was off only has to catch up on *pushing*. `gitdrop setup --global` (run anywhere) creates gitdrop's config if it is missing and offers a systemd user timer: every hour it runs `gitdrop push --all-due`, and `Persistent=true` makes systemd run a missed hour once after boot or login. `--timer` installs it without asking. `gitdrop uninstall --global` removes it, and `doctor` checks it. The timer pushes only what is due and only fast-forwards: a branch whose remote changed is left for you, and so is a branch whose remote branch was deleted (a merged pull request), which `queue` marks `(gone)`. It never creates a remote branch: a branch you never pushed, or a fork branch deleted after its merge, waits for an explicit `gitdrop push`. A branch whose push remote is not a configured remote (a typo, a URL) is skipped with one line, and a run that hangs is stopped after 30 minutes. It runs outside your shell, so pushes must not need a prompt. HTTPS with a credential helper works, and so does SSH with a key that has no passphrase. For a key in ssh-agent, run `systemctl --user import-environment SSH_AUTH_SOCK` at login. Without systemd, run `gitdrop push --all-due` hourly from cron.

### Git passthrough

```sh
gitdrop status
gitdrop checkout -b feature
gitdrop log --oneline --graph --all
gitdrop git commit -m "Use plain Git explicitly"
gitdrop -C ../other-repo status
gitdrop -C ../other-repo commit -m "works for gitdrop's own commands too"
```

Commands gitdrop does not own are passed to Git with the process's input/output streams and exit status. Before gitdrop's own commands only `-C <path>` is accepted; other global options would not reach the Git commands gitdrop runs. [COMMANDS.md](COMMANDS.md) goes through every command's edge cases and what was checked against plain Git. `gitdrop git` always bypasses gitdrop routing, even when the next command name is one gitdrop handles. Git aliases that resolve to a gitdrop-owned command are refused when they would silently bypass scheduling.

`stash`, `am` and `commit-tree` are passed through unchanged. A stash is not on a branch, so it is never counted or pushed. `am` keeps each patch's original author and date, so applying other people's patches does not use your days. `git am --ignore-date` dates the commits "now": they count, but they are not scheduled, so they can take today over the limit. The same is true of any commit made with plain Git. Plain commits are always counted from the repository, but only `gitdrop commit` (and the wrapped commands) keeps a day under its limit.

**Signing.** `gitdrop commit -S` and `-s` work: the dates are fixed before Git creates the commit, so the signature covers the final dates, and nothing is re-signed later. Signing needs your key at commit time (a running `gpg-agent`, or an SSH signing key), exactly as with Git. That includes a commit scheduled for next week: it is signed now, not when it is pushed.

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
- When the remote has commits you lack, `gitdrop push` makes you choose (yours on top, merge, keep theirs, or overwrite). A rebase or merge can still stop on a conflict, which you resolve with Git as usual.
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

Longer checks (all use temporary repositories; none touch your own state):

```sh
go test ./internal/cli -run TestRandomHistories          # seeds 1-3, 60 steps each
GITDROP_RANDOM_SEEDS=10 GITDROP_RANDOM_STEPS=200 go test ./internal/cli -run TestRandomHistories -timeout 30m
GITDROP_RANDOM_SEED=1017 GITDROP_RANDOM_STEPS=200 go test ./internal/cli -run TestRandomHistories   # one seed
go test ./internal/cli -run TestConcurrent               # several processes commit at once
go test ./internal/gitargs -run '^$' -fuzz FuzzParseCommitAgreesWithGit -fuzztime 5m
GOCOVERDIR=$(mktemp -d) go test -coverpkg=./... -coverprofile=cover.out ./...
```

- **Random histories** drive commits, amends, rebases, merges, resets, pushes and a teammate's pushes against an independent model of the rules. A failure prints its seed: run that seed alone, with the same `GITDROP_RANDOM_STEPS`, to replay it. Seeds run one after another, so for many seeds start one process per seed (the 64-seed runs in [RELEASE_NOTES.md](RELEASE_NOTES.md) ran ten or more at a time).
- **The concurrency tests** start several worktrees committing at once and check that the shared limit holds, and that commands starting together in a new repository agree on one ID.
- **The fuzz test** feeds random `commit` command lines to gitdrop's parser and to `git commit`, and fails when they disagree.
- **Coverage:** set `GOCOVERDIR`, or the gitdrop processes the tests start print a warning that breaks their output.
- **Git as the judge:** `TestGitCompat` runs every scenario as `git` and as `gitdrop` and compares the results; [COMMANDS.md](COMMANDS.md#how-this-guide-was-checked) shows how to run it against a real GitHub repository.

Two environment variables help when debugging by hand:

- `GITDROP_NOW=2026-12-31T12:00:00Z` fixes gitdrop's clock (RFC 3339), for example to push commits scheduled for later without waiting. For testing only; `doctor` warns while it is set.
- `GITDROP_TRACE=1` logs every Git command gitdrop runs, with its duration, to stderr.

See [plan.md](plan.md) for the implementation map and [LICENSE](LICENSE) for licensing.
