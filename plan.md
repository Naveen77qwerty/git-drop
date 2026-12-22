# git-drop Implementation Plan

> **For agentic workers:** Use the `executing-plans` skill to implement this plan task by task. Treat each checkbox as a separately verifiable step. Do not start the next milestone while the current milestone's checks fail.

**Goal:** Build a Linux-first, local-first Go CLI that schedules supported Git commits against a configurable daily limit and prevents pushes from sending commits before their scheduled UTC time.

**Architecture:** `git-drop` is both a direct CLI and Git's `git drop` subcommand. It invokes the native Git executable with argument arrays, never edits Git objects or refs behind Git's back, and stores configuration, reservations, ledger entries, and recovery records as versioned JSON in per-user state. Managed `pre-commit`, `post-commit`, and `pre-push` hooks are small dispatchers into the executable; the CLI packages own validation, scheduling, and safety decisions. Pure scheduling and push-selection logic is separated from Git and filesystem effects so it can be tested deterministically.

**Tech Stack:** Go, Cobra, native Git subprocesses, versioned JSON, Linux advisory file locking, Go standard library testing. No database, daemon, hosted service, or GitHub API.

**Spec:** `README.md` (product goals, command list, and current limitations; this plan records decisions needed to implement that spec).

## Assumptions and Decisions for This MVP

These choices make the existing README implementable. Revisit them explicitly if product requirements change; do not leave behavior to individual task implementers.

- Naming (decided): executable `git-drop`, invoked as `git drop`; project and Go module `gitdrop`. The earlier `git-drip` spelling is retired.
- Caps are configurable at every level (decided): a global default `daily_limit` applies to each registered repository, and a repository may override it. Every repository starts at 20 and changes only by its own override. There is no cross-repository total. A single global state lock still serializes reservations across repositories.
- Treat **committer date** as the scheduling date and push eligibility timestamp. Preserve author name, email, and author date. GitHub contribution display may use different eligibility rules and is not guaranteed.
- Count a scheduled or completed ordinary commit against exactly one UTC calendar date. A day is `00:00:00` through `23:59:59.999999999` UTC.
- **Allocation rule (decided):** while today (UTC) is under its limit a commit keeps its real time and needs no rewriting. When today is full the commit goes to the next UTC day with capacity (tomorrow, else the day after, and so on, up to 3650 days) at the first free spread-out slot: 00:00 UTC, then one hour apart. If the limit would not fit at one-hour spacing (limit above 24) the spacing shrinks to `24h/limit` so the cap is never exceeded.
- **User chooses date and time (decided):** when a commit overflows, the commit flow prompts for the date and time and offers the rule above as the default. A date alone takes the first free slot on that day; a date and time is used exactly. An explicit date at its limit is refused with a message naming the date and limit, never silently moved. Dates and times in the past are refused. With no terminal (for example a commit made from an IDE) the default is used without prompting. The prompt itself belongs to the commit flow (Task 7); the scheduler only supplies the default and validates the answer.
- A reservation consumes capacity while pending, committed, or awaiting recovery. Canceling a reservation frees capacity only after confirming no associated commit was created.
- The default daily cap is **20 commits per UTC day** per repository (decided). It is configurable, must be a positive integer, and can be changed globally or per repository. Existing commits that were not created through git-drop are not retroactively counted in the MVP.
- The MVP supports only ordinary, single-parent commits on a named branch in a non-bare, non-shallow repository with no merge/cherry-pick/rebase/amend in progress. Unsupported operations fail before changing refs or state, except for the documented reservation record that can be safely canceled.
- Managed `pre-commit` validates and reserves; managed `post-commit` verifies the new commit, applies its scheduled committer date if needed, and finalizes the ledger. Managed `pre-push` is the safety net for ordinary `git push`; `git drop push` computes an explicit safe ref update. Hooks can be bypassed or removed, so local enforcement cannot protect against a deliberately bypassed hook.
- If a hook lifecycle cannot be proven recoverable after interruption, stop and record a recovery condition. Never silently make a second commit, reset a branch, delete user data, or discard the original commit.
- Network access is not used by the application except when the user invokes a push and native Git contacts the configured remote.
- Automated tests use temporary local bare remotes. Real-remote and commit-timing checks (for example how GitHub shows scheduled dates) run only against the user's dedicated GitHub test account, never their main account. Credentials are requested from the user when first needed and are never written to the repo, plan or logs.
- The README's `schedule --date` and `force -m` names are retained, but their exact interaction with the cap is defined below: `schedule` explicitly picks a UTC date and must reserve capacity there; `force` bypasses the cap but is marked as an override in the ledger and still goes through recovery and push checks.

## Open design questions (need the user's decision)

### Running when the computer is off

Nothing on the machine can run at a scheduled time if the machine is off. The proposal below avoids needing it to.

- **Likely not needed: pushing at the exact time.** GitHub's contribution graph places a commit by its own timestamp, not by when it was pushed (to be verified with the test account, see below). A commit scheduled for yesterday and pushed this morning should still appear on yesterday. What matters is that future-dated commits are not pushed *before* their time. So the tool only has to run at some point *after* the scheduled time.
- **Proposal: catch-up on start-up.** Add a one-shot command, for example `git drop push --all-due`, that pushes every due commit in every registered repository. Install a systemd *user* timer (`OnCalendar=hourly`, `Persistent=true`) that runs it. `Persistent=true` makes systemd run a missed activation once when the machine next boots or the user logs in, so nothing is lost while the machine is off. This is a timer that launches a short-lived command, not a resident daemon, so it fits the no-daemon constraint. `git drop init --global` would offer to install it, and `doctor` would check it.
- **Only if on-time pushes while the machine is off are truly required** (for example the machine is off for days and the pushed time matters): run the same one-shot command on an always-on machine (a small VPS or a Raspberry Pi), or push future commits to a private staging branch and have a scheduled GitHub Actions workflow advance the real branch when each commit is due. Both add moving parts and a hosted component, so they are a later, optional phase, and the Actions variant is GitHub-specific.

