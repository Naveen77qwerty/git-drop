package gitargs

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// commitWords are the pieces FuzzParseCommitAgreesWithGit builds command
// lines from: options that decide whether Git commits at all and whether it
// amends, in exact, abbreviated and negated forms, and options with values
// that look like options.
var commitWords = [][]string{
	{"--dry-run"}, {"--no-dry-run"}, {"--dry"}, {"--no-dr"},
	{"--short"}, {"--no-short"}, {"--porcelain"}, {"--no-porcelain"},
	{"--long"}, {"--no-long"}, {"--sh"}, {"-z"}, {"--null"}, {"--no-null"},
	{"--amend"}, {"--no-amend"}, {"--am"}, {"--no-am"},
	{"-m", "msg"}, {"-mmsg"}, {"--message=msg"}, {"--mes", "msg"}, {"-qm", "msg"},
	{"-am", "--amend"}, {"-m", "--dry-run"}, {"-m", "-h"},
	{"-C", "HEAD"}, {"-CHEAD"}, {"--reuse-message=HEAD"}, {"-c", "HEAD"},
	{"--fixup=HEAD"}, {"--squash", "HEAD"}, {"--fixup=reword:HEAD"}, {"--fixup=amend:HEAD"},
	{"-q"}, {"-v"}, {"-a"}, {"--no-all"}, {"-n"}, {"--allow-empty"}, {"--allow-empty-message"},
	{"-s"}, {"--no-edit"}, {"-e"}, {"--reset-author"}, {"--author=A U Thor <a@example.com>"},
	{"-uno"}, {"--untracked-files"}, {"--trailer", "X: y"}, {"--status"}, {"--branch"},
	{"-h"}, {"--date=2027-01-02"}, {"--no-date"}, {"-i", "a.txt"}, {"-o", "a.txt"},
	{"a.txt"}, {"--", "a.txt"},
}

// FuzzParseCommitAgreesWithGit runs command lines made of commitWords
// through ParseCommit and then through `git commit` in a scratch repository
// with a staged change, and checks they agree: a line that made a commit was
// not read as a dry run or a help request, one that replaced HEAD was read
// as an amend (and one that added a commit was not), one that wrote a
// fixup!, squash! or amend! subject was read as a fixup, and one that
// succeeded without a commit was read as a dry run.
//
// `go test` runs the seeds; `go test -fuzz FuzzParseCommitAgreesWithGit
// ./internal/gitargs` explores.
func FuzzParseCommitAgreesWithGit(f *testing.F) {
	if _, err := exec.LookPath("git"); err != nil {
		f.Skip("git not found")
	}
	word := func(w ...string) byte {
		for i, cw := range commitWords {
			if strings.Join(cw, " ") == strings.Join(w, " ") {
				return byte(i)
			}
		}
		panic("no such word: " + strings.Join(w, " "))
	}
	for _, seed := range [][]byte{
		{word("-m", "msg")},
		{word("--dry-run"), word("--no-dry-run"), word("-m", "msg")},
		{word("--short"), word("--no-dry-run"), word("-m", "msg")},
		{word("-z"), word("-m", "msg")},
		{word("--null"), word("--no-short"), word("-m", "msg")},
		{word("--am"), word("--no-edit")},
		{word("--amend"), word("--no-am"), word("-m", "msg")},
		{word("-am", "--amend")},
		{word("-m", "--dry-run")},
		{word("-m", "-h")},
		{word("-C", "HEAD"), word("--amend")},
		{word("--fixup=amend:HEAD")},
		{word("--no-date"), word("-m", "msg")},
		{word("-m", "msg"), word("--", "a.txt")},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, picks []byte) {
		var args []string
		for _, b := range picks[:min(len(picks), 6)] {
			w := commitWords[int(b)%len(commitWords)]
			args = append(args, w...)
			if w[0] == "--" {
				break
			}
		}
		c, err := ParseCommit(args)
		if err != nil {
			return // gitdrop refuses the line; nothing reaches Git
		}
		dir := t.TempDir()
		env := append(os.Environ(), "HOME="+dir, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_EDITOR=true", "GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com")
		git := func(args ...string) (string, error) {
			cmd := exec.Command("git", args...)
			cmd.Dir, cmd.Env = dir, env
			out, err := cmd.CombinedOutput()
			return strings.TrimSpace(string(out)), err
		}
		must := func(args ...string) string {
			out, err := git(args...)
			if err != nil {
				t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
			}
			return out
		}
		file := filepath.Join(dir, "a.txt")
		must("init", "-q", "-b", "main")
		for _, step := range []string{"root", "base"} {
			if err := os.WriteFile(file, []byte(step+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			must("add", "a.txt")
			must("commit", "-qm", step)
		}
		root, base := must("rev-parse", "HEAD^"), must("rev-parse", "HEAD")
		if err := os.WriteFile(file, []byte("change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		must("add", "a.txt")

		out, gitErr := git(append([]string{"commit"}, c.GitArgs...)...)
		head := must("rev-parse", "HEAD")
		moved := head != base
		amended := moved && must("rev-parse", "HEAD^") == root
		subject := must("log", "-1", "--format=%s")
		fixup := moved && (strings.HasPrefix(subject, "fixup! ") || strings.HasPrefix(subject, "squash! ") || strings.HasPrefix(subject, "amend! "))
		switch {
		case moved && (c.DryRun || c.Help):
			t.Errorf("%q: Git made a commit, but ParseCommit read DryRun=%v Help=%v", args, c.DryRun, c.Help)
		case moved && amended != c.Amend:
			t.Errorf("%q: Git amended=%v, but ParseCommit read Amend=%v", args, amended, c.Amend)
		case moved && fixup != c.Fixup:
			t.Errorf("%q: Git made a fixup=%v commit (%q), but ParseCommit read Fixup=%v", args, fixup, subject, c.Fixup)
		case !moved && gitErr == nil && !c.DryRun && !c.Help:
			t.Errorf("%q: Git succeeded without a commit (a dry run), but ParseCommit read DryRun=false\n%s", args, out)
		}
	})
}
