package blob

import (
	"math/rand"

	"github.com/ccontavalli/enkit/lib/config/memory"
)

func memoryLoaderTest() *memory.Loader {
	loader, err := memory.Open(memory.WithRng(rand.New(rand.NewSource(1))))
	if err != nil {
		panic(err)
	}
	return loader
}

func memoryWorkspaceTest() *memory.Workspace {
	workspace, err := memory.NewMarshal(memory.WithRng(rand.New(rand.NewSource(1))))
	if err != nil {
		panic(err)
	}
	return workspace
}