Decision needed: is a catch-up push after the machine comes back acceptable?

### Which date does the GitHub graph use?

Task 0.1 assumed the *committer* date is the scheduling date and the author date is preserved. GitHub's contribution graph may use the *author* date. If so, rewriting only the committer date would not move a commit on the graph. This must be checked against the test account before Task 7: make commits with differing author and committer dates, push, and see which date the graph uses. The result decides whether Task 7 rewrites the author date too, and what `Entry.AuthorDate` means in the ledger.

## Global Constraints

- The first release is Linux-first, local-first, and does not require GitHub authentication or a hosted service.
- Use Go and Cobra; use native Git for Git object, ref, index, and transport operations.
- Use JSON for initial configuration and ledger storage. Include schema versions and reject unsupported future versions without overwriting them.
- Use UTC as the canonical scheduling timeline and display timestamps with an explicit `Z` suffix.
- Keep global state private to the current OS user; write files atomically and serialize state changes with a process lock.
- Preserve original metadata and enough before/after information to recover failed commit-date adjustments.
- Do not install or change hooks without `git drop init --local`; do not remove user data during ordinary uninstall.
- Inspect all outgoing commits for push safety. Checking only the branch tip is insufficient.
- Refuse ambiguous or unsupported workflows before mutating refs. Explain the specific unsupported condition and a safe next step.
- Rewriting committer dates changes commit IDs. Descendants, signatures, tags, branches, remotes, and collaborators may be affected; document this clearly.
- Do not promise GitHub contribution squares. Email association, repository eligibility, branch eligibility, and GitHub processing are outside this tool's control.
- Scheduling can target any future UTC date and time (decided), automatically or via `schedule --date` with an optional `--at`.
- Git-compatible passthrough (branch, checkout, revert and so on), keyword-triggered push-everything, remote-conflict resolution (choose cloud, local Git, or git-drop version) and a VS Code extension/UI are **planned but not in the MVP**; each needs its own design milestone before implementation. The README lists them under planned behavior.
- Do not add features beyond the README MVP: no GUI, daemon, cloud sync, account, provider-specific API, automatic history rebase, or Windows/macOS support in this release.

## Review Focus

- **Existing hook content:** existing hooks must not be overwritten, silently skipped, or lost during uninstall. Tests must cover executable and non-executable hooks, symlinks, custom `core.hooksPath`, and user-edited managed hooks.
- **Crash during commit scheduling:** a process can stop after reservation, after Git creates the commit, after amend, or before ledger finalization. Tests must exercise each transition and show deterministic `doctor`/recovery behavior.
- **Concurrency:** two repos can attempt a commit at once and both observe capacity. A multiprocess test must prove the global lock permits only available reservations.
- **Outgoing history:** a safe tip can have an unsafe ancestor; a remote tracking ref can be absent or stale. Tests must cover full outgoing ranges, remote ambiguity, and each push refspec the MVP accepts.
- **Git behavior variations:** detached HEAD, shallow clones, linked worktrees, unusual hooks paths, identity/date overrides, signoff, signing, and in-progress operations may change hook behavior. For each unsupported condition, prove refusal happens before avoidable mutation and leaves a recoverable record if mutation already began.

---

## Repository Layout and Ownership

- `go.mod`: module path and Go version; use the canonical project name `git-drop` after resolving the repository title mismatch.
- `cmd/git-drop/main.go`: inject build version, construct the command, and map returned errors to exit status; no business logic.
- `internal/cli/root.go`: Cobra root, command registration, common flags, IO streams, and output formatting.
- `internal/cli/*.go`: one file per command family (`init`, `config`, `status`, `queue`, `plan`, `schedule`, `force`, `push`, `doctor`, `uninstall`). Command code parses inputs and calls domain packages.
- `internal/config/`: config structs, defaults, precedence, validation, serialization.
- `internal/state/`: state paths, schemas, locks, atomic file writes, global repository registry, ledger, reservations, recovery transitions.
- `internal/git/`: subprocess runner and typed Git queries. No shell command strings and no direct Git object/ref format implementation.
- `internal/schedule/`: pure UTC usage/allocation calculations.
- `internal/hooks/`: hook lifecycle, hook script content, ownership markers, snapshots and restore logic.
- `internal/commit/`: supported commit validation and transaction orchestration around hooks/Git/state.
- `internal/push/`: outgoing commit enumeration, eligibility checks, safe refspec construction, pre-push input parsing.
- `internal/recovery/`: recovery inspection and explicit repair actions; only create this package if task 7's interfaces warrant it, otherwise keep recovery in `internal/commit`.
- `internal/testutil/`: temporary Git repository helpers shared by integration tests, if duplication appears across packages.
- `README.md`: install/build, setup, exact workflows, command examples, limitations, data locations, and recovery instructions.
- `docs/state-format.md`: versioned JSON fields and migration rules.
- `docs/supported-workflows.md`: tested Git operation matrix, hook behavior and bypass limitations.
- `docs/decisions/`: only add short decision records for choices that materially affect compatibility or safety.

