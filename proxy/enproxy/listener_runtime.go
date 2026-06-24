package enproxy

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/khttp/kserver"
	"github.com/ccontavalli/enkit/lib/khttp/ktls"
	"github.com/ccontavalli/enkit/lib/khttp/multiserver"
	"github.com/ccontavalli/enkit/lib/knetwork"
	"golang.org/x/crypto/acme/autocert"
)

func listenerModifiers(specs []normalizedListenerSpec, handlers map[string]http.Handler) ([]multiserver.Modifier, error) {
	autocertManagers := map[string]*autocert.Manager{}
	for _, spec := range specs {
		if spec.TLSMode != "autocert" {
			continue
		}
		autocertManagers[spec.Name] = &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(spec.Domains...),
			Cache:      autocert.DirCache(spec.Autocert.Cache),
		}
	}

	mods := make([]multiserver.Modifier, 0, len(specs))
	challengeManager := singleAutocertManager(autocertManagers)
	for _, spec := range specs {
		base := handlers[spec.Name]
		if base == nil {
			base = http.NotFoundHandler()
		}
		cfg, err := listenerConfig(spec, base, autocertManagers, challengeManager)
		if err != nil {
			return nil, err
		}
		mods = append(mods, multiserver.WithConfig(spec.Name, knetwork.ListenerKey(spec.Name, spec.Bind), cfg))
	}
	return mods, nil
}

func listenerSpecsByName(specs []normalizedListenerSpec) map[string]normalizedListenerSpec {
	out := make(map[string]normalizedListenerSpec, len(specs))
	for _, spec := range specs {
		out[spec.Name] = spec
	}
	return out
}

func singleAutocertManager(managers map[string]*autocert.Manager) *autocert.Manager {
	var out *autocert.Manager
	for _, manager := range managers {
		if out != nil {
			return nil
		}
		out = manager
	}
	return out
}

func listenerConfig(spec normalizedListenerSpec, base http.Handler, autocertManagers map[string]*autocert.Manager, challengeManager *autocert.Manager) (*khttp.Config, error) {
	handler, err := listenerHandler(spec, base)
	if err != nil {
		return nil, err
	}

	switch spec.TLSMode {
	case "disabled":
		mods := []khttp.ConfigModifier{
			khttp.WithHandler(handler),
			khttp.WithHTTPAddr(spec.Bind),
			khttp.WithHTTPSAddr(""),
			khttp.WithHTTPServerOptions(listenerServerModifiers(spec.Server)...),
		}
		if listenerRedirects(spec) && challengeManager != nil {
			mods = append(mods, khttp.WithHTTPWrapper(challengeManager.HTTPHandler))
		}
		return khttp.NewConfig(mods...)
	case "cert":
		return khttp.NewConfig(
			khttp.WithHandler(handler),
			khttp.WithHTTPAddr(""),
			khttp.WithHTTPSAddr(spec.Bind),
			khttp.WithHTTPSServerOptions(listenerServerModifiers(spec.Server)...),
			khttp.WithTLSOptions(ktls.WithCert(spec.CertData, spec.CertKey)),
		)
	case "autocert":
		manager := autocertManagers[spec.Name]
		if manager == nil {
			return nil, fmt.Errorf("listener %q missing autocert manager", spec.Name)
		}
		return khttp.NewConfig(
			khttp.WithHandler(handler),
			khttp.WithHTTPAddr(""),
			khttp.WithHTTPSAddr(spec.Bind),
			khttp.WithHTTPSServerOptions(append(listenerServerModifiers(spec.Server), kserver.WithTLSConfig(manager.TLSConfig()))...),
		)
	default:
		return nil, fmt.Errorf("listener %q uses unsupported tls mode %q", spec.Name, spec.TLSMode)
	}
}

func listenerHandler(spec normalizedListenerSpec, base http.Handler) (http.Handler, error) {
	switch spec.Redirect.Mode {
	case "disabled":
		return base, nil
	case "https":
		return httpsRedirectHandler(), nil
	case "url":
		redirectURL, err := url.Parse(spec.Redirect.URL)
		if err != nil {
			return nil, fmt.Errorf("listener %q has invalid redirect url %q: %w", spec.Name, spec.Redirect.URL, err)
		}
		return urlRedirectHandler(redirectURL), nil
	default:
		return nil, fmt.Errorf("listener %q uses unsupported redirect mode %q", spec.Name, spec.Redirect.Mode)
	}
}

func listenerServerModifiers(server normalizedListenerServer) []kserver.Modifier {
	return []kserver.Modifier{
		kserver.WithReadTimeout(server.ReadTimeout),
		kserver.WithReadHeaderTimeout(server.ReadHeaderTimeout),
		kserver.WithWriteTimeout(server.WriteTimeout),
		kserver.WithIdleTimeout(server.IdleTimeout),
		kserver.WithMaxHeaderBytes(server.MaxHeaderBytes),
	}
}

func listenerRedirects(spec normalizedListenerSpec) bool {
	return spec.Redirect.Mode == "https" || spec.Redirect.Mode == "url"
}

func httpsRedirectHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetURL := *khttp.RequestURL(r)
		targetURL.Scheme = "https"
		http.Redirect(w, r, targetURL.String(), http.StatusPermanentRedirect)
	})
}

func urlRedirectHandler(base *url.URL) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestURL := khttp.RequestURL(r)
		targetURL := *base
		targetURL.Path = requestURL.Path
		targetURL.RawPath = requestURL.RawPath
		targetURL.RawQuery = requestURL.RawQuery
		http.Redirect(w, r, targetURL.String(), http.StatusPermanentRedirect)
	})
}
