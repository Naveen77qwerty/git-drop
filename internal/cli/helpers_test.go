package cli

import "github.com/spf13/cobra"

func failingCommand(err error) *cobra.Command {
	return &cobra.Command{
		Use:  "fail",
		RunE: func(*cobra.Command, []string) error { return err },
	}
}
