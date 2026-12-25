# gitdrop: resolving the open collisions and error classes

* **Author:** Naveen77qwerty
* **Date:** 2026-12-22
* **Status:** a record of the decisions as they stood that day. Later changes are numbered decisions in [plan.md](plan.md); where the two differ, plan.md is current.

## Overview

gitdrop is Git plus time. It limits how many commits a repository gets per day, places overflow commits on later days, creates each commit with its final dates, and keeps future-dated commits from being pushed. The command review in `plan.md` left eight collisions and eight error classes open. This brief records how each one is settled.

The method:
1. Write a first proposal.
2. Have it reviewed in parallel by Codex and four fresh-context reviewers. Each reviewer took two lenses: YAGNI and long-term debt; UX and migration; observability and cost; and an "inventive" lens that looks for a way out of each trade-off.
3. Revise.

The observability reviewer also benchmarked counting on a generated repository with 200,000 commits and 5,000 remote branches.

The user asked for creative decisions and will settle the details while debugging. Items marked **verify** depend on behaviour that has to be checked on the GitHub test account.

## Analysis

### What the first proposal got wrong

The first proposal had three central ideas. Each one changed under review.

**1. Author line as identity.** The proposal identified each commit by its author line, meaning author email plus author timestamp.
- That is right for spotting copies: amend, rebase, cherry-pick and `am` all keep the author line.
- It is wrong as the only key. `rebase --ignore-date`, `--reset-author-date`, `git absorb` and scripted loops give many different commits the same second, so N commits would count as one. That is a quiet way past the cap.
- **Fix:** add the subject line to the key. Some commits still miss deduplication:
  - a rewording that changes the subject;
  - `--reset-author`;
  - a mailmap change.
  
  When that happens the old and new copies both count until the old copy disappears from the refs. That is an overcount, which errs on the safe side. Undercounting would let commits past the cap. Overcounting only tightens it.
- **Patch-id rejected.** The inventive reviewer suggested `git patch-id` as a stronger fingerprint. It costs an extra diff per commit and is wrong for amends that edit content.

**2. Days in a configured timezone.** The proposal converted every commit into the configured zone. Three reviewers found that this contradicts how GitHub works.
- GitHub buckets a commit by the UTC offset stored in that commit (GitHub Docs, "Contributions on your profile").
- So a plain `git commit` made under another `TZ` would land on different days in gitdrop and on GitHub.
- Changing the zone later would also move past commits to different days, so a day could go over its cap after the fact.
- **Fix:** bucket every commit by its own stored offset, as GitHub does. Use the configured zone only for:
  - which offset gitdrop writes into new commits;
  - where "today" and 00:00 fall;
  - what `queue` shows.
  
  Past commits then never move between days. Switching zones affects only commits not yet made.
- **A bug this also fixes.** Today a commit that keeps its real time is written with the machine's offset but counted on the UTC day. At 02:00 in India that puts it on different days in gitdrop and on GitHub.

**3. Outbox via `pushurl`.** The proposal redirected pushes to a local "outbox" repository that a timer would later forward to GitHub. Every reviewer rejected it.
- After a push to the outbox, Git moves `origin/main` forward, so `git status` says "up to date" while GitHub has nothing. The next `fetch` moves it back again.
- Forwarding runs inside a timer that has no ssh-agent and nobody watching it.
- Pushing to an explicit URL bypasses it anyway.
- **Later opt-in replacement:** the inventive reviewer's "relay". It is a local bare repository whose `pre-receive` hook forwards the push to GitHub synchronously, inside the user's own push, and accepts it only if GitHub accepted.
  - `--no-verify` cannot skip it, because that flag only skips the client's own hooks.
  - Tracking refs stay correct.
  - A push that contains a future commit is refused honestly.
  - **Default stays the pre-push hook.** No local mechanism can close every push path (explicit URLs, libgit2 or JGit clients, a second clone), and the docs say so.

### The contradiction resolved

