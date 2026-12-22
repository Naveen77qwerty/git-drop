package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/testutil"
)

type result struct {
	code        int
	out, errOut string
}

func runMain(t *testing.T, dir, stdin string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Main(Options{
		In: strings.NewReader(stdin), Out: &out, Err: &errOut,
		Version: "test", Dir: dir, Git: git.NewRunner(),
	}, args)
	return result{code, out.String(), errOut.String()}
}

func TestUnknownCommandsPassThroughToGit(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first commit")
	r.CommitFile("b.txt", "b\n", "second commit")

	res := runMain(t, r.Dir, "", "log", "--format=%s")
	if res.code != 0 || res.out != "second commit\nfirst commit\n" || res.errOut != "" {
		t.Errorf("log: %+v", res)
	}
	if res := runMain(t, r.Dir, "", "rev-parse", "--abbrev-ref", "HEAD"); res.out != "main\n" {
		t.Errorf("rev-parse: %+v", res)
	}
}

func TestPassThroughRunsGitAsTheUserWouldSeeIt(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	r.Write("untracked.txt", "u\n")
	res := runMain(t, r.Dir, "", "status", "--short")
	if res.code != 0 || res.out != "?? untracked.txt\n" {
		t.Errorf("status: %+v", res)
	}
	// Arguments reach git untouched, whatever they contain.
	if res := runMain(t, r.Dir, "", "log", "--format=%s", "--grep=first; echo $HOME"); res.code != 0 || res.out != "" {
		t.Errorf("grep: %+v", res)
	}
}

func TestPassThroughForwardsStdin(t *testing.T) {
	r := testutil.NewRepo(t)
	res := runMain(t, r.Dir, "hello\n", "hash-object", "--stdin")
	if res.code != 0 || strings.TrimSpace(res.out) != "ce013625030ba8dba906f756967f9e9ca394464a" {
		t.Errorf("hash-object: %+v", res)
	}
}

func TestPassThroughMirrorsGitExitCodeAndMessagesWithoutAddingOurs(t *testing.T) {
	testutil.IsolateGit(t)
	res := runMain(t, t.TempDir(), "", "rev-parse", "--git-dir")
	if res.code != 128 {
		t.Errorf("exit code = %d, want git's 128", res.code)
	}
	if !strings.Contains(res.errOut, "not a git repository") || strings.Contains(res.errOut, "gitdrop") {
		t.Errorf("stderr = %q, want only git's own message", res.errOut)
	}
	r := testutil.NewRepo(t)
	if res := runMain(t, r.Dir, "", "diff", "--quiet", "no-such-ref"); res.code == 0 {
		t.Errorf("failure must be mirrored: %+v", res)
	}
}

func TestGlobalGitOptionsWorkForPassThrough(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "from the repo")
	elsewhere := t.TempDir()
	res := runMain(t, elsewhere, "", "-C", r.Dir, "log", "--format=%s")
	if res.code != 0 || res.out != "from the repo\n" {
		t.Errorf("-C: %+v", res)
	}
	res = runMain(t, r.Dir, "", "-c", "core.abbrev=12", "rev-parse", "--short", "HEAD")
	if res.code != 0 || len(strings.TrimSpace(res.out)) != 12 {
		t.Errorf("-c: %+v", res)
	}
	res = runMain(t, elsewhere, "", "--git-dir="+r.Dir+"/.git", "log", "--format=%s")
	if res.code != 0 || res.out != "from the repo\n" {
		t.Errorf("--git-dir: %+v", res)
	}
}

func TestOwnCommandsAreNotPassedToGit(t *testing.T) {
	res := runMain(t, t.TempDir(), "", "version")
	if res.code != 0 || res.out != "gitdrop test\n" {
		t.Errorf("version: %+v", res)
	}
	// "help" with no topic, and no arguments at all, are gitdrop's own help.
	for _, args := range [][]string{{}, {"help"}, {"--help"}, {"-h"}} {
		res := runMain(t, t.TempDir(), "", args...)
		if res.code != 0 || !strings.Contains(res.out, "gitdrop") || !strings.Contains(res.out, "Available Commands") {
			t.Errorf("%v: %+v", args, res)
		}
	}
	// "help" about a git command goes to git.
	if res := runMain(t, t.TempDir(), "", "help", "-a"); res.code != 0 || !strings.Contains(res.out, "commit") || strings.Contains(res.out, "Available Commands") {
		t.Errorf("help -a: %.200q", res.out)
	}
}

func TestCommandsGitdropMustHandleAreNeverSilentlyPassedThrough(t *testing.T) {
	r := testutil.NewRepo(t)
	r.CommitFile("a.txt", "a\n", "first")
	before := r.Git("rev-parse", "HEAD")
	r.Write("b.txt", "b\n")
	r.Git("add", "b.txt")

	for _, name := range []string{"commit", "push", "force"} {
		res := runMain(t, r.Dir, "", name, "-m", "should not be created by plain git")
		if res.code != 1 || !strings.Contains(res.errOut, "not available yet") {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if after := r.Git("rev-parse", "HEAD"); after != before {
		t.Error("an unimplemented gitdrop command must not run git commit")
	}
}

func TestGlobalOptionsBeforeAGitdropCommandAreRefused(t *testing.T) {
	r := testutil.NewRepo(t)
	for _, args := range [][]string{
		{"-C", r.Dir, "commit", "-m", "x"},
		{"-c", "user.name=x", "push"},
		{"--git-dir=" + r.Dir + "/.git", "commit"},
	} {
		res := runMain(t, t.TempDir(), "", args...)
		if res.code != 2 || !strings.Contains(res.errOut, "global git option") {
			t.Errorf("%v: %+v", args, res)
		}
	}
}

func TestGitCannotBeRunReportsOurError(t *testing.T) {
	var out, errOut bytes.Buffer
	code := Main(Options{Out: &out, Err: &errOut, Dir: t.TempDir(), Git: &git.Runner{Executable: "git-not-installed-anywhere"}}, []string{"log"})
	if code != 1 || !strings.Contains(errOut.String(), "gitdrop:") || !strings.Contains(errOut.String(), "git") {
		t.Errorf("code=%d err=%q", code, errOut.String())
	}
}

func TestSplitGlobalOptions(t *testing.T) {
	cases := []struct {
		args      []string
		global    []string
		sub       string
		rest      []string
		globalSet bool
	}{
		{[]string{"log", "-p"}, nil, "log", []string{"-p"}, false},
		{[]string{"-C", "dir", "commit", "-m", "x"}, []string{"-C", "dir"}, "commit", []string{"-m", "x"}, true},
		{[]string{"-c", "a=b", "-C", "d", "status"}, []string{"-c", "a=b", "-C", "d"}, "status", nil, true},
		{[]string{"--no-pager", "--git-dir=/x", "log"}, []string{"--no-pager", "--git-dir=/x"}, "log", nil, true},
		{[]string{"--git-dir", "/x", "log"}, []string{"--git-dir", "/x"}, "log", nil, true},
		{[]string{"--version"}, []string{"--version"}, "", nil, true},
		{nil, nil, "", nil, false},
	}
	for _, tc := range cases {
		global, sub, rest := splitGlobalOptions(tc.args)
		if strings.Join(global, " ") != strings.Join(tc.global, " ") || sub != tc.sub || strings.Join(rest, " ") != strings.Join(tc.rest, " ") {
			t.Errorf("%v => %v | %q | %v", tc.args, global, sub, rest)
		}
	}
}