## Data Model and State Transitions

Implement the minimum durable model needed to explain, audit, and recover behavior. Exact JSON spelling is chosen in Task 3 and then treated as a versioned interface.

### Global configuration

Fields: `schema_version`, `daily_limit`, `timezone` (fixed to `UTC` in MVP), `state_dir` only if an override is supported, and optional display preferences. Default file is under the platform's user config directory; mutable ledger/lock/recovery data is under the user state directory. `GIT_DROP_CONFIG` and `GIT_DROP_STATE` may override paths for tests and advanced use. Config precedence: built-in defaults < global file < repository config < command flags. A repository may raise or lower its own `daily_limit` freely.

### Repository registration

Fields: canonical repository root, stable repository identifier (derive from normalized absolute path in MVP), registration time, managed hook path, snapshots of replaced hook state if any, and tool version. Do not store remote credentials or tokens.

### Ledger entry

Fields: stable entry ID, repository ID/root, commit object ID once created, original parent and tree IDs, author identity/date, original committer identity/date, scheduled committer timestamp, status, creation/update times, allocation reason, and whether the cap was bypassed through `force`. Status values: `reserved`, `committed`, `recovery_required`, `canceled`. Entries are append/update records; never infer that an unknown commit belongs to the scheduler based on date alone.

### Reservation/recovery record

Fields: operation ID, entry ID, start time, expected HEAD and branch, expected parent/tree, commit mode, recorded transition, and enough original metadata to restore or explain the operation. Persist transitions before moving to the next irreversible operation. Never store commit message contents unless recovery truly requires it; prefer the already-created Git object as the source of message/tree data.

### Required transaction states

`validated -> reserved -> commit_created -> date_adjusted -> finalized` is the successful sequence. Failure before `commit_created` can cancel a reservation after verifying HEAD is unchanged. Failure after `commit_created` becomes `recovery_required` unless the commit is already finalized. Recovery must inspect HEAD and object IDs before acting; it must never assume the branch still points where it did at reservation time.

---

## Milestone 0: Resolve scope and repository identity

### Task 0.1: Align name and MVP behavior

**Files:** Modify `README.md`; optionally add `docs/decisions/0001-product-name-and-mvp.md`.

- [x] Canonical name is `git-drop` (binary), `git drop` (subcommand), `gitdrop` (module); README and plan updated.
- [x] Add a concise supported-workflow list based on the assumptions above, including explicit hook bypass limitations.
- [x] Document the 20-commits-per-day default, per-repository and global caps, UTC counting date, and what `force` does.
- [x] Document that `git drop push` and `pre-push` both guard pushes, and state which operations are accepted by each.
- [x] Verify every command in the README has a planned implementation task below (init 5.1/5.2, hooks 6.x, config 5.3, status/queue/plan 5.4, schedule/force 7.4, push 8.2/8.3, doctor 9.1, uninstall 6.3).

**Acceptance:** README and plan agree on spelling, default behavior, supported Git operations, and safety limitations. No Go code exists yet.

---

## Milestone 1: CLI skeleton and process boundary

### Task 1.1: Create the Go module and root command

**Files:** Create `go.mod`, `cmd/git-drop/main.go`, `internal/cli/root.go`, `internal/cli/root_test.go`.

**Interfaces:** `cli.NewRootCommand(opts Options) *cobra.Command`; `Options` supplies `In io.Reader`, `Out, Err io.Writer`, `Version string`, and injectable dependencies as later required. `main` calls `NewRootCommand`, executes, prints errors once, and exits nonzero.

- [x] Pick and set a Go version supported by the target Linux release environment; document it in `go.mod` and README.
- [x] Add Cobra; keep all other dependencies out until a concrete need is approved in this plan.
- [x] Configure command name `git-drop`, short description, long help explaining `git drop`, and `SilenceUsage` for runtime errors.
- [x] Add `version` command; default version string is `dev`, overridden at link time.
- [x] Provide deterministic output writers so command tests do not capture process-global stdout.
- [x] Add tests `TestRootHelp`, `TestVersionCommand`, `TestUnknownCommandReturnsError`, and `TestRuntimeErrorDoesNotPrintUsage`.
- [x] Run `gofmt -w cmd internal` and `go test ./...`.

**Acceptance:** `go run ./cmd/git-drop --help` and `go run ./cmd/git-drop version` work; test suite passes; no command writes to the repository except future explicit operations.

### Task 1.2: Define error and exit-code conventions

**Files:** Create `internal/cli/errors.go`, add tests.

- [x] Define typed/sentinel errors for usage, config/state, unsupported workflow, Git command failure, safety refusal, and recovery required.
- [x] Map only usage errors to Cobra's usage output; keep normal operational failures concise and include actionable context.
- [x] Reserve nonzero exit status for command failure, and avoid printing the same error in both Cobra and `main`.
- [x] Test error classification and output formatting.

**Acceptance:** callers and shell scripts can rely on successful commands returning zero and all rejected operations returning nonzero with a useful message.

---

## Milestone 2: Configuration, state, and durability

### Task 2.1: Choose state paths and config precedence

**Files:** Create `internal/config/paths.go`, `internal/config/config.go`, `internal/config/config_test.go`.

**Interfaces:** `DefaultPaths(env Env, home string) (Paths, error)`, `Load(paths Paths) (Config, error)`, `Validate(Config) error`.

