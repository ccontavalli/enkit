package enproxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/ccontavalli/enkit/lib/khttp/kassets"
	"github.com/ccontavalli/enkit/lib/khttp/kgrpc"
	authbackend "github.com/ccontavalli/enkit/lib/uiblocks/auth/backend"
	authassets "github.com/ccontavalli/enkit/proxy/enproxy/ui/auth"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/utils"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

type authenticationModuleAdapter struct{}

func (authenticationModuleAdapter) Kind() string {
	return "authentication"
}

func (authenticationModuleAdapter) Matches(target Target) bool {
	return target.Authentication != nil
}

func (authenticationModuleAdapter) ModuleNames(config *Config) []string {
	return moduleNamesFromMap(config.AuthenticationModules)
}

func (adapter authenticationModuleAdapter) Check(config *Config, _ int, mapping Mapping, _ *Warnings) error {
	name := canonicalModuleName(mapping.Module)
	module, found := config.AuthenticationModules[name]
	if name != defaultModuleName && !found {
		return fmt.Errorf("unknown authentication module %q", name)
	}
	if found && module.Hosted == nil {
		return fmt.Errorf("authentication module %q is external and cannot be mounted", name)
	}
	if mapping.Auth != httpp.MappingPublic {
		return fmt.Errorf("authentication targets must be public")
	}
	if strings.TrimSpace(mapping.Policy) != "" {
		return fmt.Errorf("authentication targets cannot select a policy")
	}
	return nil
}

func (authenticationModuleAdapter) NormalizeTarget(_ *Config, _ int, mapping Mapping) (Target, error) {
	target := mapping.Target.Authentication
	if target == nil {
		return Target{}, fmt.Errorf("authentication target is missing")
	}
	copy := *target
	return Target{Authentication: &copy}, nil
}

func (adapter authenticationModuleAdapter) Build(build *moduleBuild, ix int, mapping Mapping) error {
	name := canonicalModuleName(mapping.Module)
	instance := build.state.Security.authentications[name]
	if instance == nil {
		return fmt.Errorf("error in mapping entry %d - unknown authentication module %q", ix, name)
	}
	if instance.hosted == nil {
		return fmt.Errorf("error in mapping entry %d - authentication module %q is external and cannot be mounted", ix, name)
	}
	target := mapping.Target.Authentication
	if target == nil {
		return fmt.Errorf("error in mapping entry %d - authentication target is missing", ix)
	}
	copy := *target
	return build.addRoute(ix, adapter.Kind(), name, instance.key, &authenticationDesiredModule{
		id:     moduleID(adapter.Kind(), name),
		key:    instance.key,
		hosted: instance.hosted,
	}, moduleTargetFromMapping(mapping, &copy))
}

type authenticationDesiredModule struct {
	id     string
	key    string
	hosted *hostedAuthentication
}

func (module *authenticationDesiredModule) ID() string {
	return module.id
}

func (module *authenticationDesiredModule) Reconcile(previous runtimeModule) (runtimeModule, bool, error) {
	if existing, ok := previous.(*authenticationRuntimeModule); ok && existing.key == module.key {
		return existing, true, nil
	}
	return &authenticationRuntimeModule{
		id:     module.id,
		key:    module.key,
		hosted: module.hosted,
	}, false, nil
}

type authenticationRuntimeModule struct {
	id     string
	key    string
	hosted *hostedAuthentication
}

func (module *authenticationRuntimeModule) ID() string {
	return module.id
}

func (module *authenticationRuntimeModule) Plan() (modulePlan, error) {
	return &authenticationPlan{module: module}, nil
}

func (module *authenticationRuntimeModule) RegisterMetrics(utils.MetricRegistry) {}

func (module *authenticationRuntimeModule) Close() error {
	return nil
}

type authenticationPlan struct {
	module *authenticationRuntimeModule
}

