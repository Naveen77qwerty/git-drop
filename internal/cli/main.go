package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/spf13/cobra"
)

// cobraBuiltins are commands Cobra adds on its own when the tree runs.
var cobraBuiltins = map[string]bool{
	"help": true, "completion": true, "__complete": true, "__completeNoDesc": true,
}

// isOwn reports whether name is one of gitdrop's commands. Every name gitdrop
// owns is reserved: it never falls through to Git, because plain `git commit`
// or `git push` behind the user's back would skip scheduling and the guard.
func isOwn(root *cobra.Command, name string) bool {
	if cobraBuiltins[name] {
		return true
	}
	for _, c := range root.Commands() {
		if c.Name() == name || c.HasAlias(name) {
			return true
		}
	}
	return false
}

// gitValueOptions are git's global options that take their value as the next
// argument. (The "--name=value" spellings are a single argument.)
var gitValueOptions = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true,
	"--namespace": true, "--super-prefix": true, "--config-env": true,
}

// splitGlobalOptions separates git's global options (such as -C dir) from the
// subcommand and its arguments. sub is empty if there is no subcommand.
func splitGlobalOptions(args []string) (global []string, sub string, rest []string) {
	i := 0
	for i < len(args) {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		if gitValueOptions[a] {
			i++
		}
		i++
	}
	if i > len(args) {
		i = len(args)
	}
	global = args[:i]
	if i < len(args) {
		sub, rest = args[i], args[i+1:]
	}
	if len(global) == 0 {
		global = nil
	}
	return global, sub, rest
}

// Main is the process entry point. gitdrop's own commands run through the
// command tree; everything else is passed to git unchanged, with git's streams,
// output and exit status, so gitdrop can stand in for git day to day. It
// returns the process exit status.
func Main(opts Options, args []string) int {
	opts = opts.withDefaults()
	if err := guardRecursion(&opts); err != nil {
		return report(err, nil, opts.Err)
	}
	root := NewRootCommand(opts)

	global, sub, rest := splitGlobalOptions(args)
	own := isOwn(root, sub)
	// "gitdrop help log" asks git about log; only gitdrop's own topics stay here.
	if sub == "help" && len(rest) > 0 && !isOwn(root, rest[0]) {
		own = false
	}

	switch {
	case len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help")):
		root.SetArgs(args)
		return Execute(root, opts.Err)
	case sub == "git" && len(global) == 0:
		// The escape hatch: always Git, even for names gitdrop owns.
		return passThrough(opts, rest, false)
	case own && len(global) > 0:
		dir, ok := chdirOptions(opts, global)
		if !ok {
			return report(UsageError(fmt.Sprintf(
				"gitdrop %s accepts only -C <path> before it, not %s; run it from inside the repository",
				sub, strings.Join(global, " "))), root, opts.Err)
		}
		opts.Dir = dir
		root = NewRootCommand(opts)
		root.SetArgs(args[len(global):])
		return Execute(root, opts.Err)
	case own:
		root.SetArgs(args)
		return Execute(root, opts.Err)
	case len(args) == 1 && args[0] == "--version":
		// Git's line stays on stdout for scripts that parse git --version;
		// a person also sees which gitdrop answered.
		code := passThrough(opts, args, true)
		fmt.Fprintf(opts.Err, "gitdrop %s\n", opts.Version)
		return code
	default:
		return passThrough(opts, args, true)
	}
}

// chdirOptions applies global options made only of -C <path> pairs, each
// relative to the one before as in Git, and returns the directory to run in.
// ok is false if another global option is present.
func chdirOptions(opts Options, global []string) (dir string, ok bool) {
	dir, err := opts.dir()
	if err != nil {
		return "", false
	}
	for i := 0; i < len(global); i += 2 {
		if global[i] != "-C" || i+1 >= len(global) {
			return "", false
		}
		if p := global[i+1]; p != "" { // Git ignores an empty -C
			if !filepath.IsAbs(p) {
				p = filepath.Join(dir, p)
			}
			dir = p
		}
	}
	return dir, true
}

