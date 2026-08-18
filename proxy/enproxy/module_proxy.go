package enproxy

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/utils"
)

type proxyModuleAdapter struct{}

func (proxyModuleAdapter) Kind() string {
	return "proxy"
}

func (proxyModuleAdapter) Matches(target Target) bool {
	return target.Proxy != nil
}

func (proxyModuleAdapter) ModuleNames(config *Config) []string {
	return moduleNamesFromMap(config.ProxyModules)
}

func (adapter proxyModuleAdapter) Check(config *Config, ix int, mapping Mapping, warnings *Warnings) error {
	module, err := resolveModule(adapter.Kind(), config.ProxyModules, mapping.Module)
	if err != nil {
		return err
	}
	_, err = resolveProxyTarget(module, moduleTargetFromMapping(mapping, mapping.Target.Proxy))
	return err
}

func (proxyModuleAdapter) NormalizeTarget(config *Config, ix int, mapping Mapping) (Target, error) {
	proxy := mapping.Target.Proxy
	if proxy == nil {
		return Target{}, fmt.Errorf("proxy target is missing")
	}
	copy := *proxy
	return Target{Proxy: &copy}, nil
}

func (adapter proxyModuleAdapter) Build(build *moduleBuild, ix int, mapping Mapping) error {
	moduleName := canonicalModuleName(mapping.Module)
	module, err := resolveModule(adapter.Kind(), build.config.ProxyModules, mapping.Module)
	if err != nil {
		return fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}

	key, err := jsonKey(module)
	if err != nil {
		return fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}

	proxy := mapping.Target.Proxy
	if proxy == nil {
		return fmt.Errorf("error in mapping entry %d - proxy target is missing", ix)
	}
	copy := *proxy
	effective, err := resolveProxyTarget(module, moduleTargetFromMapping(mapping, &copy))
	if err != nil {
		return fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}
	copy.To = effective.To

	target := moduleTargetFromMapping(mapping, &copy)
	target.StripAuthenticationCookies = true
	return build.addRoute(ix, adapter.Kind(), moduleName, key, &proxyDesiredModule{
		id:      moduleID(adapter.Kind(), moduleName),
		key:     key,
		module:  module,
		builder: build.builder,
	}, target)
}

func resolveProxyTarget(module ProxyModule, target moduleTarget) (httpp.Mapping, error) {
	proxy, ok := target.Config.(*ProxyTarget)
	if !ok || proxy == nil {
		return httpp.Mapping{}, fmt.Errorf("proxy target is missing")
	}

	to := strings.TrimSpace(module.To)
	if targetTo := strings.TrimSpace(proxy.To); targetTo != "" {
		to = targetTo
	}
	if to == "" {
		return httpp.Mapping{}, fmt.Errorf("proxy target is missing a backend address")
	}

	transform := module.Transform
	if proxy.Transform != nil {
		transform = proxy.Transform
	}

	return httpp.Mapping{
		Name: target.Name,
		From: target.From,
		Auth: httpp.MappingPublic,
		To:   to,

		Transform: transform,
	}, nil
}

type proxyDesiredModule struct {
	id      string
	key     string
	module  ProxyModule
	builder *httpp.Proxy
}

func (dm *proxyDesiredModule) ID() string {
	return dm.id
}

func (dm *proxyDesiredModule) Reconcile(previous runtimeModule) (runtimeModule, bool, error) {
	if existing, ok := previous.(*proxyRuntimeModule); ok {
		return &proxyRuntimeModule{
			id:       dm.id,
			key:      dm.key,
			module:   dm.module,
			builder:  dm.builder,
			handlers: existing.handlers,
		}, true, nil
	}

	return &proxyRuntimeModule{
		id:       dm.id,
		key:      dm.key,
		module:   dm.module,
		builder:  dm.builder,
		handlers: map[string]*proxyHandler{},
	}, false, nil
}

type proxyRuntimeModule struct {
	id       string
	key      string
	module   ProxyModule
	builder  *httpp.Proxy
	handlers map[string]*proxyHandler
}

func (pm *proxyRuntimeModule) ID() string {
	return pm.id
}

func (pm *proxyRuntimeModule) Plan() (modulePlan, error) {
	return &proxyPlan{
		module:   pm,
		handlers: map[string]*proxyHandler{},
	}, nil
}

type proxyPlan struct {
	module   *proxyRuntimeModule
	handlers map[string]*proxyHandler
}

type proxyHandler struct {
	effectiveKey string
	handler      http.Handler
}

func newProxyHandler(effectiveKey string, handler http.Handler) *proxyHandler {
	return &proxyHandler{
		effectiveKey: effectiveKey,
		handler:      handler,
	}
}

func (ph *proxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if ph.handler == nil {
		http.Error(w, "proxy handler is not initialized", http.StatusServiceUnavailable)
		return
	}
	ph.handler.ServeHTTP(w, r)
}

func (pp *proxyPlan) Map(target moduleTarget, register RouteRegistrar) error {
	effective, err := resolveProxyTarget(pp.module.module, target)
	if err != nil {
		return err
	}

	effectiveKey, err := httpp.ModuleKey(effective)
	if err != nil {
		return err
	}
	key := proxyHandlerCacheKey(effective, effectiveKey)
	named := strings.TrimSpace(effective.Name) != ""

	handler := pp.module.handlers[key]
	if handler == nil {
		handler = pp.handlers[key]
	}
	if handler == nil || (named && handler.effectiveKey != effectiveKey) {
		inner, err := pp.module.builder.CreateHandler(effective)
		if err != nil {
			return err
		}
		handler = newProxyHandler(effectiveKey, inner)
		pp.handlers[key] = handler
	}

	return register(nil, effective.To, handler)
}

func (pp *proxyPlan) Domains() []string {
	return nil
}

func (pp *proxyPlan) Commit() {
	for key, handler := range pp.handlers {
		pp.module.handlers[key] = handler
	}
}

func proxyHandlerCacheKey(mapping httpp.Mapping, effectiveKey string) string {
	name := strings.TrimSpace(mapping.Name)
	if name != "" {
		return "name:" + name
	}
	return "config:" + effectiveKey
}

func (pm *proxyRuntimeModule) RegisterMetrics(metrics utils.MetricRegistry) {
}

func (pm *proxyRuntimeModule) Close() error {
	return nil
}
