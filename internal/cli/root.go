// Package cli wires the gitdrop command line. Commands parse input and call
// domain packages; they hold no scheduling or Git logic themselves.
package cli

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/config"
	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// DefaultVersion is reported when no version is injected at build time.
const DefaultVersion = "dev"

// Options supplies the process boundary (streams, clock, environment) to the
// command tree so tests never touch process-global state.
type Options struct {
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
	Version string
	// Dir is the working directory commands run in. Empty means the process's.
	Dir string
	// Git runs the native git executable. Nil means "git" from PATH.
	Git *git.Runner
	// Now is the clock. Nil means GITDROP_NOW (an RFC 3339 time, for tests
	// and debugging) if set, else the system clock.
	Now func() time.Time
	// Env looks up environment variables. Nil means os.LookupEnv.
	Env config.Env
	// Home is the user's home directory. Empty means os.UserHomeDir.
	Home string
	// Interactive reports whether the user can answer a prompt. Nil means
	// "stdin is a terminal".
	Interactive func() bool
}

func (o Options) withDefaults() Options {
	if o.In == nil {
		o.In = os.Stdin
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.Err == nil {
		o.Err = os.Stderr
	}
	if o.Version == "" {
		o.Version = DefaultVersion
	}
	if o.Git == nil {
		o.Git = git.NewRunner()
	}
	if o.Env == nil {
		o.Env = os.LookupEnv
	}
	if o.Now == nil {
		env, errw := o.Env, o.Err
		var warn sync.Once
		o.Now = func() time.Time {
			if v, ok := env("GITDROP_NOW"); ok && v != "" {
				t, err := time.Parse(time.RFC3339, v)
				if err == nil {
					return t
				}
				warn.Do(func() {
					fmt.Fprintf(errw, "gitdrop: GITDROP_NOW=%q is not an RFC 3339 time (2026-12-22T10:00:00Z); using the real clock\n", v)
				})
			}
			return time.Now()
		}
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Interactive == nil {
		in := o.In
		o.Interactive = func() bool { return isTerminal(in) }
	}
	return o
}

// isTerminal reports whether r is a terminal. (Being a character device is not
// enough: /dev/null is one, and IDEs run Git with it as stdin.)
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// dir returns the directory commands run in.
func (o Options) dir() (string, error) {
	if o.Dir != "" {
		return o.Dir, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", StateError("cannot determine the working directory", err)
	}
	return dir, nil
}

// now returns the current time in whole UTC seconds.
func (o Options) now() time.Time { return o.Now().UTC().Truncate(time.Second) }

// NewRootCommand builds the gitdrop command tree.
func NewRootCommand(opts Options) *cobra.Command {
	opts = opts.withDefaults()

	root := &cobra.Command{
		Use:   "gitdrop",
		Short: "Git with a clock: daily commit limits, scheduled commits, a FIFO push queue",
		Long: `gitdrop is Git with a clock. Commits made with gitdrop get timestamps so
no day goes over its limit (20 per repository unless changed); a full day's
commits move to the next day with room. Days run in one time zone, UTC unless
"gitdrop limit --timezone" picks another. Each branch's local commits form a
first-in, first-out queue that "gitdrop push" drains as their time comes, and
a pre-push hook keeps plain "git push" from sending anything early.

merge, rebase, cherry-pick, revert and pull run Git with dates that keep each
branch in order; "gitdrop pr" keeps local pull requests. Anything gitdrop does
not handle itself is passed to Git unchanged, so "gitdrop log" is "git log";
"gitdrop git <args>" always runs Git.`,
		Args:          rejectUnknownCommand,
		RunE:          func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetFlagErrorFunc(flagError)
	root.SetIn(opts.In)
	root.SetOut(opts.Out)
	root.SetErr(opts.Err)

	root.AddCommand(newVersionCommand(opts))
	addCommands(root, opts)
	return root
}

func newVersionCommand(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the gitdrop version",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "gitdrop %s\n", opts.Version)
			return err
		},
	}
}
