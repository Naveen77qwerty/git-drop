# gitdrop

Git with a clock. A local-first wrapper around Git that spreads your commits across days, enforces configurable daily limits, and keeps future-dated commits from being pushed early.

> Code freely. Schedule intelligently. Push safely.

`gitdrop` works like `git`: any Git command you type after it runs as normal (`gitdrop log`, `gitdrop checkout -b feature`, `gitdrop rebase main`). The exceptions are the commands that involve time. When you commit with `gitdrop commit`, it gives the commit a UTC date and time so that no day exceeds its limit, and when you push with `gitdrop push`, it holds back anything dated in the future until its time arrives.

It is meant for developers who commit many times a day and want to manage the dates represented in their history and in GitHub contribution activity. It does not require GitHub authentication and should remain useful with GitLab, self-hosted remotes, and offline repositories.

## Status

**Early implementation.** This document describes intended behavior. What exists today:

- `gitdrop <any git command>` passes through to Git with its streams, output and exit status (`gitdrop log`, `gitdrop -C dir status`, ...).
- `gitdrop version`.
- Internals that the commands will use: configuration and state storage, Git repository inspection, and the scheduling rules.

Everything else below is planned; `gitdrop commit`, `push` and the other gitdrop commands currently say they are not available yet rather than falling back to plain Git. See [plan.md](plan.md) for the detailed implementation plan.

## Naming

| Thing | Name |
| --- | --- |
| Executable and command | `gitdrop` |
| Repository | `git-drop` |
| Go module | `github.com/Naveen77qwerty/git-drop` |

## Product principles

1. **Local-first:** no account, hosted service, or network connection is required for scheduling.
2. **Git first:** gitdrop behaves like Git. Anything it does not need to handle is passed to Git unchanged.
3. **Transparent:** every scheduling decision is inspectable and recorded.
4. **Safe by default:** refuse ambiguous pushes, create recovery information, never lose a commit.
5. **UTC scheduling:** UTC is the canonical scheduling timeline; display timezone is configurable later.
6. **You choose on conflict:** when the remote and local history disagree, gitdrop asks which side to keep rather than deciding for you.

## Scheduling model

- **Daily cap:** the default is **20 commits per UTC day**, per repository.
- **Configurable at every level:** a global default applies to every repository, and any repository can override it. Precedence: built-in default < global config < repository config < command flag.
- **Any time, any future day:** a commit can be assigned to any UTC date and time in the future, automatically (the next day with free capacity) or explicitly by you.
- **Dates:** `gitdrop commit` runs the real `git commit` with both the author and the committer date set to the allocated UTC time, so the commit is created with its final dates. Nothing is rewritten afterwards and commit IDs never change. To a remote it is simply a commit made at that time.
- **Counting comes from the repository, not a separate tally.** The number of commits on a day is read from the commits actually in the repository (yours, non-merge, by author date), plus reservations in progress. So amending, resetting, rebasing or squashing automatically keeps the count right, and commits made with plain `git` are counted the next time you run a gitdrop command.
- **Overflow:** while today is under its limit, commits keep their real time. When today is full, gitdrop asks you for the date and time; the default is the next day, one hour apart starting at 00:00 UTC, and the day after that if the next day is also full. Without a terminal the default is used. If a limit above 24 cannot fit at one hour apart, the spacing shrinks so the limit is never exceeded.
- **Explicit dates:** a date you choose is used as given or refused if that day is full; it is never silently moved. Dates and times in the past are refused.
- **Force:** `gitdrop force` bypasses the cap for one commit and is marked as an override so it is not counted.

### `gitdrop commit` and Git's commit options

`gitdrop commit` accepts Git's own options. Some of them create no new commit or are meant to be squashed away, so they are handled specially and never push a day over its limit:

