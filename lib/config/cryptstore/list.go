package cryptstore

import (
	"sort"

	"github.com/ccontavalli/enkit/lib/config"
)

func listDecodedKeys(loader config.Loader, downstream func(...config.ListModifier) ([]string, error), keyCodec config.KeyCodec, mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if optimizing, ok := keyCodec.(ListOptimizingKeyCodec); ok {
		keys, optimized, err := optimizing.List(downstream, *opts)
		if err != nil {
			return nil, err
		}
		return opts.FinalizeKeys(loader, keys, optimized)
	}

	keys, err := downstream()
	if err != nil {
		return nil, err
	}
	decoded := make([]string, len(keys))
	for i, key := range keys {
		decodedKey, err := keyCodec.Decode(key)
		if err != nil {
			return nil, err
		}
		decoded[i] = decodedKey
	}
	sort.Strings(decoded)
	return opts.FinalizeKeys(loader, decoded, 0)
}
