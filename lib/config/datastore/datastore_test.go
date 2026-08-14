package datastore

import (
	"testing"

	"github.com/ccontavalli/enkit/lib/config/revision"
	"github.com/stretchr/testify/assert"
)

func TestNewRequiresRNGWhenAtomic(t *testing.T) {
	store, err := New()
	assert.Nil(t, store)
	assert.ErrorIs(t, err, revision.ErrGeneratorRequired)
}