- [x] Use Linux XDG config/state conventions with a home-directory fallback; avoid hard-coding a username or project path.
- [x] Define `GIT_DROP_CONFIG` and `GIT_DROP_STATE` overrides; reject empty/relative overrides if they make state identity ambiguous.
- [x] Define `Config{SchemaVersion int, DailyLimit int, Timezone string}` and default to schema 1, daily limit 20, timezone `UTC`. Per-repository overrides live in the same file under `repositories`, keyed by canonical repo root.
- [x] Validate positive daily limit, supported schema version, required UTC timezone, and unknown/missing fields according to the documented forward-compatibility policy.
- [x] Define config precedence (defaults < global < repository < flags) with each repository starting at the global default of 20.
- [x] Test XDG values, home fallback, explicit overrides, missing config defaults, malformed JSON, unsupported schema, invalid cap, and relative paths.

### Task 2.2: Implement atomic JSON persistence

**Files:** Create `internal/state/jsonfile.go`, `internal/state/jsonfile_test.go`.

**Interfaces:** `ReadJSON(path string, dst any) error`; `WriteJSONAtomic(path string, value any, mode fs.FileMode) error`.

- [x] Marshal deterministically with indentation and trailing newline for inspectability.
- [x] Write a temporary file in the target directory, set restrictive permissions, sync the file, rename atomically, then sync the directory where supported.
- [x] Leave the prior file intact if encoding, write, sync, or rename fails.
- [x] Return errors with the path and operation, but never print config contents or secrets.
- [x] Test round-trip, permission mode, failed encode/write preservation, malformed JSON, and cleanup of temporary files.

### Task 2.3: Implement state lock and schema containers

**Files:** Create `internal/state/lock_linux.go`, `internal/state/lock_unsupported.go` if needed, `internal/state/store.go`, tests.

**Interfaces:** `WithLock(ctx context.Context, stateDir string, fn func(*Store) error) error`; `Store.LoadLedger() (Ledger, error)`, `Store.SaveLedger(Ledger) error`.

- [x] Use an OS-level advisory lock on a dedicated lock file; acquire before read-modify-write and hold through atomic save.
- [x] Make lock wait cancellation-aware where practical; report a clear state-lock error rather than corrupting state.
- [x] Define schema version 1 for ledger, repository registry, and recovery records; validate before updates.
- [x] Preserve unknown newer schema files unchanged and instruct the user to upgrade; do not silently reset the ledger.
- [x] Test lock release on error, two goroutines/processes contending, context cancellation, and independent state directories.

**Acceptance for milestone:** Config and ledger survive process interruption at the file replacement boundary, use private permissions, and serialize cross-process updates.

---

## Milestone 3: Git process wrapper and repository model

### Task 3.1: Create an injectable Git runner

**Files:** Create `internal/git/runner.go`, `internal/git/runner_test.go`.

**Interfaces:** `Runner.Run(ctx context.Context, dir string, args ...string) (Result, error)` where `Result` contains stdout/stderr bytes and exit code; `Runner` has an injectable executable path for tests.

- [x] Use `exec.CommandContext` with separate arguments and explicit working directory; never invoke a shell.
- [x] Set locale to a stable value for parseable Git output where needed; do not alter user Git configuration globally.
- [x] Preserve stderr for diagnostics and wrap failures with the exact Git subcommand, without exposing environment secrets.
- [x] Do not prepend global `-c` options that could change hooks, signing, identity, or transport behavior without a documented need.
- [x] Test arguments containing spaces/metacharacters, cancellation, not-found executable, nonzero exit, and stdout/stderr capture.

### Task 3.2: Discover repository and supported state

**Files:** Create `internal/git/repository.go`, `internal/git/repository_test.go`.

**Interfaces:** `Discover(ctx, runner, cwd) (Repository, error)` returns root, git directory, common directory, bare/shallow/worktree flags, branch, HEAD ID, hooks path, and state flags.

- [x] Resolve repository root and Git directory with Git plumbing commands; support a linked worktree only if common-dir and per-worktree refs are represented correctly, otherwise refuse it in MVP.
- [x] Detect bare repo, shallow clone, detached HEAD, empty repository, unmerged index, merge/rebase/cherry-pick state, and dirty/untracked state.
- [x] Read effective `core.hooksPath` without creating or changing it.
- [x] Ensure path normalization is consistent for registration identity and paths with spaces.
- [x] Test normal repo, subdirectory, bare repo, empty repo, linked worktree, custom hooks path, shallow clone, detached HEAD, and in-progress merge/rebase.

**Decisions made:** requires Git 2.31+ (`rev-parse --path-format`; `doctor` should check the version). Linked worktrees and repositories with no commits are refused for now (`CheckSupported`); Task 7 may relax the empty-repository case once root commits are tested. `Discover` uses `--no-optional-locks` so detection never rewrites the index.

### Task 3.3: Read commit and remote metadata

**Files:** Create `internal/git/commit.go`, `internal/git/remote.go`, tests.

- [x] Define commit metadata with object ID, parent IDs, tree ID, author identity/date, committer identity/date, and subject only where display needs it.
- [x] Use NUL-delimited or otherwise unambiguous Git output formats; do not parse human-formatted `git log` output.
- [x] Implement parent and tree inspection and branch/ref resolution.
- [x] Query remotes/tracking refs without fetching; the MVP must not make network calls as part of inspection.
- [x] Test Unicode identities/messages, unusual whitespace, missing upstream, multiple parents, and missing remote refs.

**Acceptance for milestone:** All Git calls pass through one injectable wrapper; repository detection is read-only and correctly refuses unmodeled states.

---

## Milestone 4: Deterministic UTC scheduling

