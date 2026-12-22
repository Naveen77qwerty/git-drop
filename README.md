# git-drop

A local-first Git commit scheduler that distributes commits across days, enforces configurable daily limits, and prevents premature pushes.

> Code freely. Schedule intelligently. Push safely.

`git-drop` is a Linux-first, local-first command-line tool. You commit as often as you like; `git-drop` assigns each commit a UTC timestamp so that no day exceeds its limit, and holds back commits scheduled for the future until their time arrives. A transparent queue and push guard keep future-scheduled commits from reaching a remote too early.

It is meant for developers who commit many times a day and want to manage the dates represented in their history and in GitHub contribution activity. It does not require GitHub authentication and should remain useful with GitLab, self-hosted remotes, and offline repositories.

## Status

**Planning / pre-implementation.** This document describes intended behavior; it is not evidence that the commands or safety guarantees have been implemented. See [plan.md](plan.md) for the detailed implementation plan.

## Naming

| Thing | Name |
| --- | --- |
| Executable | `git-drop` |
| Git subcommand | `git drop` (Git runs `git-drop` found on `PATH`) |
| Project / repository / Go module | `gitdrop` / `git-drop` |

## Product principles

1. **Local-first:** no account, hosted service, or network connection is required for scheduling.
2. **Transparent:** every automatic date change is inspectable and recorded.
3. **Safe by default:** preserve original metadata, create recovery information, and refuse ambiguous pushes.
4. **Git-native:** behaves like Git, but every commit also carries a date and time under `git-drop`'s control.
5. **UTC scheduling:** UTC is the canonical scheduling timeline; display timezone is configurable later.
6. **No silent history changes:** changing commit dates rewrites commit objects and changes their IDs, and `git-drop` says so.
7. **You choose on conflict:** when the remote and local history disagree, `git-drop` asks which side to keep rather than deciding for you.

## Scheduling model

- **Daily cap:** the default is **20 commits per UTC day**, chosen because the target user commits many times a day.
- **Configurable at every level:** a global default applies to every repository, and any repository can override it. Precedence: built-in default < global config < repository config < command flag.
- **Any time, any future day:** a commit can be assigned to any UTC date and time in the future, either automatically (the next day with free capacity) or explicitly by the user.
- **Dates:** `git drop commit` runs the real `git commit` with both the author and the committer date set to the allocated UTC time, so the commit is created with its final dates. Nothing is rewritten afterwards and commit IDs never change. To a remote it is simply a commit made at that time. Author name and email are untouched.
- **Counting:** a commit counts against exactly one UTC calendar date, its commit date.
- **Overflow:** while today is under its limit, commits keep their real time. When today is full, git-drop asks you for the date and time; the default is the next day, one hour apart starting at 00:00 UTC, and the day after that if the next day is also full. Without a terminal the default is used. If a limit above 24 cannot fit at one hour apart, the spacing shrinks so the limit is never exceeded.
- **Explicit dates:** a date you choose is used as given or refused if that day is full; it is never silently moved. Dates and times in the past are refused.
- **Force:** `force` bypasses the cap for one commit, is marked as an override in the ledger, and still goes through recovery and push checks.

## Supported workflows (MVP)

- Ordinary, single-parent commits on a named branch, in a non-bare, non-shallow repository.
- No merge, cherry-pick, rebase or amend in progress. Anything else is refused before refs or state change, with an explanation and a safe next step.
- Commits are scheduled by `git drop commit`, which reserves a slot, runs `git commit` with the final dates, and records the result. No commit hooks are used. The managed `pre-push` hook, installed only by `git drop init --local`, guards plain `git push`.
- Commits made with plain `git commit` are not scheduled and cannot be; git-drop notices and records them the next time it runs.
- Existing commits not created through git-drop are not counted against the daily cap.
- Hooks can be bypassed (for example `git commit --no-verify`) or removed. git-drop detects this with `git drop doctor` but cannot prevent it.

## Push guards

- **`git drop push`** computes the safe portion of the current branch (every outgoing commit whose scheduled time has passed, in history order) and pushes exactly that with an explicit refspec. It reports withheld commits and their scheduled UTC times. It refuses ambiguous refspecs, unknown remote state, and non-fast-forward cases it cannot prove safe.
- **`pre-push` hook** is the safety net for a plain `git push`. It inspects every outgoing commit, not just the tip, and rejects the push if any commit is scheduled in the future.

