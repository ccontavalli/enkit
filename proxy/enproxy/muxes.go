package enproxy

import (
	"fmt"
	"sort"
)

type configMux struct {
	Name    string
	Mapping []Mapping
	Legacy  bool
}

func sortedMuxNames(muxes map[string]Mux) []string {
	names := make([]string, 0, len(muxes))
	for name := range muxes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func effectiveMuxes(config Config) []configMux {
	muxes := []configMux{}
	if len(config.Mapping) > 0 {
		muxes = append(muxes, configMux{
			Name:    defaultMuxName,
			Mapping: config.Mapping,
			Legacy:  true,
		})
	}
	if len(config.Muxes) == 0 {
		return muxes
	}
	for _, name := range sortedMuxNames(config.Muxes) {
		mux := config.Muxes[name]
		muxes = append(muxes, configMux{
			Name:    name,
			Mapping: mux.Mapping,
		})
	}
	return muxes
}

func muxMappingLabel(mux configMux, ix int) string {
	if mux.Legacy {
		return fmt.Sprintf("mapping entry %d", ix)
	}
	return fmt.Sprintf("mux %q mapping entry %d", mux.Name, ix)
}

func allMuxMappings(config Config) []Mapping {
	var out []Mapping
	for _, mux := range effectiveMuxes(config) {
		out = append(out, mux.Mapping...)
	}
	return out
}
