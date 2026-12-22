package cli

import "github.com/spf13/cobra"

// addCommands registers gitdrop's own commands. Every name registered here is
// reserved: Main never passes it to Git (see isOwn).
func addCommands(root *cobra.Command, opts Options) {
	root.AddGroup(
		&cobra.Group{ID: "commit", Title: "Making commits on a schedule:"},
		&cobra.Group{ID: "branch", Title: "Combining branches (dates kept in order):"},
		&cobra.Group{ID: "queue", Title: "The push queue:"},
		&cobra.Group{ID: "setup", Title: "Setting up:"},
	)
	add := func(group string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("commit", newCommitCommand(opts), newForceCommand(opts), newRevertCommand(opts))
	add("branch", newMergeCommand(opts), newRebaseCommand(opts), newCherryPickCommand(opts),
		newPullCommand(opts), newPRCommand(opts))
	add("queue", newQueueCommand(opts), newPlanCommand(opts), newPushCommand(opts))
	add("setup", newSetupCommand(opts), newUninstallCommand(opts), newLimitCommand(opts),
		newDoctorCommand(opts))
	root.AddCommand(newPrePushCommand(opts))
}
