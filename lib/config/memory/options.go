package memory

import (
	"math/rand"

	"github.com/ccontavalli/enkit/lib/config/revision"
)

type options struct {
	atomic    bool
	rng       *rand.Rand
	revisions *revision.Generator
}

// Modifier configures an in-memory store, loader, or workspace.
type Modifier func(*options)

// WithAtomic enables or disables atomic descriptor operations. They are
// enabled by default.
func WithAtomic(enabled bool) Modifier {
	return func(options *options) {
		options.atomic = enabled
	}
}

// WithRng sets the RNG used to initialize per-record revisions.
func WithRng(rng *rand.Rand) Modifier {
	return func(options *options) {
		options.rng = rng
	}
}

func applyOptions(mods ...Modifier) (options, error) {
	result := options{atomic: true}
	for _, mod := range mods {
		if mod != nil {
			mod(&result)
		}
	}
	if result.atomic {
		var err error
		result.revisions, err = revision.NewGenerator(result.rng)
		if err != nil {
			return options{}, err
		}
	}
	return result, nil
}
