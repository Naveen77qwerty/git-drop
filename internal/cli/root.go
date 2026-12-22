// Package cli wires the gitdrop command line. Commands parse input and call
// domain packages; they hold no scheduling or Git logic themselves.
package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/spf13/cobra"
)

// DefaultVersion is reported when no version is injected at build time.
const DefaultVersion = "dev"

// Options supplies the process boundary (streams, version) to the command
// tree so tests never touch process-global stdout or stdin.
type Options struct {
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
	Version string
	// Dir is the working directory commands run in. Empty means the process's.
	Dir string
	// Git runs the native git executable. Nil means "git" from PATH.
	Git *git.Runner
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
	return o
}

// NewRootCommand builds the gitdrop command tree.
func NewRootCommand(opts Options) *cobra.Command {
	opts = opts.withDefaults()

	root := &cobra.Command{
		Use:   "gitdrop",
		Short: "Schedule Git commits across days with daily limits",
		Long: `gitdrop is a local-first Git commit scheduler. It assigns commits UTC
timestamps so no day exceeds its limit, and keeps future-scheduled commits
from being pushed early.

Anything gitdrop does not handle itself is passed to Git unchanged, so
"gitdrop log" is "git log" and gitdrop can stand in for git day to day.`,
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