### Task 4.1: Specify allocation input and output

**Files:** `internal/schedule/types.go`, `internal/schedule/usage.go`, tests. **Done.**

**Interfaces (as built):** `CommitRequest{RepositoryID, Now, Date *time.Time, At *time.Duration, Force}`; `LedgerItem{RepositoryID, ScheduledAt, Status, Force}`; `Policy{Limit, Spacing}`; `Usage{Date, Count, Limit, Remaining}`; `Allocation{ScheduledAt, Reason, Bypassed, Rewrite, Usage}`. Limits are per repository, so items and requests carry a repository ID.

- [x] Normalize all time inputs to UTC; reject zero timestamps and invalid dates or times of day.
- [x] Count `reserved`, `committed` and `recovery_required` non-forced entries for the day; exclude canceled entries and forced entries from cap consumption.
- [x] A requested date is a UTC calendar date, optionally with a time of day. At capacity it is refused with a `DayFullError` naming the date and limit; it is never silently moved.
- [x] Natural allocation: today if capacity remains (real time kept), otherwise the earliest later UTC day with capacity, at its first free spread-out slot.
- [x] Slots: midnight UTC plus multiples of the spacing (default one hour); a slot occupied by any entry, forced included, is skipped.
- [x] Tests: midnight boundaries, nanoseconds near midnight, explicit past/today/future dates, full requested day, overflow over several days, canceled reservations, forced entries, repeated identical allocation.

### Task 4.2: Implement allocation and usage as pure functions

**Files:** `internal/schedule/allocator.go`, `usage_test.go`, `allocator_test.go`. **Done.**

**Interfaces (as built):** `DailyUsage(items, repositoryID, date, limit) Usage`; `Allocate(req, items, policy) (Allocation, error)`.

- [x] Pure: no filesystem, clock, Git, environment or logging; the current time is passed in.
- [x] Returns timestamp, reason (`now`, `overflow`, `requested`), whether the cap was bypassed, and whether the commit's dates must be rewritten; the caller persists it.
- [x] Search horizon of 3650 days using calendar-day iteration; fails with `ErrHorizon`.
- [x] Tests run the same scenarios under several local timezones around DST changes and require identical results.
- [x] Invariant test: after any mix of natural, explicit and forced allocations, no day has more non-forced active entries than the limit.

### Task 4.3: Define read-only batch planning

**Files:** Add `internal/schedule/plan.go` and tests.

- [ ] Define batch requests and allocations in a stable order: sort by request order then repository ID and request ID where needed.
- [ ] Plan against an in-memory copy of the ledger; do not persist reservations.
- [ ] Return per-item success/refusal and resulting daily usage; a single invalid request should not hide results for remaining requests unless the whole plan is structurally invalid.
- [ ] Test repeated plans produce identical output and leave supplied input unchanged.

**Acceptance for milestone:** All allocation rules are written in tests and README; the scheduler cannot directly mutate Git or state.

---

## Milestone 5: Setup, inspection, and configuration commands

### Task 5.1: Implement global initialization

**Files:** Create `internal/cli/init.go`, `internal/cli/init_test.go`, `internal/state/registry.go` as needed.

- [ ] Add `git drop init --global` and require either `--global` or `--local` explicitly; reject both together.
- [ ] Create directories with private permissions and write default config only when absent.
- [ ] On existing config/ledger, validate and report “already initialized”; never overwrite automatically.
- [ ] Make repeated global init idempotent and test no file contents change on second invocation.

### Task 5.2: Implement local registration without hook mutation

- [ ] Add `git drop init --local` to discover the current repo, require global initialization, and record repo root/ID.
- [ ] For this task, do not install hooks yet; print a clear next step stating hook installation is a separate operation/task or included only after safety checks in Task 6.
- [ ] Reject unsupported repository types and duplicate/conflicting registrations without changing the current registration.
- [ ] Test repo root from subdirectory, duplicate init, no global config, and invalid repository.

### Task 5.3: Implement config commands

**Files:** Create `internal/cli/config.go`, tests.

- [ ] Add `git drop config list` and `git drop config set [--global|--repo] KEY VALUE` (default scope: repository when inside a registered repo, otherwise global).
- [ ] Initially allow setting only `daily_limit` (global default or per repository); reject unknown keys and malformed values.
- [ ] Validate a new config before atomic replacement; a failed update leaves old config unchanged.
- [ ] Display effective and source values without printing full local filesystem details unless `--verbose` is added.
- [ ] Test defaults, update, invalid integer, unknown key, and preserving other fields.

### Task 5.4: Implement status, queue, and plan

**Files:** Create `internal/cli/status.go`, `queue.go`, `plan.go`, tests.

- [ ] `status`: show repository registration, UTC date, count/limit, available slots, active reservation/recovery warnings, and next scheduled commit.
- [ ] `queue`: list active scheduled commits sorted by scheduled UTC timestamp, repository, then ID; include commit ID when known and readable state for reservations without a commit ID.
- [ ] `plan`: accept a count of hypothetical pending commits and optionally repository ID; show allocation preview without reservation or Git mutation.
- [ ] Use machine-stable ISO-8601 UTC timestamps; avoid locale-dependent dates.
- [ ] Test empty state, full day, future queue, recovery warning, multiple repos, and read-only behavior by comparing files/refs before and after.

**Acceptance for milestone:** Users can set up state and inspect decisions; every inspection/plan command is read-only.

---

## Milestone 6: Managed hook installation and removal

### Task 6.1: Decide hook ownership and backup format

