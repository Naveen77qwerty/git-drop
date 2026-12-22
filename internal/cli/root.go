// Package cli wires the git-drop command line. Commands parse input and call
// domain packages; they hold no scheduling or Git logic themselves.
package cli

import (
	"fmt"
	"io"
	"os"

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
	return o
}

// NewRootCommand builds the git-drop command tree.
func NewRootCommand(opts Options) *cobra.Command {
	opts = opts.withDefaults()

	root := &cobra.Command{
		Use:   "git-drop",
		Short: "Schedule Git commits across days with daily limits",
		Long: `git-drop is a local-first Git commit scheduler. It assigns commits UTC
timestamps so no day exceeds its limit, and keeps future-scheduled commits
from being pushed early.

Git runs this executable as a subcommand, so "git drop <command>" and
"git-drop <command>" are equivalent.`,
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
		Short: "Print the git-drop version",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "git-drop %s\n", opts.Version)
			return err
		},
	}
}