// passThrough runs git with args. When guard is set it first refuses an alias
// that would run a command gitdrop owns as plain Git (`gitdrop ci` with
// alias.ci=commit), and keeps help.autocorrect from turning a typo into such
// a command without asking.
func passThrough(opts Options, args []string, guard bool) int {
	dir, err := opts.dir()
	if err != nil {
		return report(err, nil, opts.Err)
	}
	if guard {
		var refuse error
		if args, refuse = guardAliases(opts, dir, args); refuse != nil {
			return report(refuse, nil, opts.Err)
		}
	}
	code, err := opts.Git.RunInteractive(context.Background(), dir, gitIO(opts), nil, args...)
	if err != nil {
		return report(GitError("cannot run git", err), nil, opts.Err)
	}
	return code
}

// guardAliases checks the alias for the subcommand and help.autocorrect with
// a single git config call. It returns the arguments to run.
func guardAliases(opts Options, dir string, args []string) ([]string, error) {
	global, sub, _ := splitGlobalOptions(args)
	if sub == "" {
		return args, nil
	}
	// Read with the global options (-C <repo>, -c alias.x=...), as the Git
	// run below will, and follow an alias of an alias.
	values, err := git.ConfigMatching(context.Background(), opts.Git, dir, `^(alias\..*|help\.autocorrect)$`, global...)
	if err != nil {
		return args, nil // no usable config (for example git missing): let git report it
	}
	root := NewRootCommand(opts)
	name := strings.ToLower(sub)
	for range 10 { // Git refuses deeper alias loops itself
		alias, ok := values["alias."+name]
		fields := strings.Fields(alias)
		if !ok || strings.HasPrefix(alias, "!") || len(fields) == 0 {
			break
		}
		if isOwn(root, fields[0]) && fields[0] != "help" {
			return nil, WithHint(UnsupportedError(fmt.Sprintf(
				"%q is a Git alias for %q, which gitdrop handles itself; running it as plain Git would skip gitdrop", name, alias)),
				fmt.Sprintf("run `gitdrop %s` instead, or `gitdrop git %s` for plain Git", alias, sub))
		}
		name = strings.ToLower(fields[0])
	}
	if !autocorrectRuns(values["help.autocorrect"]) {
		return args, nil
	}
	// Autocorrect would run its guess unasked; ask Git for suggestions only.
	out := append([]string{"-c", "help.autocorrect=0"}, global...)
	return append(out, args[len(global):]...), nil
}

func gitIO(opts Options) git.IO { return git.IO{In: opts.In, Out: opts.Out, Err: opts.Err} }

// autocorrectRuns reports whether a help.autocorrect value makes Git run its
// guess without asking: "immediate", a boolean true, or a nonzero number of
// deciseconds (negative means immediately). "prompt", "never" and 0 do not.
func autocorrectRuns(v string) bool {
	switch v = strings.ToLower(strings.TrimSpace(v)); v {
	case "immediate", "true", "yes", "on":
		return true
	}
	n, err := strconv.Atoi(v)
	return err == nil && n != 0
}

// maxDepth is how deeply gitdrop may run inside itself. Legitimate nesting is
// shallow (gitdrop push runs git push, whose hook runs gitdrop); a loop means
// the "git" gitdrop runs is gitdrop again, or a wrapper that calls it.
const maxDepth = 8

// guardRecursion refuses to run when gitdrop is calling itself through the
// "git" it runs, and passes its depth to every Git it starts (and so to the
// hooks and editors Git starts).
func guardRecursion(opts *Options) error {
	depth := 0
	if v, ok := opts.Env("GITDROP_DEPTH"); ok {
		depth, _ = strconv.Atoi(v)
	}
	if depth >= maxDepth {
		return WithHint(UnsupportedError(fmt.Sprintf("gitdrop is running inside itself %d levels deep: the git it runs seems to run gitdrop", depth)),
			"make sure `git` on PATH is the real Git, not gitdrop or a wrapper around it")
	}
	if self, err := os.Executable(); err == nil {
		if path, err := exec.LookPath(opts.Git.Executable); err == nil && sameFile(self, path) {
			return WithHint(UnsupportedError(fmt.Sprintf("%s is gitdrop itself, so gitdrop cannot run Git", path)),
				"put the real Git first on PATH; gitdrop must not be installed under the name git")
		}
	}
	r := *opts.Git
	r.Env = append(append([]string(nil), r.Env...), "GITDROP_DEPTH="+strconv.Itoa(depth+1))
	opts.Git = &r
	return nil
}

func sameFile(a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}