**Files:** Create `internal/hooks/types.go`, `internal/hooks/manager.go`, tests, `docs/supported-workflows.md`.

- [ ] Use the effective repository hooks directory from `core.hooksPath`; if relative, resolve according to Git's documented semantics or refuse if ambiguous.
- [ ] Install only hook filenames required by the MVP: `pre-commit`, `post-commit`, and `pre-push`.
- [ ] Add a unique marker comment and version to each managed hook. Hook content should only locate and execute `git-drop hook <hook-name>`, forwarding arguments and exit status.
- [ ] Never overwrite a non-managed hook. Initial MVP behavior for existing hooks: refuse and explain the user must manually combine or move it; do not attempt arbitrary shell chaining.
- [ ] Record hashes and backups for managed hooks before future updates. If a managed hook was edited by the user, uninstall refuses to remove it unless `--force-hooks` is explicit and prints the exact file path.
- [ ] Test missing hooks dir, custom hooks path, existing executable/non-executable file, symlink, changed marker, permissions, and duplicate install.

### Task 6.2: Make hook install transactional

- [ ] Preflight every target path before creating any hook. If any target is occupied by unmanaged content, exit without changing any file.
- [ ] Write all hook scripts to temporary files in the hooks directory, set executable mode, then atomically rename each into place.
- [ ] Persist registry and hook manifest with the same operation ID; on failure, restore only files created by this attempt and preserve unrelated files.
- [ ] Add interruption simulation around each rename/registry write and test repair behavior on next init/doctor.

### Task 6.3: Implement uninstall behavior

**Files:** Create `internal/cli/uninstall.go`, tests.

- [ ] Default `git drop uninstall` unregisters current repo and removes only intact hooks whose marker and recorded hash match.
- [ ] Do not delete global config, ledger, reservations, or recovery records by default.
- [ ] Add explicit `--purge-state` only after showing a confirmation prompt listing the exact state directory; if noninteractive, require a separate `--yes` flag.
- [ ] Add `--force-hooks` for edited managed hooks only; never force-delete a symlink target or unrelated hook.
- [ ] Test repeated uninstall, modified hook, state preservation, empty directories, and purge confirmation behavior.

**Acceptance for milestone:** Hook management never silently overwrites or deletes user hook content and can repair its own partial installation.

---

## Milestone 7: Commit scheduling, metadata rewrite, and recovery

This is the highest-risk milestone. Implement the state machine in small increments, keeping the transaction state explicit and testing crash points before adding convenience commands.

### Task 7.1: Validate a supported commit before reserving

**Files:** Create `internal/commit/validate.go`, tests; add `git drop hook pre-commit` command.

- [ ] Require global init, local registration, managed hook ownership, non-bare repo, non-shallow repo, named branch, one known parent, clean merge state, and no operation in progress.
- [ ] Check the index/tree state that will be committed; allow normal staged changes and permit unstaged/untracked changes only if the Git commit semantics are understood. For the first MVP, refuse if unstaged or untracked changes exist to avoid surprising what enters the commit.
- [ ] Detect `--amend`, merge, rebase, cherry-pick, and other unsupported commit modes from environment/operation state where possible; refuse ambiguous hook invocations.
- [ ] Preserve the user's configured identity/date behavior; determine how `GIT_AUTHOR_*`, `GIT_COMMITTER_*`, `--date`, signing, and signoff options are handled. MVP policy: refuse explicit date override or signing until integration can preserve and verify them; support signoff only if the final message is captured unambiguously.
- [ ] Allocate a slot and atomically write a `reserved` ledger item and recovery record before Git creates the commit.
- [ ] If validation fails, no reservation is written. If reservation write fails, the hook blocks commit and gives a clear error.
- [ ] Test all allowed/refused repository states and assert refs/index/worktree are unchanged on refusal.

### Task 7.2: Finalize successful commits in post-commit

**Files:** Create `internal/commit/lifecycle.go`, add `git drop hook post-commit`, tests.

- [ ] Read the pending operation ID for this repository and verify the new HEAD's parent/tree/identity match the reservation expectations.
- [ ] Persist `commit_created` with original commit ID and metadata before rewriting anything.
- [ ] If allocation timestamp differs from current committer date, use native Git (`git commit --amend --no-edit` with explicit committer date) only after verifying there are no descendants, refs, signatures, or conditions that make amend unsafe.
- [ ] Preserve author date and author identity; set committer date to allocated UTC timestamp. Verify resulting commit has expected parent/tree/message/author fields and new committer date.
- [ ] Persist old and new object IDs and update the ledger to `committed`; clear active reservation only after verifying state.
- [ ] Do not claim a hook can prevent a commit after post-commit. On post-commit failure, leave a recovery record and print actionable diagnostics; never reset HEAD automatically.
- [ ] Test immediate commit, future allocation, author metadata preservation, failed amend, unexpected HEAD change, hook bypass detection where detectable, and failure before final ledger write.

### Task 7.3: Implement recovery inspection and repair

**Files:** Create `internal/commit/recovery.go` or `internal/recovery/`; add `git drop doctor` recovery reporting and `git drop recover` only if needed as a new documented command.

- [ ] Define a deterministic reconciliation table for each persisted transition based on branch HEAD, recorded object IDs, parent/tree, and ledger status.
- [ ] Default recovery is inspect/report only. Any repair that changes refs/metadata requires an explicit subcommand and confirmation.
- [ ] Provide safe actions: finalize ledger if commit is already correct; cancel reservation only if HEAD is proven unchanged; otherwise provide manual recovery steps with original commit IDs and data.
- [ ] Never run `reset`, delete objects, or amend an unknown HEAD as automatic recovery.
- [ ] Test crashes before commit, after commit, after amend, and after final ledger write; run recovery twice to prove idempotency.