| Option | Behavior |
| --- | --- |
| *(none)*, `-m`, `-F`, `-a`, `-s`, `-S`, `--allow-empty`, ... | A new commit. Counts toward the day and is scheduled as above. |
| `--amend` | Rewrites the latest commit instead of adding one, so the count does not change. It keeps the commit's existing dates (the commit stays on its day). Gives the commit a new ID, as in Git; amending a commit you already pushed needs a force push, which gitdrop's push refuses by default. |
| `--amend` with gitdrop's `--date`/`--at` | Moves that commit to another day, checking capacity there (the commit's own old slot is not counted). |
| `-C <commit>` / `-c <commit>` | Reuses the message and author name and email of that commit (`-c` opens the editor first). The new commit gets the scheduled dates, not the old author date. Counts like any new commit unless combined with `--amend`. |
| `--amend -C HEAD` / `--amend --no-edit` | Absorb staged changes into the last commit, keeping its message and dates. |
| `--fixup=<commit>` / `--squash=<commit>` | A temporary commit meant to be squashed later. It is not counted and keeps the real time. Its `fixup!`/`squash!` subject is how gitdrop recognizes it, so it stops mattering once it is squashed. |
| `--date` (Git's own) and `--reset-author` | Refused: they fight with the dates gitdrop controls. Use gitdrop's `--date`/`--at`. |

## Other Git commands

| Kind | Examples | Behavior |
| --- | --- | --- |
| gitdrop's own | `commit`, `force`, `push`, `queue`, `plan`, `limit`, `setup`, `doctor`, `uninstall` | Handled by gitdrop (planned). |
| Everything else | `log`, `status`, `add`, `diff`, `checkout`, `switch`, `branch`, `reset`, `stash`, `fetch`, `pull`, `merge`, `rebase`, `cherry-pick`, `revert`, `tag`, ... | Passed to Git unchanged. |
| Escape hatch | `gitdrop git <args>` | Always runs Git, even for a name gitdrop owns (planned). |

- Git's global options work for pass-through (`gitdrop -C dir log`). Before gitdrop's own commands they are refused with a message, because silently skipping scheduling would be worse: run those from inside the repository.
- Commands that create commits themselves (`merge`, `cherry-pick`, `revert`, `pull`, `rebase`) are not scheduled in the first release. Git dates those commits, they still count toward their day, and `gitdrop queue` warns if a day ends up over its limit. After a plain `rebase` the committer date of replayed commits becomes the rebase time while the author date is kept; the push guard looks at the later of the two, so such a commit can never leak out early. Date-preserving versions of these commands are a later phase.

## Supported workflows (MVP)

- Ordinary commits on a named branch, in a non-bare, non-shallow, non-linked-worktree repository with at least one commit and no merge, rebase, cherry-pick or revert in progress. Anything else is refused by gitdrop's own commands before refs or state change, with an explanation and a safe next step.
- Commits are scheduled by `gitdrop commit`, which reserves a slot, runs `git commit` with the final dates, and records the result. No commit hooks are used. The managed `pre-push` hook, installed by `gitdrop setup`, guards plain `git push`.
- Plain `git commit` is not scheduled and cannot be (nothing can intercept it to change its date), but it is counted the next time gitdrop runs.
- Hooks can be bypassed (for example `git push --no-verify`) or removed. `gitdrop doctor` detects this but cannot prevent it.

## Push guards

- **`gitdrop push`** computes the safe portion of the current branch (every outgoing commit whose date has passed, in history order) and pushes exactly that with an explicit refspec. It reports withheld commits and their scheduled UTC times. It refuses ambiguous refspecs, unknown remote state, force pushes and non-fast-forward cases it cannot prove safe.
- **`pre-push` hook** is the safety net for a plain `git push`. It inspects every outgoing commit, not just the tip, and rejects the push if any commit is dated in the future (the later of its author and committer date).

## Planned command overview

| Command | Purpose |
| --- | --- |
| `gitdrop setup [--global]` | Create config and state directories; in a repository, register it and install the managed `pre-push` hook |
| `gitdrop commit [--date YYYY-MM-DD [--at HH:MM]] [git commit options]` | Create a commit scheduled by the daily limit, or on a date and time you choose |
| `gitdrop force -m MESSAGE` | Create a commit that bypasses the daily cap |
| `gitdrop push [--all-due]` | Push the safe contiguous portion of the current branch; `--all-due` does this for every registered repository |
| `gitdrop queue` | Show today's usage and the scheduled commits |
| `gitdrop plan [--count N]` | Preview where the next commits would land, without changing anything |
| `gitdrop limit [N] [--global\|--repo]` | Show or set the daily limit |
| `gitdrop doctor` | Diagnose config, state, repository, and hook integration |
| `gitdrop uninstall` | Remove gitdrop integration without deleting user data by default |
| `gitdrop <any other git command>` | Runs Git |

`init`, `config` and `status` are Git's commands, so gitdrop's equivalents are named `setup`, `limit` and `queue`.

### Planned: remote changes

If the remote has changes gitdrop does not have, it stops and asks you to choose which version to keep: the remote (cloud) version, the local Git version, or the gitdrop version. Any conflict is then resolved explicitly.

### Later: VS Code extension and UI

A VS Code extension and UI that shows the local Git structure (tree and list) side by side with the original remote structure, similar to a graph-style Git history view. It will read the same state files and is out of scope until the CLI is stable.

## Important limitations

- Amending or otherwise rewriting a commit creates a new commit object and a new ID; this can invalidate signatures and affect descendant commits, branches, tags, and collaborators' clones. gitdrop never rewrites commits on its own.
- A future-dated commit is still a normal local commit. Git has no built-in concept of a scheduled commit.
- If the computer is off at a commit's scheduled time nothing is lost: the commit already carries its date, and a later run (planned: a systemd user timer) pushes whatever is due.
- A push guard must inspect every outgoing commit reachable from the pushed ref but not already present at the remote; checking only `HEAD` is insufficient.
- Hooks can be bypassed or removed, so local enforcement cannot stop a deliberate bypass.
- GitHub contribution display has eligibility rules beyond timestamps, including commit email association and repository/branch eligibility. gitdrop cannot promise a contribution square will appear.
- The first release limits gitdrop's own commands to workflows it can reason about safely and refuses the rest.

## Development approach

Build in small, reviewable milestones. Before implementing a feature, inspect the repository and existing code, write tests for the intended behavior, implement only the agreed scope, run formatting and tests, and document limitations. Never rewrite a user's history or modify hooks without explicit setup and a recoverable plan.

## Technology

- Go 1.24 or newer (see `go.mod`)
- Git 2.31 or newer at runtime
- Cobra CLI
- Native Git executable (`git` subprocesses; gitdrop does not reimplement Git object or ref operations)
- JSON configuration and state
- Linux file locking and atomic file replacement
- Go standard testing package

## License

See [LICENSE](LICENSE).