func (plan *authenticationPlan) Map(target moduleTarget, register RouteRegistrar) error {
	config, ok := target.Config.(*AuthenticationTarget)
	if !ok || config == nil {
		return fmt.Errorf("authentication target is missing")
	}
	base := controlBasePath(target.From.Path)
	grpcBase := joinControlPath(base, "grpc/")
	handler, err := newAuthenticationHandler(plan.module.hosted, base, grpcBase, *config)
	if err != nil {
		return err
	}
	baseSlash := ensureTrailingSlash(base)
	if err := register(
		&httpp.HostPath{Host: target.From.Host, Path: baseSlash},
		"authentication://ui",
		handler,
	); err != nil {
		return err
	}
	if base != "/" {
		return register(
			&httpp.HostPath{Host: target.From.Host, Path: base},
			"authentication://ui",
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				location := baseSlash
				if r.URL.RawQuery != "" {
					location += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, location, http.StatusPermanentRedirect)
			}),
		)
	}
	return nil
}

func (plan *authenticationPlan) Domains() []string {
	return nil
}

func (plan *authenticationPlan) Commit() {}

func newAuthenticationHandler(
	hosted *hostedAuthentication,
	basePath, grpcBasePath string,
	presentation AuthenticationTarget,
) (http.Handler, error) {
	if hosted == nil || hosted.server == nil {
		return nil, fmt.Errorf("hosted authentication server is missing")
	}
	grpcs := grpc.NewServer()
	authbackend.Register(grpcs, hosted.server)
	reflection.Register(grpcs)
	grpcHandler, err := kgrpc.GRPCWebHandler(grpcs)
	if err != nil {
		return nil, err
	}

	oauthMux := http.NewServeMux()
	if err := hosted.server.RegisterOAuthRoutes(oauthMux); err != nil {
		return nil, fmt.Errorf("register OAuth routes: %w", err)
	}

	uiHandler, err := newAuthenticationUIHandler(basePath, grpcBasePath, presentation)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if oauthHandler, pattern := oauthMux.Handler(r); pattern != "" {
			oauthHandler.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, grpcBasePath) {
			http.StripPrefix(strings.TrimSuffix(grpcBasePath, "/"), grpcHandler).ServeHTTP(w, r)
			return
		}
		http.StripPrefix(
			strings.TrimSuffix(ensureTrailingSlash(basePath), "/"),
			uiHandler,
		).ServeHTTP(w, r)
	}), nil
}

func newAuthenticationUIHandler(
	basePath, grpcBasePath string,
	presentation AuthenticationTarget,
) (http.Handler, error) {
	data := authassets.Data()
	type logo struct {
		Src string `json:"src"`
		Alt string `json:"alt"`
	}
	type loginPresentation struct {
		ProductName      string `json:"productName,omitempty"`
		Badge            string `json:"badge,omitempty"`
		Logo             *logo  `json:"logo,omitempty"`
		BrandHeading     string `json:"brandHeading,omitempty"`
		BrandDescription string `json:"brandDescription,omitempty"`
		FormHeading      string `json:"formHeading,omitempty"`
		FormDescription  string `json:"formDescription,omitempty"`
	}
	uiPresentation := loginPresentation{
		ProductName:      presentation.ProductName,
		Badge:            presentation.Badge,
		BrandHeading:     presentation.BrandHeading,
		BrandDescription: presentation.BrandDescription,
		FormHeading:      presentation.FormHeading,
		FormDescription:  presentation.FormDescription,
	}
	if presentation.LogoURL != "" {
		uiPresentation.Logo = &logo{
			Src: presentation.LogoURL,
			Alt: presentation.ProductName,
		}
	}
	bootstrap, _ := json.Marshal(map[string]interface{}{
		"basePath":     ensureTrailingSlash(basePath),
		"grpcBasePath": strings.TrimSuffix(grpcBasePath, "/"),
		"presentation": uiPresentation,
	})
	placeholder := []byte("%ENPROXY_AUTH_BOOTSTRAP%")
	index := data["index.html"]
	if !bytes.Contains(index, placeholder) {
		return nil, fmt.Errorf("authentication UI index.html is missing bootstrap placeholder")
	}
	data["index.html"] = bytes.Replace(index, placeholder, bootstrap, 1)

	mux := http.NewServeMux()
	kassets.RegisterAssets(nil, data, "", kassets.BasicMapper(kassets.MuxMapper(mux)))
	return mux, nil
}
