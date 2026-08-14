package config_test

import (
	"math/rand"
	"testing"

	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/stretchr/testify/require"
)

func configTestRng() *rand.Rand { return rand.New(rand.NewSource(1)) }

func memoryModifiers(mods []memory.Modifier) []memory.Modifier {
	return append(mods, memory.WithRng(configTestRng()))
}

func memoryLoader(t testing.TB, mods ...memory.Modifier) *memory.Loader {
	loader, err := memory.Open(memoryModifiers(mods)...)
	require.NoError(t, err)
	return loader
}

func memoryStore(t testing.TB, mods ...memory.Modifier) *memory.Store {
	store, err := memory.NewStore(memoryModifiers(mods)...)
	require.NoError(t, err)
	return store
}

func memoryRaw(t testing.TB, mods ...memory.Modifier) *memory.Backend {
	workspace, err := memory.NewRaw(memoryModifiers(mods)...)
	require.NoError(t, err)
	return workspace
}

func memoryMarshal(t testing.TB, mods ...memory.Modifier) *memory.Workspace {
	workspace, err := memory.NewMarshal(memoryModifiers(mods)...)
	require.NoError(t, err)
	return workspace
}