### Task 7.4: Implement manual `schedule` and `force`

**Files:** Add `internal/cli/schedule.go`, `force.go`, commit tests.

- [ ] Define `git drop schedule --date YYYY-MM-DD [--at HH:MM] [<commit>]` syntax; `--at` picks the UTC time of day and any future date is allowed. If commit is omitted, only operate on current HEAD. Require target commit be an unpushed single-parent commit created/registered by git-drop, with no descendants or alternate local refs pointing to it; otherwise refuse.
- [ ] Require requested date capacity; preserve author metadata, tree, parent, message, and update committer date; record original/new IDs. Warn that rewrite changes IDs.
- [ ] Define `git drop force -m MESSAGE` as a commit for staged content that bypasses cap, still creates a recovery record and remains push-guarded until timestamp eligibility passes.
- [ ] Never use `force` to bypass push safety.
- [ ] Test invalid date, at-cap date, unsupported commit target, descendant/ref detection, force ledger accounting, and metadata preservation.

**Acceptance for milestone:** Supported commits are scheduled, audited, and recoverable; unsupported flows fail with no silent history changes.

---

## Milestone 8: Push safety

### Task 8.1: Define outgoing commit and eligibility model

**Files:** Create `internal/push/types.go`, `internal/push/commits.go`, tests.

**Interfaces:** `OutgoingCommits(ctx, repo, refspec) ([]Commit, error)`; `Evaluate(commits []Commit, ledger Ledger, now time.Time) (Decision, error)` where `Decision` includes allowed IDs, blocked IDs/reasons, and safe destination ref.

- [ ] Parse push candidates and remote/local refs from Git's pre-push stdin protocol; do not trust only current HEAD.
- [ ] For `git drop push`, require an explicit target branch or resolve only the current branch's configured upstream; refuse detached HEAD, delete refspecs, wildcard/mirror pushes, tag pushes, multiple destinations, and unrecognized force updates in MVP.
- [ ] Enumerate commits reachable from the local source ref but not from the known remote target ref without fetching.
- [ ] For each outgoing commit, prefer ledger scheduled date when known; for unmanaged commits, use committer date and allow only if it is not in the future. A missing or inconsistent ledger entry for a known managed commit is a safety error.
- [ ] Ensure commit set is ordered parent-before-child and safe portion is contiguous. If an unsafe commit has descendants in the same outgoing range, do not push descendants around it.
- [ ] Treat remote target unknown/stale where safety cannot be established as refuse-and-explain; do not silently fetch.
- [ ] Test ancestor unsafe/tip safe, safe prefix then unsafe suffix, unknown remote, deleted remote ref, duplicate commit IDs, non-linear history, and unmanaged future-dated commit.

### Task 8.2: Implement native `git drop push`

**Files:** Create `internal/cli/push.go`, tests.

- [ ] If every outgoing commit is eligible, invoke native `git push` with the resolved remote and exact refspec.
- [ ] If only a contiguous prefix is safe, construct a ref update that pushes only that safe endpoint; refuse if this would require rewriting remote history or cannot be represented safely.
- [ ] Clearly report withheld commits, scheduled UTC times, and how to retry later.
- [ ] Forward Git's interactive input/output and exit status; never print credentials or alter remote configuration.
- [ ] Test push success/failure using a local bare remote; verify the remote ref moves only to the allowed commit.

### Task 8.3: Implement `pre-push` hook guard

- [ ] Parse all ref updates from stdin, including multiple lines; inspect every commit the push would introduce for each update.
- [ ] Reject unsafe or ambiguous updates with a nonzero hook exit before native Git sends data.
- [ ] Cover deletions and tags using explicit MVP policy: reject unsupported tag updates; allow branch deletion only if it introduces no commits and does not alter tool-managed safety state.
- [ ] Test ordinary `git push`, multi-ref push with one unsafe branch, force push, tag push, delete ref, empty stdin, and malformed input.
- [ ] Verify hook failures do not alter local or remote refs.

**Acceptance for milestone:** Both wrapper and hook paths assess all commits and reject unsafe pushes before remote refs move.

---

## Milestone 9: Doctor, end-to-end behavior, documentation, and release

### Task 9.1: Implement `doctor`

**Files:** Create `internal/cli/doctor.go`, tests.

- [ ] Check Git executable/version, global initialization, config/ledger schema validity, state-directory permissions, lock availability, current repo registration, hooks path/ownership/hash, active reservations, and recovery-required records.
- [ ] Separate pass, warning, and failure results; return nonzero only when required operation is unsafe or state is corrupt/unusable.
- [ ] Keep doctor read-only. Offer explicit next commands but do not auto-repair.
- [ ] Test each diagnostic and verify state bytes and Git refs are unchanged.

### Task 9.2: End-to-end test supported workflows

**Files:** Add `internal/integration/` or root integration tests; add reusable repo helpers if duplicated.

- [ ] Initialize temp XDG config/state roots and two Git repos sharing one cap.
- [ ] Exercise normal commit at available capacity, scheduled commit after cap, status/queue output, explicit schedule, and force override.
- [ ] Simulate interrupted hook transactions and prove doctor/recovery reports expected state.
- [ ] Push to a temporary bare remote and prove future-dated commits are blocked by both `git drop push` and direct `git push` hook.
- [ ] Test hooks bypass is documented and no false guarantee is printed.
- [ ] Run tests with `-race` where supported; use deterministic fake clock for unit tests and local filesystem Git repos for integration.