## Planned command overview

### Scheduling commands (MVP)

| Command | Purpose |
| --- | --- |
| `git drop init --global` | Create global config and state directories |
| `git drop init --local` | Register current repository and install managed hooks |
| `git drop status` | Show UTC daily usage and scheduled queue |
| `git drop config list` | Show effective configuration (global and repository) |
| `git drop config set [--global\|--repo] KEY VALUE` | Update a setting, such as `daily_limit` |
| `git drop queue` | Inspect scheduled commits |
| `git drop plan` | Preview future allocation without changing commits |
| `git drop commit [--date YYYY-MM-DD [--at HH:MM]] [git commit options]` | Create a commit scheduled by the daily limit, or on a date and time you choose |
| `git drop force -m MESSAGE` | Create a commit that bypasses the daily cap |
| `git drop push [--all-due]` | Push the safe contiguous portion of the current branch; `--all-due` does this for every registered repository (planned) |
| `git drop doctor` | Diagnose config, state, repository, and hook integration |
| `git drop uninstall` | Remove git-drop integration without deleting user data by default |

### Git-compatible behavior (planned, after the MVP)

The goal is for `git drop` to behave like Git, but local and with time and date control:

- Commands that git-drop does not own (branch, checkout, revert, log, and so on) are intended to pass through to native Git, with git-drop keeping its ledger consistent with whatever Git changed.
- Using plain `git` directly should never corrupt git-drop state; git-drop detects the change and refreshes its view on the next run.
- A single keyword/command (to be named) pushes everything that is due, runs queued local commits and their commands, and applies them on the original remote at the scheduled times.
- If the remote has changes git-drop does not have, it stops and asks you to choose which version to keep: the remote (cloud) version, the local Git version, or the git-drop version. Any conflict is then resolved explicitly.

How each Git command is handled (branches, checkout, revert, rebase, merge, and so on) is **not yet decided**. Each needs its own design and tests before it is supported; unsupported cases will be refused with an explanation instead of guessed at.

### Later: VS Code extension and UI

A VS Code extension and UI that shows the local Git structure (tree and list) side by side with the original remote structure, similar to a graph-style Git history view. It will read the same ledger and state files and is out of scope until the CLI is stable.

## Important limitations

- Git commits are immutable objects. Rewriting dates creates new commit objects and new commit IDs.
- Rewriting commits can invalidate signatures and affect descendant commits, branches, tags, merge topology, and collaborators' clones.
- Plain `git commit` cannot be intercepted to change its date, so only commits made through `git drop commit` are scheduled.
- If the computer is off at a commit's scheduled time nothing is lost: the commit already carries its date, and a later run (planned: a systemd user timer) pushes whatever is due.
- A future-dated commit is still a normal local commit. Git has no built-in concept of a scheduled commit.
- A push guard must inspect every outgoing commit reachable from the pushed ref but not already present at the remote; checking only `HEAD` is insufficient.
- Hooks can be bypassed or removed (for example with `--no-verify`), so local enforcement cannot stop a deliberate bypass.
- GitHub contribution display has eligibility rules beyond timestamps, including commit email association and repository/branch eligibility. `git-drop` cannot promise a contribution square will appear.
- The first release limits supported commit workflows to ordinary single-parent commits on a named branch and refuses operations it cannot safely reason about.

## Development approach

Build in small, reviewable milestones. Before implementing a feature, inspect the repository and existing code, write tests for the intended behavior, implement only the agreed scope, run formatting and tests, and document limitations. Never rewrite a user's history or modify hooks without explicit initialization and a recoverable plan.

## Planned technology

- Go 1.24 or newer (see `go.mod`)
- Git 2.31 or newer at runtime
- Cobra CLI
- Native Git executable (`git` subprocesses; do not reimplement Git object/ref operations)
- JSON configuration and ledger for the initial MVP
- Linux file locking and atomic file replacement
- Go standard testing package

## License

See [LICENSE](LICENSE).
