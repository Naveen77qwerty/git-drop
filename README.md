# git-drop

A local-first Git commit scheduler that distributes commits across days, enforces global daily limits, and prevents premature pushes.

> Code freely. Schedule intelligently. Push safely.

`git-drip` is a Linux-first, local-first command-line tool that applies configurable daily commit limits across a developer's local repositories. When a limit is reached, additional commits can be assigned future UTC timestamps. A transparent queue and push guard help prevent future-scheduled commits from reaching a remote too early.

The project is intended for both general Git history scheduling and developers who want to understand/manage the dates represented in GitHub contribution activity. It does not require GitHub authentication and should remain useful with GitLab, self-hosted remotes, and offline repositories.

## Status

**Planning / pre-implementation.** This repository documentation describes intended behavior; it is not evidence that the commands or safety guarantees have been implemented.

## Product principles

1. **Local-first:** no account, hosted service, or network connection is required for scheduling.
2. **Transparent:** every automatic date change is inspectable and recorded.
3. **Safe by default:** preserve original metadata, create recovery information, and refuse ambiguous pushes.
4. **Git-native:** expose the executable as `git-drip`, invoked as `git drip`.
5. **UTC scheduling:** use UTC as the canonical scheduling timeline; make display timezone configurable later.
6. **No silent history changes:** explain that changing commit dates rewrites commit objects and changes their IDs.

## Planned technology

- Go
- Cobra CLI
- Native Git executable (`git` subprocesses; do not reimplement Git object/ref operations)
- JSON configuration and ledger for the initial MVP
- Linux file locking and atomic file replacement
- Go standard testing package

## Planned command overview

| Command                                 | Purpose                                                           |
| --------------------------------------- | ----------------------------------------------------------------- |
| `git drip init --global`              | Create global config and state directories                        |
| `git drip init --local`               | Register current repository and install managed hooks             |
| `git drip status`                     | Show UTC daily usage and scheduled queue                          |
| `git drip config list`                | Show effective configuration                                      |
| `git drip config set KEY VALUE`       | Update a setting                                                  |
| `git drip queue`                      | Inspect scheduled commits                                         |
| `git drip plan`                       | Preview future allocation without changing commits                |
| `git drip schedule --date YYYY-MM-DD` | Manually reschedule a supported commit                            |
| `git drip force -m MESSAGE`           | Create a commit that bypasses the daily cap                       |
| `git drip push`                       | Push the safe contiguous portion of the current branch            |
| `git drip doctor`                     | Diagnose config, state, repository, and hook integration          |
| `git drip uninstall`                  | Remove git-drip integration without deleting user data by default |

## Important limitations

- Git commits are immutable objects. Rewriting dates creates new commit objects and new commit IDs.
- Rewriting commits can invalidate signatures and affect descendant commits, branches, tags, merge topology, and collaborators' clones.
- `post-commit` runs after a commit is created; it cannot reject that commit. The proposed hook lifecycle must reserve/validate before committing and amend after committing, with recovery if amendment fails.
- A future-dated commit is still a normal local commit. Git does not have a built-in concept of a scheduled commit.
- A push guard must inspect every outgoing commit reachable from the pushed ref but not already present at the remote; checking only `HEAD` is insufficient.
- GitHub contribution display has eligibility rules beyond timestamps, including commit email association and repository/branch eligibility. `git-drip` cannot promise a contribution square will appear.
- The first release should explicitly limit supported commit workflows and refuse operations it cannot safely reason about.

## Development approach

Build in small, reviewable milestones. Before implementing a feature, inspect the repository and existing code, write tests for the intended behavior, implement only the agreed scope, run formatting and tests, and document limitations. Never rewrite a user's history or modify hooks without explicit initialization and a recoverable plan.

## License

Choose a license before publishing. MIT or Apache-2.0 are common permissive choices; make the decision deliberately and add the corresponding license text before distribution.
