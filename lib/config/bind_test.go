package config_test

import (
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/stretchr/testify/require"
)

func TestBindingRetainsAtomicReadDescriptor(t *testing.T) {
	store := memoryStore(t)

	_, err := store.Marshal(config.Key("item"), atomicConfig{Value: "initial"})
	require.NoError(t, err)

	binding := config.Bind(store, config.Atomic(config.Key("item")))
	var value atomicConfig
	require.NoError(t, binding.Unmarshal(&value))
	value.Value = "updated"
	require.NoError(t, binding.Marshal(value))
	value.Value = "updated again"
	require.NoError(t, binding.Marshal(value))

	var stored atomicConfig
	_, err = store.Unmarshal(config.Key("item"), &stored)
	require.NoError(t, err)
	require.Equal(t, "updated again", stored.Value)
}

func TestBindingRetainsAtomicWriteDescriptor(t *testing.T) {
	store := memoryStore(t)
	binding := config.Bind(store, config.Key("item"))

	require.NoError(t, binding.Marshal(atomicConfig{Value: "initial"}))
	_, err := store.Marshal(config.Key("item"), atomicConfig{Value: "external update"})
	require.NoError(t, err)

	err = binding.Marshal(atomicConfig{Value: "stale update"})
	require.ErrorIs(t, err, config.ErrConflict)
}
