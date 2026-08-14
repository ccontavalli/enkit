package config_test

import (
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/stretchr/testify/require"
)

func TestBindingRetainsAtomicReadDescriptor(t *testing.T) {
	store := memoryStore(t)
	require.NoError(t, store.Marshal(config.Key("item"), atomicConfig{Value: "initial"}))

	binding := config.Bind(store, config.Atomic(config.Key("item")))
	var value atomicConfig
	require.NoError(t, binding.Unmarshal(&value))
	value.Value = "updated"
	require.NoError(t, binding.Marshal(value))

	var stored atomicConfig
	_, err := store.Unmarshal(config.Key("item"), &stored)
	require.NoError(t, err)
	require.Equal(t, "updated", stored.Value)
}
