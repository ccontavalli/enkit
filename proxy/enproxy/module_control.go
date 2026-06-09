package enproxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	pathpkg "path"
	"strings"

	"github.com/ccontavalli/enkit/lib/khttp/kassets"
	"github.com/ccontavalli/enkit/lib/khttp/kgrpc"
	"github.com/ccontavalli/enkit/lib/oauth"
	runtimebackend "github.com/ccontavalli/enkit/lib/uiblocks/runtime/backend"
	controlpb "github.com/ccontavalli/enkit/proxy/enproxy/proto"
	controlassets "github.com/ccontavalli/enkit/proxy/enproxy/ui/control"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/utils"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

type controlModuleAdapter struct{}

func (controlModuleAdapter) Kind() string {
	return "control"
}

func (controlModuleAdapter) Matches(target Target) bool {
	return target.Control != nil
}

func (controlModuleAdapter) ModuleNames(config *Config) []string {
	return moduleNamesFromMap(config.ControlModules)
}

func (adapter controlModuleAdapter) Check(config *Config, ix int, mapping Mapping, warnings *Warnings) error {
	_ = ix
	_ = warnings
	_, err := resolveModule(adapter.Kind(), config.ControlModules, mapping.Module)
	if err != nil {
		return err
	}
	control := mapping.Target.Control
	if control == nil {
		return fmt.Errorf("control target is missing")
	}
	return nil
}

func (controlModuleAdapter) NormalizeTarget(config *Config, ix int, mapping Mapping) (Target, error) {
	_ = config
	_ = ix
	control := mapping.Target.Control
	if control == nil {
		return Target{}, fmt.Errorf("control target is missing")
	}
	copy := *control
	return Target{Control: &copy}, nil
}

func (adapter controlModuleAdapter) Build(build *moduleBuild, ix int, mapping Mapping) error {
	moduleName := canonicalModuleName(mapping.Module)
	module, err := resolveModule(adapter.Kind(), build.config.ControlModules, mapping.Module)
	if err != nil {
		return fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}

	key, err := jsonKey(module)
	if err != nil {
		return fmt.Errorf("error in mapping entry %d - %w", ix, err)
	}

	control := mapping.Target.Control
	if control == nil {
		return fmt.Errorf("error in mapping entry %d - control target is missing", ix)
	}
	copy := *control

	return build.addRoute(ix, adapter.Kind(), moduleName, key, &controlDesiredModule{
		id:           moduleID(adapter.Kind(), moduleName),
		key:          key,
		module:       module,
		ep:           build.ep,
		authenticate: build.ep.authenticate,
	}, moduleTargetFromMapping(mapping, &copy))
}

type controlDesiredModule struct {
	id           string
	key          string
	module       ControlModule
	ep           *Enproxy
	authenticate oauth.Authenticate
}

func (dm *controlDesiredModule) ID() string {
	return dm.id
}

func (dm *controlDesiredModule) Reconcile(previous runtimeModule) (runtimeModule, bool, error) {
	existing, reused := previous.(*controlRuntimeModule)
	reused = reused && existing.key == dm.key
	return &controlRuntimeModule{
		id:           dm.id,
		key:          dm.key,
		module:       dm.module,
		ep:           dm.ep,
		authenticate: dm.authenticate,
	}, false, nil
}

type controlRuntimeModule struct {
	id           string
	key          string
	module       ControlModule
	ep           *Enproxy
	authenticate oauth.Authenticate
}

func (cm *controlRuntimeModule) ID() string {
	return cm.id
}

func (cm *controlRuntimeModule) Plan() (modulePlan, error) {
	return &controlPlan{module: cm}, nil
}

type controlPlan struct {
	module *controlRuntimeModule
}

