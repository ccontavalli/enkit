package state_test

import (
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/lib/testutil"
	"github.com/ccontavalli/enkit/machinist/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadInController(t *testing.T) {
	rng := rand.New(srand.Source)
	rngName := func() string {
		return strconv.Itoa(rng.Int())
	}
	t.Run("Test consecutive read ins", func(t *testing.T) {
		rname := filepath.Join(testutil.TempDir(t), "state.json")
		for i := 0; i < 10; i++ {
			_, err := state.ReadInController(rname)
			assert.Nil(t, err)
		}
	})

	t.Run("Test Consecutive writes", func(t *testing.T) {
		rname := filepath.Join(testutil.TempDir(t), "state.json")
		for i := 0; i < 10; i++ {
			m := &state.MachineController{Machines: []*state.Machine{}}
			err := state.WriteController(m, rname)
			assert.Nil(t, err)
			assert.Nil(t, state.AddMachine(m, &state.Machine{Name: rngName()}))
		}
	})

	t.Run("Consecutive Read Writes", func(t *testing.T) {
		rname := filepath.Join(testutil.TempDir(t), "state.json")
		m := &state.MachineController{Machines: []*state.Machine{}}
		var err error
		for i := 0; i < 10; i++ {
			m, err = state.ReadInController(rname)
			assert.Nil(t, err)
			assert.Nil(t, state.AddMachine(m, &state.Machine{Name: rngName()}))
			err = state.WriteController(m, rname)
			assert.Nil(t, err)
		}
		assert.Equal(t, 10, len(m.Machines))
	})

	t.Run("Invalid Marshal", func(t *testing.T) {
		path := filepath.Join(testutil.TempDir(t), "state.json")
		require.NoError(t, os.WriteFile(path, []byte("not json"), 0600))
		_, err := state.ReadInController(path)
		assert.NotNil(t, err)
	})
}
