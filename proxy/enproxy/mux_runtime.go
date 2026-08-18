package enproxy

import (
	"fmt"
	"net/http"

	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/proxy/amux/amuxie"
	"github.com/ccontavalli/enkit/proxy/httpp"
)

func buildMuxRouteTables(desired *desiredState, plans map[string]modulePlan) (map[string][]httpp.Binding, error) {
	tables := make(map[string][]httpp.Binding, len(desired.RouteTables))
	for _, table := range desired.RouteTables {
		bindings := []httpp.Binding{}
		seen := map[string]int{}
		for _, route := range table.Routes {
			register := func(from *httpp.HostPath, label string, handler http.Handler) error {
				mount := route.Target.From
				if from != nil {
					mount = *from
				}

				handler = desired.Security.wrap(route.Target, handler)
				expanded, _ := httpp.BindingsForMapping(httpp.Mapping{
					From: mount,
					To:   label,
				}, handler)
				for _, binding := range expanded {
					bkey := routeBindingKey(binding)
					if previous, found := seen[bkey]; found {
						return fmt.Errorf(
							"duplicate route %q on host %q already defined by mapping entry %d",
							binding.Path, binding.Host, previous,
						)
					}
					seen[bkey] = route.Index
					bindings = append(bindings, binding)
				}
				return nil
			}

			plan := plans[route.ModuleID]
			if err := plan.Map(route.Target, register); err != nil {
				if table.Legacy {
					return nil, fmt.Errorf("error in mapping entry %d - %w", route.Index, err)
				}
				return nil, fmt.Errorf("error in mux %q mapping entry %d - %w", table.Name, route.Index, err)
			}
		}
		tables[table.Name] = bindings
	}
	return tables, nil
}

func listenerHandlers(specs []normalizedListenerSpec, tables map[string][]httpp.Binding, log logger.Logger) (map[string]http.Handler, error) {
	handlers := make(map[string]http.Handler, len(specs))
	for _, spec := range specs {
		seen := map[string]string{}
		bindings := []httpp.Binding{}
		for _, name := range spec.Muxes {
			table, found := tables[name]
			if !found {
				return nil, fmt.Errorf("listener %q references unknown mux %q", spec.Name, name)
			}
			for _, binding := range table {
				key := routeBindingKey(binding)
				if previous, found := seen[key]; found {
					return nil, fmt.Errorf(
						"listener %q combines duplicate route %q on host %q from mux %q already defined by mux %q",
						spec.Name,
						binding.Path,
						binding.Host,
						name,
						previous,
					)
				}
				seen[key] = name
				bindings = append(bindings, binding)
			}
		}

		mux := amuxie.New()
		httpp.InstallBindings(mux, log, bindings)
		handlers[spec.Name] = mux
	}
	return handlers, nil
}

func routeBindingKey(binding httpp.Binding) string {
	return binding.Host + "\x00" + binding.Path
}
