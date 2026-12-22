package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Naveen77qwerty/git-drop/internal/git"
)

// gitdropOwn are commands answered by the gitdrop command tree itself.
var gitdropOwn = map[string]bool{
	"version": true, "help": true, "completion": true,
	"__complete": true, "__completeNoDesc": true,
}

// gitdropReserved are names gitdrop owns or will own. They are never handed to
// git: running plain `git commit` or `git push` behind the user's back would
// skip scheduling and the push guard. Remove a name from this list when its
// command is registered on the root command.
var gitdropReserved = map[string]bool{
	"commit": true, "force": true, "push": true,
	"queue": true, "plan": true, "limit": true,
	"setup": true, "doctor": true, "uninstall": true,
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
	root := NewRootCommand(opts)

	global, sub, rest := splitGlobalOptions(args)
	own := gitdropOwn[sub] || gitdropReserved[sub]
	// "gitdrop help log" asks git about log; only gitdrop's own topics stay here.
	if sub == "help" && len(rest) > 0 && !gitdropOwn[rest[0]] && !gitdropReserved[rest[0]] {
		own = false
	}

	switch {
	case len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help")):
		root.SetArgs(args)
		return Execute(root, opts.Err)
	case own && len(global) > 0:
		return report(UsageError(fmt.Sprintf(
			"gitdrop %s does not accept a global git option (%s) before it; run it from inside the repository",
			sub, strings.Join(global, " "))), root, opts.Err)
	case gitdropReserved[sub]:
		return report(UnsupportedError(fmt.Sprintf("gitdrop %s is not available yet", sub)), root, opts.Err)
	case own:
		root.SetArgs(args)
		return Execute(root, opts.Err)
	default:
		return passThrough(opts, args)
	}
}

func passThrough(opts Options, args []string) int {
	dir := opts.Dir
	if dir == "" {
		var err error
		if dir, err = os.Getwd(); err != nil {
			return report(StateError("cannot determine the working directory", err), nil, opts.Err)
		}
	}
	code, err := opts.Git.RunInteractive(context.Background(), dir, gitIO(opts), nil, args...)
	if err != nil {
		return report(GitError("cannot run git", err), nil, opts.Err)
	}
	return code
}

func gitIO(opts Options) git.IO { return git.IO{In: opts.In, Out: opts.Out, Err: opts.Err} }
