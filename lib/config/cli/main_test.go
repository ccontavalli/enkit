package configcli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConstructorsAndAddCommandsBuildFreshTrees(t *testing.T) {
	for range 2 {
		command := NewCommand()
		found, _, err := command.Find([]string{"list"})
		require.NoError(t, err)
		assert.Equal(t, "list", found.Name())
	}

	root := &cobra.Command{Use: "root"}
	AddCommands(root)
	found, _, err := root.Find([]string{"backup"})
	require.NoError(t, err)
	assert.Equal(t, "backup", found.Name())
}
