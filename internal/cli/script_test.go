package cli

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

var updateScripts = flag.Bool("update-scripts", false, "rewrite failing cmp expectations in testdata/script with the actual output")

func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"gitdrop": func() {
			opts := Options{Version: "test"}
			// Scripts cannot give gitdrop a terminal; TEST_TTY=1 makes it
			// prompt as if they had, reading the answers from stdin.
			if os.Getenv("TEST_TTY") == "1" {
				opts.Interactive = func() bool { return true }
			}
			os.Exit(Main(opts, os.Args[1:]))
		},
	})
}

// TestScripts runs the scenarios in testdata/script. Each file is a story: the
// commands someone types and what they must see. To debug one:
//
//	go test ./internal/cli -run 'TestScripts/push_fifo' -v -testwork
//
// -v prints every command with its output; -testwork keeps the script's
// working directory (its path is printed as $WORK) so you can cd into the
// repositories and look around. GITDROP_TRACE=1 in a script (env
// GITDROP_TRACE=1) logs every Git command gitdrop runs.
func TestScripts(t *testing.T) {
	testscript.Run(t, testscript.Params{
		Dir:                 "testdata/script",
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
		UpdateScripts:       *updateScripts,
		Setup:               scriptSetup,
		Cmds: map[string]func(*testscript.TestScript, bool, []string){
			"gitat": cmdGitAt,
			"edit":  cmdEdit,
		},
	})
}

// scriptSetup gives every script a private home, Git identity and clock, so
// nothing depends on the machine running the tests.
func scriptSetup(env *testscript.Env) error {
	home := filepath.Join(env.WorkDir, ".home")
	vars := map[string]string{
		"HOME":                home,
		"XDG_CONFIG_HOME":     filepath.Join(home, ".config"),
		"XDG_STATE_HOME":      filepath.Join(home, ".local", "state"),
		"GITDROP_CONFIG":      filepath.Join(home, ".config", "gitdrop"),
		"GITDROP_STATE":       filepath.Join(home, ".local", "state", "gitdrop"),
		"GIT_CONFIG_GLOBAL":   filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Dev",
		"GIT_AUTHOR_EMAIL":    "dev@example.com",
		"GIT_COMMITTER_NAME":  "Dev",
		"GIT_COMMITTER_EMAIL": "dev@example.com",
		"GIT_EDITOR":          "true",
		"GIT_PAGER":           "cat",
		"TZ":                  "UTC",
		"LC_ALL":              "C",
		// The clock: 10:00 UTC on 22 December 2026, unless a script moves it.
		"GITDROP_NOW": "2026-12-22T10:00:00Z",
	}
	for k, v := range vars {
		env.Setenv(k, v)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	gitconfig := "[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n\tskippedCherryPicks = false\n"
	return os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(gitconfig), 0o600)
}

// gitat <time> <git args...> runs git with both commit dates set to time, for
// building history "made by hand" at a known moment.
func cmdGitAt(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) < 2 {
		ts.Fatalf("usage: gitat <RFC3339 time> <git args...>")
	}
	ts.Setenv("GIT_AUTHOR_DATE", args[0])
	ts.Setenv("GIT_COMMITTER_DATE", args[0])
	err := ts.Exec("git", args[1:]...)
	ts.Setenv("GIT_AUTHOR_DATE", "")
	ts.Setenv("GIT_COMMITTER_DATE", "")
	switch {
	case err != nil && !neg:
		ts.Fatalf("gitat: %v", err)
	case err == nil && neg:
		ts.Fatalf("gitat: unexpected success")
	}
}

// edit <file> <line> appends line to file, creating it if needed.
func cmdEdit(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 2 {
		ts.Fatalf("usage: edit <file> <line>")
	}
	f, err := os.OpenFile(ts.MkAbs(args[0]), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	ts.Check(err)
	_, err = f.WriteString(args[1] + "\n")
	ts.Check(err)
	ts.Check(f.Close())
}
