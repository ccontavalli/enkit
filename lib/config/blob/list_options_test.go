package blob

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListOptionsFinalizeWithoutCallbackReturnsResults(t *testing.T) {
	descs := []Descriptor{Key("one"), Key("two")}

	got, err := (&ListOptions{}).Finalize(descs)

	require.NoError(t, err)
	assert.Equal(t, descs, got)
}

func TestListOptionsFinalizeStreamsKeysWithoutData(t *testing.T) {
	var seen []string
	opts := &ListOptions{Key: func(desc Descriptor, data []byte) error {
		assert.Nil(t, data)
		seen = append(seen, desc.Key())
		return nil
	}}

	got, err := opts.Finalize([]Descriptor{Key("one"), Key("two")})

	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
	assert.Equal(t, []string{"one", "two"}, seen)
}

func TestListOptionsFinalizeKeysPropagatesCallbackError(t *testing.T) {
	want := errors.New("stop")
	var seen []string
	opts := &ListOptions{Key: func(desc Descriptor, data []byte) error {
		assert.Nil(t, data)
		seen = append(seen, desc.Key())
		if desc.Key() == "two" {
			return want
		}
		return nil
	}}

	got, err := opts.FinalizeKeys([]string{"one", "two", "three"})

	assert.ErrorIs(t, err, want)
	assert.Nil(t, got)
	assert.Equal(t, []string{"one", "two"}, seen)
}

func TestWithKeyNilIsNoOp(t *testing.T) {
	opts := &ListOptions{}
	require.NoError(t, (ListModifiers{nil, WithKey(nil)}).Apply(opts))
	assert.Nil(t, opts.Key)
}
