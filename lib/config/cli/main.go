// Package configcli provides reusable config-store Cobra commands.
package configcli

import (
	"github.com/ccontavalli/enkit/lib/config/commands"
	"github.com/spf13/cobra"
)

// NewCommand creates a standalone config-store command tree.
func NewCommand() *cobra.Command {
	return commands.NewRoot().Command
}

// NewSubcommand creates the config subtree used by enstore.
func NewSubcommand() *cobra.Command {
	return NewCommand()
}

// AddCommands registers config-store operations on root.
func AddCommands(root *cobra.Command) {
	commands.AddCommands(root)
}