All of these pull in opposite directions:
- counting must be accurate across rewrites;
- gitdrop must not keep extra state;
- it must not rewrite history.

The resolution is a single key derived from the commit itself: mailmap email, author timestamp and subject.
- **Deduplication:** a commit and its copy collapse to one.
- **Force marks:** stored under this key, they survive amend, rebase and cherry-pick with no git notes.
- **Crash recovery:** the reserved slot's exact second is the commit's fingerprint, so recovery can find "our" commit even when an IDE committed in between. The "expected HEAD" false alarm goes away.

**Ideal Final Result** (inventive lens): the user works in plain Git and any IDE, unchanged; the remote never receives a future-dated commit; no day goes over its cap; and gitdrop keeps no state Git doesn't already hold. Two parts stay out of reach, and both are named in the docs:
- scheduling commits made by IDEs (a later `git.path` shim covers part of this);
- blocking every push path.

### Secondary trade-offs found in review

- **Counting cost.** Measured on the generated repository, where real repositories will be slower:

  | Count | Time |
  |---|---|
  | Unbounded (all history) | 0.9 s |
  | `--since` a 3-day window | 0.025 s |

  An unbounded count tracks history size, so the count uses a window. A window is safe because allocation only looks at today and later days.
- **The window only works if committer dates never go back in time.** `--since` stops walking at the first older commit. An amend that keeps an old committer date, followed by a reordering rebase, hides today's commits from the count.
  - **Fix:** an amend keeps the author date but sets the committer date to the later of the old committer date and now. This is plain `git commit --amend` behaviour, except that a future committer date is kept.
  - **Verify:** that GitHub's graph uses the author date. That is the date amend keeps, so the day stays put.
- **The push guard cannot use a window.** It walks the whole outgoing range (`--not --remotes=<remote>`), which is only the commits being sent.
- **Two laptops.** Future-dated commits never leave their machine, so the cap for unpushed commits is per machine. Both laptops can give out tomorrow 00:00. The subject in the key keeps those commits from collapsing into one count. The combined day can still go over the cap, and this is documented.
- **What GitHub counts.** The graph counts only the default branch (and `gh-pages`). gitdrop counts all branches, which errs on the safe side.
  - **Squash merges on GitHub** create new commits at merge time, which gitdrop cannot control. Documented.
- **Debugging.** "Why is today 21/20" cannot be answered without seeing the deduplication. This needs three things:
  - `queue --explain` prints a verdict for each commit;
  - the ledger stores each allocation's inputs;
  - `GITDROP_TRACE=1` logs every Git subprocess.

## Goals vs. Non-Goals

* **In-scope goals:**
  - Counts stay correct across amend, rebase, cherry-pick, `am`, stale remote copies, forced commits and plain-Git commits.
  - gitdrop's day matches GitHub's day for every commit.
  - No surprising refusals at a rebase stop or in a new repository.
  - Aliases and autocorrect cannot quietly skip scheduling.
  - Per-repo settings survive a moved directory.
  - No false recovery alarms.
  - Every count and refusal can be explained.
* **Out-of-scope non-goals:**
  - Blocking every possible push path (explicit URLs, hook-less clients, other clones).
  - Scheduling plain `git commit`.
  - A single cap shared across machines for unpushed commits.
  - Matching GitHub's default-branch-only rule.
  - The relay and the IDE shim (later, opt-in).

## Alternatives Weighed

