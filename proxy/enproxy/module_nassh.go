package enproxy

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/ccontavalli/enkit/lib/srand"

	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/nasshp"
	"github.com/ccontavalli/enkit/proxy/utils"
)

type nasshModuleAdapter struct {
	defaultRelayHost string
}

func (nasshModuleAdapter) Kind() string {
	return "nassh"
}

func (nasshModuleAdapter) Matches(target Target) bool {
	return target.Nassh != nil
}

func (nasshModuleAdapter) ModuleNames(config *Config) []string {
	return moduleNamesFromMap(config.NasshModules)
}

func (adapter nasshModuleAdapter) NormalizeTarget(config *Config, ix int, mapping Mapping) (Target, error) {
	target, err := adapter.normalizeTarget(config, ix, mapping)
	if err != nil {
		return Target{}, err
	}
	return Target{Nassh: &target}, nil
}

func (adapter nasshModuleAdapter) Check(config *Config, ix int, mapping Mapping, warnings *Warnings) error {
	if _, err := resolveModule(adapter.Kind(), config.NasshModules, mapping.Module); err != nil {
		return err
	}

	path := strings.TrimSpace(mapping.From.Path)
	if path == "" {
		path = "/"
	}
	if path != "/" {
		return fmt.Errorf("nassh targets must be mounted on /")
	}
	return nil
}

func (adapter nasshModuleAdapter) Build(build *moduleBuild, ix int, mapping Mapping) error {
	moduleName := canonicalModuleName(mapping.Module)
	module, err := resolveModule(adapter.Kind(), build.config.NasshModules, mapping.Module)
	if err != nil {
		return fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}

	nassh := mapping.Target.Nassh
	if nassh == nil {
		return fmt.Errorf("error in mapping entry %d - nassh target is missing", ix)
	}
	if strings.TrimSpace(nassh.RelayHost) == "" {
		return fmt.Errorf("error in mapping entry %d - nassh target is missing a relay host", ix)
	}

	key, err := jsonKey(module)
	if err != nil {
		return fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}

	copy := *nassh
	return build.addRoute(ix, adapter.Kind(), moduleName, key, &nasshDesiredModule{
		id:   moduleID(adapter.Kind(), moduleName),
		key:  key,
		rng:  build.ep.rng,
		mods: build.ep.nmods,
	}, moduleTargetFromMapping(mapping, &copy))
}

func (adapter nasshModuleAdapter) normalizeTarget(config *Config, ix int, mapping Mapping) (NasshTarget, error) {
	module, err := resolveModule(adapter.Kind(), config.NasshModules, mapping.Module)
	if err != nil {
		return NasshTarget{}, fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}

	nassh := mapping.Target.Nassh
	if nassh == nil {
		return NasshTarget{}, fmt.Errorf("error in mapping entry %d - nassh target is missing", ix)
	}

	normalized := *nassh
	normalized.RelayHost = resolveNasshRelayHost(adapter.defaultRelayHost, module, mapping)
	if normalized.RelayHost == "" {
		return NasshTarget{}, fmt.Errorf("error in mapping entry %d - nassh target is missing a relay host", ix)
	}

	return normalized, nil
}

func resolveNasshRelayHost(defaultRelayHost string, module NasshModule, mapping Mapping) string {
	if mapping.Target.Nassh != nil {
		if relay := strings.TrimSpace(mapping.Target.Nassh.RelayHost); relay != "" {
			return relay
		}
	}
	if relay := strings.TrimSpace(module.RelayHost); relay != "" {
		return relay
	}
	if relay := strings.TrimSpace(mapping.From.Host); relay != "" {
		return relay
	}
	if relay := strings.TrimSpace(defaultRelayHost); relay != "" {
		return relay
	}
	return ""
}

type nasshDesiredModule struct {
	id   string
	key  string
	rng  srand.Rand
	mods []nasshp.Modifier
}

func (dm *nasshDesiredModule) ID() string {
	return dm.id
}

func (dm *nasshDesiredModule) Reconcile(previous runtimeModule) (runtimeModule, bool, error) {
	if existing, ok := previous.(*nasshRuntimeModule); ok && existing.key == dm.key {
		return existing, true, nil
	}

	proxy, err := nasshp.New(dm.rng, nil, dm.mods...)
	if err != nil {
		return nil, false, err
	}

	return &nasshRuntimeModule{
		id:    dm.id,
		key:   dm.key,
		proxy: proxy,
	}, false, nil
}

type nasshRuntimeModule struct {
	id     string
	key    string
	proxy  *nasshp.NasshProxy
	cancel context.CancelFunc
}

func (nm *nasshRuntimeModule) ID() string {
	return nm.id
}

func (nm *nasshRuntimeModule) Plan() (modulePlan, error) {
	return &nasshPlan{module: nm}, nil
}

type nasshPlan struct {
	module *nasshRuntimeModule
}

func (np *nasshPlan) Map(target moduleTarget, register RouteRegistrar) error {
	nassh, ok := target.Config.(*NasshTarget)
	if !ok || nassh == nil {
		return fmt.Errorf("nassh target is missing")
	}

	relayHost := utils.NormalizeHost(nassh.RelayHost)
	host := utils.NormalizeHost(target.From.Host)
	if err := register(&httpp.HostPath{Host: host, Path: "/cookie"}, "nasshp://cookie", np.module.proxy.ServeCookieForRelayHost(relayHost)); err != nil {
		return err
	}
	if err := register(&httpp.HostPath{Host: host, Path: "/proxy"}, "nasshp://proxy", http.HandlerFunc(np.module.proxy.ServeProxy)); err != nil {
		return err
	}
	if err := register(&httpp.HostPath{Host: host, Path: "/connect"}, "nasshp://connect", http.HandlerFunc(np.module.proxy.ServeConnect)); err != nil {
		return err
	}
	return nil
}

func (np *nasshPlan) Domains() []string {
	return nil
}

func (np *nasshPlan) Commit() {
	nm := np.module
	if nm.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		nm.cancel = cancel
		go nm.proxy.Run(ctx)
	}
}

func (nm *nasshRuntimeModule) Close() error {
	if nm.cancel != nil {
		nm.cancel()
		nm.cancel = nil
	}
	return nil
}

func (nm *nasshRuntimeModule) RegisterMetrics(metrics utils.MetricRegistry) {
	nm.proxy.RegisterMetrics(metrics)
}
