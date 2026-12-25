package cli

// compatCases are TestGitCompat's scenarios. Each starts in repo/, on $MAIN,
// with one commit (a.txt = base) pushed to origin and tracked. Names in
// $MAIN, $FEAT and $TAG get a unique prefix when the remote is a real one.
//
// Arranging uses plain git with fixed dates (ac, c, put), so both runs start
// each step from identical commits; only the command under test ($G, through
// step/same) differs between the runs.
var compatCases = []compatCase{
	// ---- commit ---------------------------------------------------------
	{name: "commit-basic", script: `c b.txt one; step commit -m "add b"`},
	{name: "commit-all", script: `put a.txt changed; step commit -a -m "change a"`},
	{name: "commit-message-file", script: `printf 'subject\n\nbody line\n' > ../msg; c b.txt 1; step commit -F ../msg`},
	{name: "commit-message-stdin", script: `printf 'from stdin\n' > ../msg; c b.txt 1; IN=../msg step commit -F -`},
	{name: "commit-pathspec", script: `put a.txt changed; c b.txt 1; step commit -m only-a -- a.txt`},
	{name: "commit-include", script: `put a.txt changed; c b.txt 1; step commit -i -m both a.txt`},
	{name: "commit-from-subdir", script: `mkdir sub; ac sub/f.txt 1 f; put sub/f.txt 2; put a.txt changed; cd sub; step commit -m from-sub f.txt; step commit -am rest; cd ..`},
	{name: "commit-global-C", script: `c b.txt 1; cd ..; step -C repo commit -m via-C; step -C repo/.. -C repo commit --allow-empty -m via-C-twice; cd repo`},
	{name: "commit-only", script: `put a.txt changed; c b.txt 1; step commit -o -m just-a a.txt`},
	{name: "commit-allow-empty", script: `step commit --allow-empty -m empty`},
	{name: "commit-empty-message", script: `c b.txt 1; step commit --allow-empty-message -m ""`},
	{name: "commit-nothing-staged", script: `step commit -m nothing; c b.txt 1; step commit -m after`},
	{name: "commit-several-m", script: `c b.txt 1; step commit -m one -m two`},
	{name: "commit-signoff", script: `c b.txt 1; step commit -s -m signed`},
	{name: "commit-trailer", script: `c b.txt 1; step commit --trailer "Reviewed-by: R <r@example.com>" -m reviewed`},
	{name: "commit-author", script: `c b.txt 1; step commit --author "Other <other@example.com>" -m by-other`},
	{name: "commit-cleanup-verbatim", script: `c b.txt 1; step commit --cleanup=verbatim -m "  spaced  "`},
	{name: "commit-dry-run", script: `c b.txt 1; same commit --dry-run --short; same commit --dry-run --porcelain`},
	{name: "commit-dry-run-nothing", script: `same commit --dry-run`},
	{name: "commit-editor", script: `c b.txt 1; GIT_EDITOR="sed -i s/draft/final/" step commit -e -m draft`},
	{name: "commit-no-verify", script: `printf '#!/bin/sh\nexit 1\n' > .git/hooks/pre-commit; chmod +x .git/hooks/pre-commit
c b.txt 1; step commit -m blocked; step commit -n -m bypassed`},
	{name: "commit-msg-hook", script: `printf '#!/bin/sh\necho "Hooked: yes" >> "$1"\n' > .git/hooks/commit-msg; chmod +x .git/hooks/commit-msg
c b.txt 1; step commit -m hooked`},
	{name: "commit-quiet-verbose", script: `c b.txt 1; step commit -q -v -m quiet`},
	{name: "commit-in-linked-worktree", script: `git worktree add -q ../wt -b wtb; cd ../wt; c w.txt 1; step commit -m in-worktree; cd ../repo`},

	// ---- amend, fixup, squash, reuse --------------------------------------
	{name: "amend-no-edit", script: `ac b.txt 1 first; c b.txt 2; step commit --amend --no-edit`},
	{name: "amend-message", script: `ac b.txt 1 first; step commit --amend -m reworded`},
	{name: "amend-pushed", script: `step commit --amend -m "base, reworded"`},
	{name: "amend-only", script: `ac b.txt 1 first; c c.txt 1; step commit --amend --only -m reworded-only`},
	{name: "fixup-autosquash", script: `ac b.txt 1 "add b"; ac c.txt 1 "add c"; c b.txt 2; step commit --fixup HEAD~1
GIT_SEQUENCE_EDITOR=true step rebase -i --autosquash HEAD~3`},
	{name: "squash-autosquash", script: `ac b.txt 1 "add b"; c b.txt 2; step commit --squash HEAD -m extra
GIT_SEQUENCE_EDITOR=true step rebase -i --autosquash HEAD~2`},
	{name: "fixup-amend", script: `ac b.txt 1 "add b"; c b.txt 2; GIT_EDITOR="sed -i 1s/.*/better-b/" step commit --fixup=amend:HEAD
GIT_SEQUENCE_EDITOR=true step rebase -i --autosquash HEAD~2`},
	{name: "fixup-reword", script: `ac b.txt 1 "add b"; GIT_EDITOR="sed -i 1s/.*/reworded-b/" step commit --fixup=reword:HEAD
GIT_SEQUENCE_EDITOR=true step rebase -i --autosquash HEAD~2`},
	{name: "reuse-C", script: `c b.txt 1; gat "@1797761000 +0000" commit -qm original --author "Orig <orig@example.com>"; c c.txt 1; step commit -C HEAD`},
	{name: "reuse-c", script: `c b.txt 1; gat "@1797761000 +0000" commit -qm original --author "Orig <orig@example.com>"; c c.txt 1; step commit -c HEAD`},
	{name: "reuse-message-long", script: `c b.txt 1; gat "@1797761000 +0000" commit -qm original; c c.txt 1; step commit --reuse-message=HEAD`},

	// ---- merge ----------------------------------------------------------
	{name: "merge-ff", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; step merge "$FEAT"`},
	{name: "merge-no-ff", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; step merge --no-ff -m "merge it" "$FEAT"`},
	{name: "merge-ff-only-diverged", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac c.txt 1 c; step merge --ff-only "$FEAT"`},
	{name: "merge-squash", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"; step merge --squash "$FEAT"; step commit -m squashed`},
	{name: "merge-no-commit", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; step merge --no-commit --no-ff "$FEAT"; step commit --no-edit`},
	{name: "merge-conflict-abort", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
step merge "$FEAT"; step merge --abort`},
	{name: "merge-conflict-continue", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
step merge "$FEAT"; put a.txt fixed; git add a.txt; step merge --continue`},
	{name: "merge-conflict-commit", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
step merge "$FEAT"; put a.txt fixed; git add a.txt; step commit --no-edit`},
	{name: "merge-octopus", script: `git switch -qc f1; ac b.txt 1 b; git switch -q "$MAIN"; git switch -qc f2; ac c.txt 1 c; git switch -q "$MAIN"; ac d.txt 1 d
step merge -m octopus f1 f2`},
	{name: "merge-strategy-ours", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac c.txt 1 c; step merge -s ours -m ours "$FEAT"`},
	{name: "merge-option-theirs", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
step merge -X theirs -m theirs "$FEAT"`},
	{name: "merge-up-to-date", script: `git branch old; ac b.txt 1 b; same merge old`},
	{name: "merge-unrelated", script: `git switch -q --orphan other; ac o.txt 1 orphan; git switch -q "$MAIN"
step merge -m join other; step merge --allow-unrelated-histories -m join other`},
	{name: "merge-log", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"; step merge --no-ff --log -m logged "$FEAT"`},
	{name: "merge-annotated-tag", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git tag -a "$TAG" -m release; git switch -q "$MAIN"; ac c.txt 1 c
step merge --no-edit "$TAG"`},

	// ---- rebase ---------------------------------------------------------
	{name: "rebase-basic", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"; ac d.txt 1 d
git switch -q "$FEAT"; step rebase "$MAIN"`},
	{name: "rebase-onto", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"; ac d.txt 1 d
step rebase --onto "$MAIN" "$FEAT~1" "$FEAT"`},
	{name: "rebase-conflict-continue", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
git switch -q "$FEAT"; step rebase "$MAIN"; put a.txt fixed; git add a.txt; step rebase --continue`},
	{name: "rebase-conflict-skip", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; ac b.txt 1 b; git switch -q "$MAIN"; ac a.txt main "main a"
git switch -q "$FEAT"; step rebase "$MAIN"; step rebase --skip`},
	{name: "rebase-conflict-abort", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
git switch -q "$FEAT"; step rebase "$MAIN"; step rebase --abort`},
	{name: "rebase-i-drop", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"; ac d.txt 1 d
git switch -q "$FEAT"; GIT_SEQUENCE_EDITOR="sed -i 2d" step rebase -i "$MAIN"`},
	{name: "rebase-i-reword", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c
GIT_SEQUENCE_EDITOR="sed -i 1s/^pick/reword/" GIT_EDITOR="sed -i 1s/.*/reworded/" step rebase -i "$MAIN"`},
	{name: "rebase-i-squash", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c
GIT_SEQUENCE_EDITOR="sed -i 2s/^pick/squash/" step rebase -i "$MAIN"`},
	{name: "rebase-exec", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac d.txt 1 d; git switch -q "$FEAT"; step rebase -x true "$MAIN"`},
	{name: "rebase-exec-fails", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac d.txt 1 d; git switch -q "$FEAT"
step rebase -x false "$MAIN"; step rebase --abort`},
	{name: "rebase-root", script: `ac b.txt 1 b; GIT_SEQUENCE_EDITOR="sed -i 1s/^pick/reword/" GIT_EDITOR="sed -i 1s/.*/new-root/" step rebase -i --root`},
	{name: "rebase-merges", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -qc side; ac c.txt 1 c; git switch -q "$FEAT"
gat "@1797762000 +0000" merge -q --no-ff side -m "merge side"; git switch -q "$MAIN"; ac d.txt 1 d; git switch -q "$FEAT"
step rebase -r "$MAIN"`},
	{name: "rebase-update-refs", script: `git switch -qc s1; ac b.txt 1 b; git switch -qc s2; ac c.txt 1 c; git switch -q "$MAIN"; ac d.txt 1 d
git switch -q s2; step rebase --update-refs "$MAIN"`},
	{name: "rebase-autostash", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac d.txt 1 d; git switch -q "$FEAT"
put a.txt dirty; step rebase --autostash "$MAIN"`},
	{name: "rebase-upstream-default", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; git fetch -q
ac b.txt 1 b; step rebase`},
	{name: "rebase-up-to-date", remote: true, script: `git switch -qc "$FEAT"; put b.txt 1; git add b.txt
GIT_AUTHOR_DATE="@1797761000 +0000" GIT_COMMITTER_DATE="@1797762000 +0000" git commit -qm b
git push -q -u origin "$FEAT" 2>/dev/null; step rebase "$MAIN"`},

	// ---- cherry-pick ----------------------------------------------------
	{name: "cherry-pick-one", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"; step cherry-pick "$FEAT~1"`},
	{name: "cherry-pick-range", script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"; ac d.txt 1 d; step cherry-pick "$MAIN..$FEAT"`},
	{name: "cherry-pick-x", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; step cherry-pick -x "$FEAT"`},
	{name: "cherry-pick-no-commit", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; step cherry-pick -n "$FEAT"; step commit -m picked`},
	{name: "cherry-pick-merge", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -qc side; ac c.txt 1 c; git switch -q "$FEAT"
gat "@1797762000 +0000" merge -q --no-ff side -m "merge side"; git switch -q "$MAIN"; step cherry-pick -n -m 1 "$FEAT"; step commit -m "picked merge"`},
	{name: "cherry-pick-conflict-continue", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
step cherry-pick "$FEAT"; put a.txt fixed; git add a.txt; step cherry-pick --continue`},
	{name: "cherry-pick-conflict-skip", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
step cherry-pick "$FEAT"; step cherry-pick --skip`},
	{name: "cherry-pick-conflict-abort", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
step cherry-pick "$FEAT"; step cherry-pick --abort`},
	{name: "cherry-pick-already-applied", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac b.txt 1 "b again"
step cherry-pick "$FEAT"; step cherry-pick --skip`},
	{name: "cherry-pick-keep-redundant", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac b.txt 1 "b again"
step cherry-pick --keep-redundant-commits "$FEAT"`},
	{name: "cherry-pick-signoff", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; step cherry-pick -s "$FEAT"`},

	// ---- revert ---------------------------------------------------------
	{name: "revert-one", script: `ac b.txt 1 b; step revert --no-edit HEAD`},
	{name: "revert-range", script: `ac b.txt 1 b; ac c.txt 1 c; ac d.txt 1 d; step revert --no-edit HEAD~2..HEAD`},
	{name: "revert-several", script: `ac b.txt 1 b; ac c.txt 1 c; step revert --no-edit HEAD~1 HEAD`},
	{name: "revert-no-commit", script: `ac b.txt 1 b; ac c.txt 1 c; step revert -n HEAD HEAD~1; step commit -m "revert both"`},
	{name: "revert-merge", script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac c.txt 1 c
gat "@1797762000 +0000" merge -q --no-ff "$FEAT" -m "merge feat"; step revert -m 1 --no-edit HEAD`},
	{name: "revert-conflict-continue", script: `ac a.txt one first; ac a.txt two second; step revert --no-edit HEAD~1
put a.txt base; git add a.txt; step revert --continue`},
	{name: "revert-conflict-abort", script: `ac a.txt one first; ac a.txt two second; step revert --no-edit HEAD~1; step revert --abort`},
	{name: "revert-edit", script: `ac b.txt 1 b; GIT_EDITOR="sed -i 1s/.*/undo-b/" step revert --edit HEAD`},
	// No commit named, or an abbreviation (Git takes none for revert and
	// cherry-pick): Git's usage and exit status 129.
	{name: "revert-no-commits", script: `ac b.txt 1 b; same revert; same revert --no-edit; same revert --cont; same cherry-pick --cont`},

	// ---- pull -----------------------------------------------------------
	{name: "pull-fast-forward", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; step pull`},
	{name: "pull-merge", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; ac l.txt 1 local; step pull --no-rebase --no-edit`},
	{name: "pull-rebase", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; ac l.txt 1 local; step pull --rebase`},
	{name: "pull-ff-only-diverged", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; ac l.txt 1 local; step pull --ff-only`},
	{name: "pull-diverged-unconfigured", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; ac l.txt 1 local; step pull`},
	{name: "pull-up-to-date", remote: true, script: `same pull`},
	{name: "pull-conflict", remote: true, script: `mate ac a.txt mate mate; mate git push -q origin "$MAIN" 2>/dev/null; ac a.txt local local
step pull --no-rebase; step merge --abort`},
	{name: "pull-config-rebase", remote: true, script: `git config pull.rebase true; mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; ac l.txt 1 local; step pull`},
	{name: "pull-autostash", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; ac l.txt 1 local; put a.txt dirty
step pull --rebase --autostash`},

	// ---- push -----------------------------------------------------------
	{name: "push-simple", remote: true, script: `ac b.txt 1 b; step push`},
	{name: "push-up-to-date", remote: true, script: `step push`},
	{name: "push-new-branch", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; step push -u origin "$FEAT"; look rev-parse --abbrev-ref "@{upstream}"`},
	{name: "push-after-amend", remote: true, script: `ac b.txt 1 b; git push -q 2>/dev/null; gat "@1797763000 +0000" commit -q --amend -m b2
step push; step push --force-with-lease`},
	{name: "push-rejected-teammate", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; ac b.txt 1 b
step push; step pull --rebase; step push`},
	{name: "push-dry-run", remote: true, script: `ac b.txt 1 b; step push --dry-run`},
	{name: "push-all", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac c.txt 1 c; step push --all`},
	{name: "push-explicit-branch", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git push -q -u origin "$FEAT" 2>/dev/null; ac c.txt 1 c
git switch -q "$MAIN"; step push origin "$FEAT"`},
	{name: "push-refspec", remote: true, script: `ac b.txt 1 b; step push origin "HEAD:refs/heads/$FEAT"`},
	{name: "push-tag", remote: true, script: `git tag "$TAG"; step push origin "$TAG"`},
	{name: "push-tags-flag", remote: true, script: `git tag -a "$TAG" -m release; step push --tags`},
	{name: "push-delete", remote: true, script: `git push -q origin "HEAD:refs/heads/$FEAT" 2>/dev/null; step push origin --delete "$FEAT"`},
	{name: "push-head", remote: true, script: `ac b.txt 1 b; step push origin HEAD`},
	{name: "push-two-branches", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac c.txt 1 c; step push origin "$MAIN" "$FEAT"`},
	{name: "push-follow-tags", remote: true, script: `ac b.txt 1 b; git tag -a "$TAG" -m release; step push --follow-tags`},
	{name: "push-push-default", remote: true, script: `git remote add fork "$REMOTE"; git config remote.pushDefault fork; ac b.txt 1 b; step push`},
	{name: "push-branch-push-remote", remote: true, script: `git remote add fork "$REMOTE"; git config "branch.$MAIN.pushRemote" fork; ac b.txt 1 b; step push`},
	{name: "push-fork-upstream-moved", remote: true, script: `git init -q --bare "$ROOT/fork.git"; git remote add fork "$ROOT/fork.git"; git config remote.pushDefault fork
ac b.txt 1 b; step push; mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; git fetch -q origin; ac c.txt 1 c; step push; step push`},
	{name: "push-remote-push-refspec", remote: true, script: `git config remote.origin.push "refs/heads/$MAIN:refs/heads/$FEAT"; ac b.txt 1 b; step push; look ls-remote --heads origin "$FEAT"`},
	{name: "plain-push-through-hook", remote: true, script: `ac b.txt 1 b; look push -q origin "$MAIN"`},
	{name: "push-set-upstream-head", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; step push -u origin HEAD; look rev-parse --abbrev-ref "@{upstream}"`},
	{name: "push-colon-delete", remote: true, script: `git push -q origin "HEAD:refs/heads/$FEAT" 2>/dev/null; git tag "$TAG"; git push -q origin "$TAG" 2>/dev/null
step push origin ":$FEAT"; step push origin ":refs/tags/$TAG"; look ls-remote origin "$FEAT" "$TAG"`},
	{name: "push-protected-branch", remote: true, script: `protect "$MAIN"; ac b.txt 1 b; step push; unprotect "$MAIN"; step push`},

	// ---- git push options gitdrop passes on -------------------------------
	{name: "push-porcelain-progress", remote: true, script: `ac b.txt 1 b; step push --porcelain; ac c.txt 1 c; step push --progress; ac d.txt 1 d; step push --no-progress -q`},
	{name: "push-branches-flag", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -q "$MAIN"; ac c.txt 1 c; step push --branches`},
	{name: "push-transport-options", remote: true, script: `ac b.txt 1 b; step push --thin --verify -4; ac c.txt 1 c; step push --no-thin --signed=if-asked
ac d.txt 1 d; step push --no-signed --recurse-submodules=check`},
	{name: "push-no-follow-tags", remote: true, script: `git config push.followTags true; ac b.txt 1 b; git tag -a "$TAG" -m release
step push --no-follow-tags; look ls-remote --tags origin "$TAG"; ac c.txt 1 c; step push; look ls-remote --tags origin "$TAG"`},
	{name: "push-repo-option", remote: true, script: `git init -q --bare "$ROOT/fork.git"; git remote add fork "$ROOT/fork.git"; ac b.txt 1 b
step push --repo=fork; look -C "$ROOT/fork.git" log --format=%s "$MAIN"`},

	// ---- branches, checkout and switch with a remote ------------------------
	{name: "checkout-remote-branch", remote: true, script: `git push -q origin "HEAD:refs/heads/$FEAT" 2>/dev/null; git fetch -q
step checkout "$FEAT"; look rev-parse --abbrev-ref "@{upstream}"; ac b.txt 1 b; step push`},
	{name: "switch-remote-branch", remote: true, script: `git push -q origin "HEAD:refs/heads/$FEAT" 2>/dev/null; git fetch -q
step switch "$FEAT"; ac b.txt 1 b; step push; step switch -; step switch -c "${FEAT}2" --track "origin/$FEAT"`},
	{name: "branch-rename-with-upstream", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git push -q -u origin "$FEAT" 2>/dev/null
step branch -m "${FEAT}2"; ac c.txt 1 c; step push; step push -u origin "${FEAT}2"; look rev-parse --abbrev-ref "@{upstream}"`},
	{name: "switch-orphan-push", remote: true, script: `step switch --orphan "${PREFIX}root"; c r.txt 1; step commit -m root; step push -u origin "${PREFIX}root"`},
	{name: "switch-dirty-tree", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; put b.txt new
step switch -c side; step switch "$MAIN"; put a.txt dirty; step switch "$FEAT"; step switch -m "$FEAT"; same status --short`},
	{name: "checkout-paths-from-branch", script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"
same checkout "$FEAT" -- a.txt; same restore --source "$FEAT~1" a.txt; same status --short`},

	// ---- more fetch and pull -------------------------------------------------
	{name: "fetch-all-remotes", remote: true, script: `git remote add second "$REMOTE"
if [ -n "$REMOTE_URL" ]; then git config remote.second.fetch "+refs/heads/$PREFIX*:refs/remotes/second/$PREFIX*"; git config remote.second.tagOpt --no-tags; fi
mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; step fetch --all; look branch -r`},
	{name: "fetch-refspec-and-tag", remote: true, script: `mate git tag -a "$TAG" -m t; mate git push -q origin "$TAG" "HEAD:refs/heads/$FEAT" 2>/dev/null
step fetch origin "refs/tags/$TAG:refs/tags/$TAG"; step fetch origin "$FEAT"; look rev-parse FETCH_HEAD; same fetch --dry-run`},
	{name: "pull-squash", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; step pull --squash; step commit -m "squashed pull"`},
	{name: "pull-other-branch", remote: true, script: `git push -q origin "HEAD:refs/heads/$FEAT" 2>/dev/null
mate git fetch -q origin "$FEAT"; mate git switch -q -c f FETCH_HEAD; mate ac f.txt 1 feat-work; mate git push -q origin "f:$FEAT" 2>/dev/null
ac l.txt 1 local; step pull --no-rebase --no-edit origin "$FEAT"; step push`},
	{name: "pull-rebase-merges", remote: true, script: `git config pull.rebase merges; git switch -qc side; ac s.txt 1 s; git switch -q "$MAIN"
gat "@1797762000 +0000" merge -q --no-ff side -m "merge side"; mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; step pull; step push`},
	{name: "pull-no-ff", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; step pull --no-ff --no-edit; step push`},

	// ---- squashing before a push ----------------------------------------------
	{name: "squash-reset-soft-push", remote: true, script: `ac b.txt 1 b; ac c.txt 1 c; step reset --soft HEAD~2; step commit -m "b and c"; step push`},
	{name: "squash-merge-push", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git switch -q "$MAIN"
step merge --squash "$FEAT"; step commit -m "squash feature"; step push; step branch -D "$FEAT"`},
	{name: "squash-pushed-then-lease", remote: true, script: `ac b.txt 1 b; git push -q 2>/dev/null; ac c.txt 1 c
GIT_SEQUENCE_EDITOR="sed -i 2s/^pick/squash/" step rebase -i HEAD~2; step push; step push --force-with-lease`},
	{name: "fixup-autosquash-push", remote: true, script: `ac b.txt 1 b; c b.txt 2; step commit --fixup HEAD; GIT_SEQUENCE_EDITOR=true step rebase -i --autosquash "origin/$MAIN"; step push`},

	// ---- pull requests merged on the remote (GitHub, or a merger's clone) ------
	{name: "pr-squash-merge", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git push -q -u origin "$FEAT" 2>/dev/null; git switch -q "$MAIN"
pr_merge squash "$FEAT" "$MAIN"; step pull; step fetch --prune; timer; look branch -a; step branch -d "$FEAT"; step branch -D "$FEAT"`},
	{name: "pr-rebase-merge", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git push -q -u origin "$FEAT" 2>/dev/null; git switch -q "$MAIN"
pr_merge rebase "$FEAT" "$MAIN"; step pull; step fetch --prune; timer; look branch -a; step branch -d "$FEAT"; step branch -D "$FEAT"`},
	{name: "pr-merge-commit", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; ac c.txt 1 c; git push -q -u origin "$FEAT" 2>/dev/null; git switch -q "$MAIN"
pr_merge merge "$FEAT" "$MAIN"; step pull; step fetch --prune; timer; look branch -a; step branch -d "$FEAT"`},
	{name: "pr-stacked-after-squash", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git push -q -u origin "$FEAT" 2>/dev/null
git switch -qc "${FEAT}2"; ac c.txt 1 c; git push -q -u origin "${FEAT}2" 2>/dev/null
pr_merge squash "$FEAT" "$MAIN"; step fetch --prune; step rebase --onto "origin/$MAIN" "$FEAT" "${FEAT}2"; step push --force-with-lease; timer; look branch -vv`},
	{name: "pr-update-branch", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git push -q -u origin "$FEAT" 2>/dev/null
git switch -q "$MAIN"; ac c.txt 1 c; git push -q origin "$MAIN" 2>/dev/null; git switch -q "$FEAT"
pr_update "$FEAT" "$MAIN"; ac d.txt 1 d; step push; step pull --no-rebase --no-edit; step push; timer`},
	{name: "pr-head-ref", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git push -q origin "$FEAT" 2>/dev/null; N=$(pr_open "$FEAT" "$MAIN"); git switch -q "$MAIN"
step fetch origin "pull/$N/head:${PREFIX}pr"; step switch "${PREFIX}pr"; look log --format=%s -1`},
	{name: "revert-pr-merge", remote: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git push -q -u origin "$FEAT" 2>/dev/null; git switch -q "$MAIN"
pr_merge merge "$FEAT" "$MAIN"; step pull; step revert -m 1 --no-edit HEAD; step push`},

	// ---- fetch, clone, remotes ------------------------------------------
	{name: "fetch", remote: true, script: `mate ac m.txt 1 mate; mate git push -q origin "$MAIN" 2>/dev/null; same fetch -q; look log --format=%s "origin/$MAIN"`},
	{name: "fetch-prune", remote: true, script: `git push -q origin "HEAD:refs/heads/$FEAT" 2>/dev/null; git fetch -q
mate git push -q origin --delete "$FEAT" 2>/dev/null; same fetch -q --prune; look branch -r`},
	{name: "clone", remote: true, script: `cd ..; same clone -q --branch "$MAIN" "$REMOTE" cl; cd cl; look log --format=%s; cd ../repo`},
	{name: "remote-and-ls-remote", remote: true, script: `same remote -v; same ls-remote --heads origin "$MAIN"`},

	// ---- pass-through: output must be Git's, byte for byte ----------------
	{name: "status", script: `put b.txt x; put a.txt changed; same status --short; same status`},
	{name: "log", script: `ac b.txt 1 b; ac c.txt 1 c; same log --format=%s; same log --oneline; same log --graph --format=%s --all; same log -p -1 --format=%s`},
	{name: "diff", script: `put a.txt changed; same diff; same diff --stat; same diff --exit-code; same diff --quiet; same diff --cached --exit-code`},
	{name: "show", script: `same show --stat --format=%s HEAD; same show HEAD:a.txt`},
	{name: "branch", script: `same branch topic; same branch -a; same branch -m topic topic2; same branch -d topic2; same branch -D nope; same branch --show-current`},
	{name: "switch-checkout", script: `same switch -c topic; same checkout -b t2; same checkout "$MAIN"; same switch -; same switch --detach HEAD; same checkout -q "$MAIN"`},
	{name: "tag", script: `same tag v9; same tag -a v8 -m msg; same tag -l; same tag -d v9; same tag -n`},
	{name: "stash", script: `put a.txt dirty; same stash push -m work; same stash list; same stash show; same stash pop
put n.txt new; same stash -u; same stash apply; same stash drop`},
	{name: "reset", script: `ac b.txt 1 b; same reset --soft HEAD~1; same reset; same reset --hard; same reset --hard "origin/$MAIN"`},
	{name: "restore", script: `put a.txt dirty; same restore a.txt; c a.txt staged; same restore --staged a.txt; same restore --source=HEAD a.txt`},
	{name: "mv-rm", script: `same mv a.txt b.txt; same rm --cached b.txt; same rm -q --cached nope`},
	{name: "clean", script: `put junk.txt j; same clean -n; same clean -f`},
	{name: "notes", script: `same notes add -m note HEAD; same notes show HEAD; same notes list`},
	{name: "worktree", script: `same worktree add -q ../wt -b wtb; same worktree list; same worktree remove ../wt; same worktree prune`},
	{name: "bisect", script: `ac b.txt 1 b; ac bad.txt 1 bad; ac c.txt 1 c; same bisect start HEAD HEAD~3
same bisect run sh -c 'test ! -f bad.txt'; same bisect reset`},
	{name: "blame-grep-describe", script: `git tag -a v0 -m v0; ac b.txt 1 b; same blame a.txt; same grep -n base; same describe --tags; same shortlog -sn HEAD`},
	{name: "archive", script: `same archive -o ../a.tar HEAD; look hash-object ../a.tar`},
	{name: "format-patch-am", script: `git switch -qc "$FEAT"; ac b.txt 1 b; same format-patch -1 --stdout HEAD; git format-patch -q -1 -o ../p HEAD
git switch -q "$MAIN"; ac c.txt 1 c; step am ../p/0001-b.patch`},
	{name: "apply", script: `put a.txt changed; git diff > ../d.patch; git checkout -q a.txt; same apply --check ../d.patch; same apply --stat ../d.patch; same apply ../d.patch`},
	{name: "config-alias", script: `same config --get user.name; same config alias.co checkout; same co -q -b via-alias`},
	{name: "unknown-command", script: `same frobnicate`},
	{name: "stdin", script: `printf 'hello\n' > ../in; IN=../in same hash-object --stdin`},
	{name: "exit-codes", script: `same rev-parse --verify nope; same merge-base --is-ancestor HEAD HEAD; same cat-file -e HEAD:nope`},
	{name: "outside-repository", script: `mkdir ../empty; cd ../empty; same status; same log; step commit -m x; cd ../repo`},
	{name: "global-C", script: `git init -q ../other; put ../other/o.txt o; same -C ../other status --short`},
	{name: "global-c", script: `same -c core.abbrev=12 log --oneline -1; same -c user.name=Someone config user.name`},
	{name: "global-no-pager", script: `same --no-pager log --format=%s -1; same -P log --format=%s -1`},
	{name: "global-git-dir", script: `same --git-dir=.git --work-tree=. status --short`},
	{name: "help-of-pass-through", script: `same status -h`},
	{name: "init", script: `cd ..; same init -q newrepo; cd repo`},
	{name: "fsck-gc", script: `same fsck --no-progress; same gc -q`},
	{name: "sparse-checkout", script: `mkdir d; ac d/x.txt 1 x; same sparse-checkout set --no-cone a.txt; same sparse-checkout list; same sparse-checkout disable`},

	// ---- designed differences: gitdrop refuses, Git accepts ---------------
	{name: "refuse-git-date", refusal: true, script: `c b.txt 1; refuse "Git's own --date is not supported" commit --date=2026-01-01T00:00:00 -m dated`},
	{name: "refuse-commit-alias", refusal: true, script: `git config alias.ci commit; c b.txt 1; refuse "is a Git alias for" ci -m via-alias`},
	{name: "refuse-reset-author", refusal: true, script: `refuse "reset-author" commit --amend --reset-author --no-edit`},
	{name: "refuse-rebase-ignore-date", refusal: true, script: `ac b.txt 1 b; ac c.txt 1 c; refuse "would date every replayed commit now" rebase --ignore-date HEAD~2`},
	{name: "refuse-rebase-reset-author-date", refusal: true, script: `ac b.txt 1 b; refuse "would date every replayed commit now" rebase -i --reset-author-date HEAD~1`},
	{name: "refuse-detached-commit", refusal: true, script: `git switch -q --detach; c b.txt 1; refuse "HEAD is detached" commit -m detached`},
	{name: "refuse-commit-mid-rebase", refusal: true, script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
git switch -q "$FEAT"; git rebase -q "$MAIN" > /dev/null 2>&1 || true; put a.txt fixed; git add a.txt
refuse "a rebase is in progress" commit -m mid-rebase`},
	{name: "refuse-commit-mid-cherry-pick", refusal: true, script: `git switch -qc "$FEAT"; ac a.txt feat "feat a"; git switch -q "$MAIN"; ac a.txt main "main a"
git cherry-pick "$FEAT" > /dev/null 2>&1 || true; put a.txt fixed; git add a.txt
refuse "a cherry-pick is in progress" commit --no-edit`},
	{name: "refuse-cherry-pick-mainline", refusal: true, script: `git switch -qc "$FEAT"; ac b.txt 1 b; git switch -qc side; ac c.txt 1 c; git switch -q "$FEAT"
gat "@1797762000 +0000" merge -q --no-ff side -m "merge side"; git switch -q "$MAIN"; refuse "a copy of a merge is a new commit" cherry-pick -m 1 "$FEAT"`},
	{name: "refuse-shallow", refusal: true, script: `cd ..; git clone -q --depth 1 "file://$ROOT/remote.git" sh; cd sh; c b.txt 1; refuse "shallow clone" commit -m shallow`},
	{name: "refuse-push-force", remote: true, refusal: true, script: `ac b.txt 1 b; git push -q 2>/dev/null; gat "@1797763000 +0000" commit -q --amend -m b2
refuse "plain --force is refused" push --force`},
	{name: "refuse-push-plus-refspec", remote: true, refusal: true, script: `ac b.txt 1 b; refuse "forces the push, like --force" push origin "+$MAIN"`},
	{name: "refuse-push-upstream-name", remote: true, refusal: true, script: `git switch -qc "$FEAT" "origin/$MAIN"; ac b.txt 1 b
both_refuse "a branch with another name" push`},
}