- **Timer-forwarded outbox via `pushurl`:** rejected by the author after review. Tracking refs lie, forwarding fails silently in a timer, and explicit URLs bypass it. Replaced by the later opt-in relay with synchronous forwarding.
- **Converting every commit into the configured zone:** rejected by the author. It disagrees with GitHub for commits carrying other offsets, and a zone change re-buckets past days.
- **Keeping UTC-only days and showing local times:** rejected by the author. A user at UTC+5:30 would still see the day roll over at 05:30, and GitHub would show the commits on UTC days.
- **Author line (email + second) as the only identity:** rejected by the author. Date-resetting rewrites collapse many commits into one.
- **`git patch-id` as identity:** rejected by the author. It costs a diff per commit and is wrong for amends that change content.
- **Commit IDs as identity, with force marks in git notes (`notes.rewriteRef`):** rejected by the author. It double-counts stale remote copies after a rebase, and notes are lost by cherry-pick and by any tool that ignores rewrite hooks.
- **A public `Gitdrop-Forced:` trailer for force marks:** deferred by the author. It survives every rewrite but shows in public history. Possible later opt-in.
- **Routing aliases to gitdrop's own commands:** rejected by the author. It would mean reimplementing Git's alias quoting and recursion. gitdrop refuses with a hint instead.
- **Turning off autocorrect for every pass-through:** rejected by the author. It removes a feature the user chose. Only automatic-run autocorrect is lowered to suggest-only.
- **Moving per-repo limits into `.git/config`:** rejected by the author. It splits configuration across two sources and leaves the ledger and registry keyed by path. Instead a single `gitdrop.id` goes in `.git/config` and all JSON state is keyed by it.
- **Process ID plus `/proc` start time for stale reservations:** rejected by the author. A per-reservation `flock` held by the committing process is released by the kernel when the process dies.
- **Full scenario fuzzer now:** deferred by the author. Its counting model would copy the implementation's own rules. For now there is one table test per collision. A narrowed fuzzer comes after Milestones 7 and 8: the remote never holds a future commit, and gitdrop never changes a commit ID it didn't create.
- **Keep refusing all gitdrop commits during a rebase** (Codex): rejected by the author. Amend and fixup at an `edit` stop are the main reason to amend.

## Key Decisions & Staging for Next Steps

`plan.md` lists them all under "Collision resolutions (decided 2026-12-22)". In short:

1. **Counting key:** mailmap email (`%aE`), author timestamp and subject. Window: from local midnight of the configured zone minus 2 days, over `--branches --remotes HEAD`, bucketed in Go.
2. **Days:**
   - Each commit is counted by the offset it stores.
   - gitdrop writes the configured zone's offset (IANA name, default UTC; `setup` offers the system zone).
   - Overflow slots are wall-clock hours from 00:00 local.
   - An explicit time that doesn't exist (DST gap) is refused. An ambiguous one takes the earlier instant.
   - New task: Task 4.4.
3. **Dates on every gitdrop commit:** always written explicitly, so each commit's second is unique per repo and works as its fingerprint. Amend keeps the author date and sets the committer date to the later of the old date and now.
4. **Supported states:**
   - Allowed: `--amend`/`--fixup`/`--squash` at a rebase stop; root commit; linked worktree, once state is keyed by `gitdrop.id`.
   - Refused with a hint naming the Git command: new commits during a rebase, merge, cherry-pick or revert.
   - Still refused: detached HEAD, bare and shallow repositories.
5. **Aliases and autocorrect:**
   - An alias whose expansion starts with a name gitdrop owns is refused with a hint naming the alias.
   - Autocorrect set to run immediately or after a delay is lowered to suggest-only.
   - Both are read with one `git config` call.
   - `gitdrop git <args>` is built now.
6. **Push:**
   - The pre-push hook checks only commits not already on the remote, using the later of the two dates.
   - `gitdrop push` accepts `--force-with-lease` and `--force-if-includes`. Bare `--force` is refused.
   - The relay is a later opt-in.
7. **State:** a `gitdrop.id` in `.git/config`, a per-reservation `flock`, a `GITDROP_DEPTH` recursion guard, and a refusal when `git` resolves to gitdrop itself. `Discover` uses `status -uno`.
8. **Debuggability:** `queue --explain`, allocation inputs stored in the ledger, and `GITDROP_TRACE=1`.
9. **Verify on the test account:**
   - GitHub buckets by the commit's stored offset.
   - The graph uses the author date.