### Task 9.3: Complete user documentation

**Files:** Update `README.md`; create `docs/state-format.md`, `docs/supported-workflows.md`, `docs/recovery.md`.

- [ ] Explain the use case without promising contribution activity or social outcomes.
- [ ] Document prerequisites, install/build, PATH setup, global/local init, and how Git discovers `git-drop` as `git drop`.
- [ ] Provide complete examples for config, status, queue, plan, ordinary commit, scheduled commit, force, safe push, doctor, and uninstall.
- [ ] Document each state file and backup/restore implications; distinguish config from irreplaceable recovery/ledger state.
- [ ] Document behavior for hook bypass, custom hooks, signing, amend, rebase, merge, cherry-pick, worktrees, shallow clone, detached HEAD, tags, force pushes, and unmanaged commits.
- [ ] Explain UTC date semantics, cap behavior, reservation behavior on failed commits, and how `force` affects the cap and push checks.
- [ ] Include manual recovery procedures with copy/paste-safe commands only after each command's assumptions are stated.
- [ ] Add troubleshooting for missing executable/PATH, hook mismatch, config parse error, locked state, and recovery-required operation.

### Task 9.4: Release checks and license decision

- [ ] Run `gofmt -w` over Go sources, `go vet ./...`, `go test ./...`, `go test -race ./...`, and `go build -o dist/git-drop ./cmd/git-drop` on supported Linux.
- [ ] Inspect generated `--help` and every README command against implementation.
- [ ] Verify a fresh install works with no GitHub credentials and an offline local repository.
- [ ] Verify no command makes network calls except native Git push.
- [ ] License decided: keep the existing GPL-3.0 `LICENSE`; confirm README metadata matches.
- [ ] Record known limitations and supported Git/Go version floors in release notes.

**Acceptance:** A fresh user can install, initialize, schedule a supported commit, inspect the ledger, and have an unsafe push refused, with tested recovery instructions.

---

## Command Contract at MVP

| Command | Reads | Writes | Network | Refusal cases |
|---|---|---|---|---|
| `git drop init --global` | Global config/state | Creates defaults | None | Invalid existing schema; cannot write private state |
| `git drop init --local` | Git repo, global state | Repository registration; Task 6 installs managed hooks | None | Unsupported repo or conflicting hooks |
| `git drop config list` | Config | None | None | Invalid/unsupported config |
| `git drop config set daily_limit N` | Config | Atomic config replacement | None | Non-positive/non-integer N |
| `git drop status` | Config, ledger, repo | None | None | Missing/invalid state |
| `git drop queue` | Ledger | None | None | Invalid ledger |
| `git drop plan [--count N]` | Config, ledger | None | None | Invalid request; no allocation horizon |
| `git drop schedule --date YYYY-MM-DD [<commit>]` | Config, ledger, Git history | Ledger/recovery + commit rewrite when supported | None | Cap full, pushed/descended/unmanaged commit, ambiguous refs |
| `git drop force -m MESSAGE` | Config, repo/index | Reservation/ledger + commit | None | Unsupported commit workflow; missing message/staged content |
| `git drop push [remote] [branch]` | Config, ledger, local/remote refs | Remote ref through Git | Git transport | Any unsafe/ambiguous outgoing commit or refspec |
| `git drop doctor` | Config, ledger, repo, hooks | None | None | Returns warnings/errors by diagnostic severity |
| `git drop uninstall` | Repo registration, hook files | Removes only owned hooks and local registration | None | Edited/unrecognized hook unless explicit force option |

Exact positional syntax may be adjusted while preserving these contracts; update this table and tests in the same change.

## Cross-Cutting Verification Rules

- Unit tests pass clocks, paths, IO writers, Git runners, and state locations explicitly; avoid process-global state where possible.
- Integration tests use temporary directories and local Git repositories; never operate on the developer's real repo or remotes.
- Every mutating command gets at least one refusal-path test asserting which files, refs, index, and worktree remain unchanged.
- Every state transition test checks the JSON state and actual Git commit/ref values, not just printed output.
- Tests for read-only commands compare state file bytes and refs before/after.
- Any test that creates commits sets author/committer identity locally and sets dates explicitly so results are deterministic.
- No tests, command, or hook may rely on network availability; push integration uses a temporary local bare remote.
- Before a milestone is accepted: `gofmt`, targeted tests, then `go test ./...`; at final release also `go vet` and race tests.
- Do not weaken a failing safety test to match current behavior without updating this plan's decision and explaining the product impact.

## Delivery Order and Review Gates

1. Finish Milestone 0 before Go setup so naming and supported behavior are consistent.
2. Complete Milestones 1–3 and review package boundaries before persisting state.
3. Complete and review Milestone 4 independently; allocation logic should remain pure.
4. Complete setup/read-only commands and hook ownership (Milestones 5–6) before implementing commit mutation.
5. At the start of Milestone 7, review the transaction state machine and failure recovery design. Do not proceed if an interrupted operation can lose or silently rewrite user history.
6. Review push ref selection with local bare-remote integration tests before adding `pre-push` enforcement.
7. Finish diagnostics, user docs, and release criteria only after the implemented behavior matches the command contract.

Each milestone should leave the default branch buildable and should be committed in small units using the repository's chosen commit conventions. A change to a safety assumption requires updating this plan, README, tests, and command help together.
