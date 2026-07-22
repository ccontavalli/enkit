package kcobra

import (
	"errors"
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

func TestRunFinalizesBeforeErrorExit(t *testing.T) {
	root := &cobra.Command{
		Use: "test",
		RunE: func(*cobra.Command, []string) error {
			return errors.New("command failed")
		},
	}
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)

	finalized := false
	exitCode := 0

	Run(root,
		WithArgs([]string{"test"}),
		withExitProcess(func(code int) {
			exitCode = code
		}),
		WithFinalizer(func() error {
			finalized = true
			return nil
		}),
	)

	assert.True(t, finalized)
	assert.Equal(t, 1, exitCode)
}

func TestRunnerUsesFlagSetFinalizers(t *testing.T) {
	root := &cobra.Command{Use: "test", Run: func(*cobra.Command, []string) {}}
	set, _, run := Runner(root, []string{"test"})

	finalized := false
	set.AddFinalizer(func() error {
		finalized = true
		return nil
	})
	run(set, nil, nil)

	assert.True(t, finalized)
}

func TestRunnerUsesHiddenFlagSetFinalizers(t *testing.T) {
	root := &cobra.Command{Use: "test", Run: func(*cobra.Command, []string) {}}
	set, _, run := Runner(root, []string{"test"})
	hidden := HideFlags(set)

	finalized := false
	hidden.AddFinalizer(func() error {
		finalized = true
		return nil
	})
	run(hidden, nil, nil)

	assert.True(t, finalized)
}
