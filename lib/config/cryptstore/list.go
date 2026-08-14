package cryptstore

import (
	"sort"

	"github.com/ccontavalli/enkit/lib/config"
)

func listDecodedKeys(read func(config.Descriptor) (config.Descriptor, []byte, error), downstream func(...config.ListModifier) ([]string, error), keyCodec config.KeyCodec, mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	callback, needsData := opts.SelectedCallback()
	if callback != nil && !needsData && opts.Unmarshal == nil &&
		opts.StartFrom == "" && opts.Offset == 0 && opts.Limit == 0 {
		_, err := downstream(config.WithKey(func(desc config.Descriptor, _ []byte) error {
			decoded, err := keyCodec.Decode(desc.Key())
			if err != nil {
				return err
			}
			return callback(config.Key(decoded), nil)
		}))
		if err != nil {
			return nil, err
		}
		return opts.FinalizeKeys(read, nil, 0)
	}
	if optimizing, ok := keyCodec.(ListOptimizingKeyCodec); ok && !(callback != nil && needsData) {
		keys, optimized, err := optimizing.List(downstream, *opts)
		if err != nil {
			return nil, err
		}
		return opts.FinalizeKeys(read, keys, optimized)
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
	return opts.FinalizeKeys(read, decoded, 0)
}