func (cp *controlPlan) Map(target moduleTarget, register RouteRegistrar) error {
	control, ok := target.Config.(*ControlTarget)
	if !ok || control == nil {
		return fmt.Errorf("control target is missing")
	}
	if target.Auth != httpp.MappingPublic && cp.module.authenticate == nil {
		return fmt.Errorf("control target requires authentication to be configured")
	}
	wrapAuth := func(handler http.Handler) http.Handler {
		if target.Auth == httpp.MappingPublic {
			return handler
		}
		return authenticateMetricsHandler(handler, cp.module.authenticate)
	}

	base := controlBasePath(target.From.Path)
	grpcBase := joinControlPath(base, "grpc/")
	grpcHandler, err := newControlGRPCWebHandler(cp.module.ep)
	if err != nil {
		return err
	}
	handler := wrapAuth(http.StripPrefix(strings.TrimSuffix(grpcBase, "/"), grpcHandler))
	if err := register(&httpp.HostPath{Host: target.From.Host, Path: grpcBase}, "control://grpc-web", handler); err != nil {
		return err
	}

	if controlTargetWebUI(control) {
		baseSlash := ensureTrailingSlash(base)
		uiHandler, err := newControlUIHandler(baseSlash, grpcBase)
		if err != nil {
			return err
		}
		handler := wrapAuth(http.StripPrefix(strings.TrimSuffix(baseSlash, "/"), uiHandler))
		if err := register(&httpp.HostPath{Host: target.From.Host, Path: baseSlash}, "control://ui", handler); err != nil {
			return err
		}
		if base != "/" {
			var redirect http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, baseSlash, http.StatusPermanentRedirect)
			})
			redirect = wrapAuth(redirect)
			if err := register(&httpp.HostPath{Host: target.From.Host, Path: base}, "control://ui", redirect); err != nil {
				return err
			}
		}
	}
	return nil
}

func (cp *controlPlan) Domains() []string {
	return nil
}

func (cp *controlPlan) Commit() {
}

func (cm *controlRuntimeModule) RegisterMetrics(metrics utils.MetricRegistry) {
}

func (cm *controlRuntimeModule) Close() error {
	return nil
}

func controlTargetWebUI(target *ControlTarget) bool {
	return target == nil || target.WebUI == nil || *target.WebUI
}

func controlBasePath(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "/"
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	cleaned := pathpkg.Clean(value)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func ensureTrailingSlash(value string) string {
	if value == "/" {
		return value
	}
	return strings.TrimSuffix(value, "/") + "/"
}

func joinControlPath(base, child string) string {
	trailing := strings.HasSuffix(child, "/")
	joined := pathpkg.Join(controlBasePath(base), child)
	if !strings.HasPrefix(joined, "/") {
		joined = "/" + joined
	}
	if trailing && !strings.HasSuffix(joined, "/") {
		joined += "/"
	}
	return joined
}

func newControlGRPCWebHandler(ep *Enproxy) (http.Handler, error) {
	grpcs := grpc.NewServer()
	controlpb.RegisterEnproxyControlServer(grpcs, newControlService(ep))
	runtimebackend.Register(grpcs, runtimebackend.NewServer(runtimebackend.NewCollector()))
	reflection.Register(grpcs)
	return kgrpc.GRPCWebHandler(grpcs)
}

func newControlUIHandler(basePath, grpcBasePath string) (http.Handler, error) {
	data := controlassets.Data()
	index := data["index.html"]
	delete(data, "index.html")

	mux := http.NewServeMux()
	stats := kassets.AssetStats{}
	kassets.RegisterAssets(&stats, data, "", kassets.BasicMapper(kassets.MuxMapper(mux)))

	bootstrap, _ := json.Marshal(map[string]string{
		"basePath":     basePath,
		"grpcBasePath": strings.TrimSuffix(grpcBasePath, "/"),
	})
	placeholder := []byte("%ENPROXY_CONTROL_BOOTSTRAP%")
	if !bytes.Contains(index, placeholder) {
		return nil, fmt.Errorf("control UI index.html is missing bootstrap placeholder")
	}
	page := bytes.Replace(index, placeholder, bootstrap, 1)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	return mux, nil
}
