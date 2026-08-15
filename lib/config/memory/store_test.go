package memory

import (
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/stretchr/testify/assert"
)

type sampleValue struct {
	Name string
}

func TestStoreWithoutAtomicRetainsPointer(t *testing.T) {
	store := newStoreTest(t, WithAtomic(false))
	value := &sampleValue{Name: "a"}
	_, err := store.Marshal(config.Key("k"), value)
	assert.NoError(t, err)

	value.Name = "b"

	var out sampleValue
	_, err = store.Unmarshal(config.Key("k"), &out)
	assert.NoError(t, err)
	assert.Equal(t, "b", out.Name)
}

func TestAtomicStoreRetainsMutableReferences(t *testing.T) {
	type mutableValue struct {
		Names map[string]string
	}

	store := newStoreTest(t)
	original := &mutableValue{Names: map[string]string{"name": "initial"}}

	_, err := store.Marshal(config.Key("k"), original)
	assert.NoError(t, err)
	original.Names["name"] = "outside"

	var observed mutableValue
	desc, err := store.Unmarshal(config.Atomic(config.Key("k")), &observed)
	assert.NoError(t, err)
	assert.Equal(t, "outside", observed.Names["name"])

	observed.Names["name"] = "updated"
	var stored mutableValue
	_, err = store.Unmarshal(config.Key("k"), &stored)
	assert.NoError(t, err)
	assert.Equal(t, "updated", stored.Names["name"])

	_, err = store.Marshal(desc, observed)
	assert.NoError(t, err)
	var afterCommit mutableValue
	_, err = store.Unmarshal(config.Key("k"), &afterCommit)
	assert.NoError(t, err)
	assert.Equal(t, "updated", afterCommit.Names["name"])
}

func TestStoreRoundTripValue(t *testing.T) {
	store := newStoreTest(t)
	value := sampleValue{Name: "value"}
	_, err := store.Marshal(config.Key("k"), value)
	assert.NoError(t, err)

	var out sampleValue
	_, err = store.Unmarshal(config.Key("k"), &out)
	assert.NoError(t, err)
	assert.Equal(t, value, out)
}

func TestStoreTypeMismatch(t *testing.T) {
	store := newStoreTest(t)
	value := sampleValue{Name: "value"}
	_, err := store.Marshal(config.Key("k"), value)
	assert.NoError(t, err)

	var out int
	desc, err := store.Unmarshal(config.Key("k"), &out)
	assert.Error(t, err)
	assert.Nil(t, desc)
}
