package enproxy

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/knetwork"
)

const (
	legacyHTTPListenerName  = "__legacy_http__"
	legacyHTTPSListenerName = "__legacy_https__"
)

type Listener struct {
	Name     string           `json:"name,omitempty" yaml:"name,omitempty" toml:"name,omitempty"`
	Bind     string           `json:"bind,omitempty" yaml:"bind,omitempty" toml:"bind,omitempty"`
	Muxes    []string         `json:"muxes,omitempty" yaml:"muxes,omitempty" toml:"muxes,omitempty"`
	TLS      ListenerTLS      `json:"tls,omitempty" yaml:"tls,omitempty" toml:"tls,omitempty"`
	Redirect ListenerRedirect `json:"redirect,omitempty" yaml:"redirect,omitempty" toml:"redirect,omitempty"`
	Server   ListenerServer   `json:"server,omitempty" yaml:"server,omitempty" toml:"server,omitempty"`
	Autocert ListenerAutocert `json:"autocert,omitempty" yaml:"autocert,omitempty" toml:"autocert,omitempty"`
}

type ListenerTLS struct {
	Mode     string `json:"mode,omitempty" yaml:"mode,omitempty" toml:"mode,omitempty"`
	CertData string `json:"certdata,omitempty" yaml:"certdata,omitempty" toml:"certdata,omitempty"`
	CertKey  string `json:"certkey,omitempty" yaml:"certkey,omitempty" toml:"certkey,omitempty"`
}

type ListenerRedirect struct {
	Mode string `json:"mode,omitempty" yaml:"mode,omitempty" toml:"mode,omitempty"`
	URL  string `json:"url,omitempty" yaml:"url,omitempty" toml:"url,omitempty"`
}

type ListenerServer struct {
	ReadTimeout       string `json:"readtimeout,omitempty" yaml:"readtimeout,omitempty" toml:"readtimeout,omitempty"`
	ReadHeaderTimeout string `json:"readheadertimeout,omitempty" yaml:"readheadertimeout,omitempty" toml:"readheadertimeout,omitempty"`
	WriteTimeout      string `json:"writetimeout,omitempty" yaml:"writetimeout,omitempty" toml:"writetimeout,omitempty"`
	IdleTimeout       string `json:"idletimeout,omitempty" yaml:"idletimeout,omitempty" toml:"idletimeout,omitempty"`
	MaxHeaderBytes    int    `json:"maxheaderbytes,omitempty" yaml:"maxheaderbytes,omitempty" toml:"maxheaderbytes,omitempty"`
}

type ListenerAutocert struct {
	Cache   string   `json:"cache,omitempty" yaml:"cache,omitempty" toml:"cache,omitempty"`
	Domains []string `json:"domains,omitempty" yaml:"domains,omitempty" toml:"domains,omitempty"`
}

type normalizedListenerSpec struct {
	Name      string
	Bind      string
	TLSMode   string
	CertData  []byte
	CertKey   []byte
	Redirect  ListenerRedirect
	Server    normalizedListenerServer
	Autocert  ListenerAutocert
	Domains   []string
	Muxes     []string
	Synthetic bool
}

type normalizedListenerServer struct {
	ReadTimeout       time.Duration
	ReadHeaderTimeout time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	MaxHeaderBytes    int
}

func synthesizeLegacyListeners(flags *khttp.Flags) ([]Listener, error) {
	if flags == nil {
		return nil, nil
	}

	listeners := []Listener{}
	httpListener, err := synthesizeLegacyHTTPListener(flags)
	if err != nil {
		return nil, err
	}
	if httpListener != nil {
		listeners = append(listeners, *httpListener)
	}

	httpsListener, err := synthesizeLegacyHTTPSListener(flags)
	if err != nil {
		return nil, err
	}
	if httpsListener != nil {
		listeners = append(listeners, *httpsListener)
	}
	if len(listeners) == 2 && listeners[1].TLS.Mode == "autocert" {
		listeners[0].Redirect = ListenerRedirect{Mode: "https"}
	}
	return listeners, nil
}

func synthesizeLegacyHTTPListener(flags *khttp.Flags) (*Listener, error) {
	if flags == nil {
		return nil, nil
	}
	if flags.HttpAddress == "" && flags.HttpPort == 0 {
		return nil, nil
	}
	bind, err := listenerAddDefaultPort(flags.HttpAddress, flags.HttpPort)
	if err != nil {
		return nil, err
	}
	return &Listener{
		Name:   legacyHTTPListenerName,
		Bind:   bind,
		TLS:    ListenerTLS{Mode: "disabled"},
		Server: listenerServerFromFlags(flags),
	}, nil
}

func synthesizeLegacyHTTPSListener(flags *khttp.Flags) (*Listener, error) {
	if flags == nil {
		return nil, nil
	}
	if flags.HttpsAddress == "" && flags.HttpsPort == 0 {
		return nil, nil
	}
	bind, err := listenerAddDefaultPort(flags.HttpsAddress, flags.HttpsPort)
	if err != nil {
		return nil, err
	}
	tlsMode := "disabled"
	if len(flags.TLS.CertData) > 0 || len(flags.TLS.CertKey) > 0 {
		tlsMode = "cert"
	} else if flags.Cache != "" {
		tlsMode = "autocert"
	}
	return &Listener{
		Name: legacyHTTPSListenerName,
		Bind: bind,
		TLS: ListenerTLS{
			Mode:     tlsMode,
			CertData: string(flags.TLS.CertData),
			CertKey:  string(flags.TLS.CertKey),
		},
		Server: listenerServerFromFlags(flags),
		Autocert: ListenerAutocert{
			Cache:   flags.Cache,
			Domains: splitAndTrimCSV(flags.Domains),
		},
	}, nil
}

func legacyHTTPSCertificateWarnings(flagListeners []Listener) Warnings {
	var warnings Warnings
	for _, listener := range flagListeners {
		if listener.Name != legacyHTTPSListenerName {
			continue
		}
		switch listener.TLS.Mode {
		case "cert":
			warnings.Add(legacyHTTPSStaticCertWarning(listener))
		case "autocert":
			warnings.Add(legacyHTTPSAutocertWarning(listener))
		case "disabled":
			warnings.Add(fmt.Sprintf(
				"legacy HTTPS listener %q is serving without TLS certificates because --cert-cache is empty and neither --tls-cert-data nor --tls-cert-key was provided; set both --tls-cert-data and --tls-cert-key to use certificates from disk, or set --cert-cache and --cert-domains to use autocert",
				listener.Name,
			))
		}
	}
	return warnings
}

func legacyHTTPSStaticCertWarning(listener Listener) string {
	cache := "empty"
	if listener.Autocert.Cache != "" {
		cache = fmt.Sprintf("%q", listener.Autocert.Cache)
	}
	return fmt.Sprintf(
		"legacy HTTPS listener %q is using certificates from disk loaded through --tls-cert-data/--tls-cert-key because static certificate flag data was provided; static certificates take precedence over --cert-cache=%s. To use autocert, omit both static certificate flags and set --cert-cache/--cert-domains; to disable TLS certificate handling, omit both static certificate flags and clear --cert-cache",
		listener.Name,
		cache,
	)
}

func legacyHTTPSAutocertWarning(listener Listener) string {
	domains := "no extra --cert-domains"
	if len(listener.Autocert.Domains) > 0 {
		domains = fmt.Sprintf("--cert-domains=%q", strings.Join(listener.Autocert.Domains, ","))
	}
	return fmt.Sprintf(
		"legacy HTTPS listener %q is using autocert because --cert-cache is set to %q, %s, and no static certificate flags were provided; set both --tls-cert-data and --tls-cert-key to use certificates from disk, or clear --cert-cache to disable autocert",
		listener.Name,
		listener.Autocert.Cache,
		domains,
	)
}

func listenerServerFromFlags(flags *khttp.Flags) ListenerServer {
	server := ListenerServer{MaxHeaderBytes: flags.HTTP.MaxHeaderBytes}
	if flags.HTTP.ReadTimeout > 0 {
		server.ReadTimeout = flags.HTTP.ReadTimeout.String()
	}
	if flags.HTTP.ReadHeaderTimeout > 0 {
		server.ReadHeaderTimeout = flags.HTTP.ReadHeaderTimeout.String()
	}
	if flags.HTTP.WriteTimeout > 0 {
		server.WriteTimeout = flags.HTTP.WriteTimeout.String()
	}
	if flags.HTTP.IdleTimeout > 0 {
		server.IdleTimeout = flags.HTTP.IdleTimeout.String()
	}
	return server
}

func listenerAddDefaultPort(address string, port int) (string, error) {
	var err error
	var host, existingPort string
	if address != "" {
		host, existingPort, err = khttp.SplitHostPort(address)
		if err != nil {
			return "", err
		}
		if existingPort != "" {
			return address, nil
		}
	}
	if port <= 0 || port > 65535 {
		return "", fmt.Errorf("invalid default port - %d", port)
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func splitAndTrimCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	raw := strings.Split(value, ",")
	out := make([]string, 0, len(raw))
	for _, element := range raw {
		if trimmed := strings.TrimSpace(element); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isLegacyListenerName(name string) bool {
	switch strings.TrimSpace(name) {
	case legacyHTTPListenerName, legacyHTTPSListenerName:
		return true
	default:
		return false
	}
}

func mergeListeners(configured []Listener, legacy []Listener) ([]Listener, error) {
	if len(legacy) == 0 {
		return append([]Listener(nil), configured...), nil
	}
	merged := append([]Listener(nil), configured...)
	for _, listener := range configured {
		if isLegacyListenerName(listener.Name) {
			return nil, fmt.Errorf("listener name %q is reserved for legacy flag synthesis", listener.Name)
		}
	}
	merged = append(merged, legacy...)
	return merged, nil
}

func stripLegacyListeners(config Config) Config {
	if len(config.Listeners) == 0 {
		return config
	}
	filtered := make([]Listener, 0, len(config.Listeners))
	for _, listener := range config.Listeners {
		if isLegacyListenerName(listener.Name) {
			continue
		}
		filtered = append(filtered, listener)
	}
	config.Listeners = filtered
	return config
}

func normalizeListeners(listeners []Listener) ([]Listener, error) {
	if len(listeners) == 0 {
		return nil, nil
	}

	normalized := make([]Listener, len(listeners))
	for ix, listener := range listeners {
		norm, err := normalizeListener(listener)
		if err != nil {
			return nil, fmt.Errorf("listener entry %d - %w", ix, err)
		}
		normalized[ix] = norm
	}
	if err := validateListeners(normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

func normalizeListener(listener Listener) (Listener, error) {
	listener.Name = strings.TrimSpace(listener.Name)
	if listener.Name == "" {
		return Listener{}, fmt.Errorf("missing listener name")
	}
	if len(listener.Muxes) == 0 {
		listener.Muxes = []string{defaultMuxName}
	} else {
		seenMuxes := map[string]bool{}
		muxes := make([]string, 0, len(listener.Muxes))
		for ix, mux := range listener.Muxes {
			name := strings.TrimSpace(mux)
			if name == "" {
				return Listener{}, fmt.Errorf("listener mux entry %d is empty", ix)
			}
			if seenMuxes[name] {
				return Listener{}, fmt.Errorf("listener mux %q is listed more than once", name)
			}
			seenMuxes[name] = true
			muxes = append(muxes, name)
		}
		listener.Muxes = muxes
	}

	mode, err := normalizeListenerTLSMode(listener)
	if err != nil {
		return Listener{}, err
	}
	listener.TLS.Mode = mode

	listener.Bind, err = normalizeListenerBind(listener.Bind, listener.TLS.Mode)
	if err != nil {
		return Listener{}, fmt.Errorf("invalid bind %q: %w", listener.Bind, err)
	}

	listener.Redirect.Mode = strings.ToLower(strings.TrimSpace(listener.Redirect.Mode))
	listener.Redirect.URL = strings.TrimSpace(listener.Redirect.URL)
	if listener.Redirect.Mode == "" && listener.Redirect.URL != "" {
		listener.Redirect.Mode = "url"
	}
	switch listener.Redirect.Mode {
	case "", "disabled":
		listener.Redirect.Mode = "disabled"
		listener.Redirect.URL = ""
	case "https":
		listener.Redirect.URL = ""
	case "url":
		normalizedURL, err := normalizeRedirectURL(listener.Redirect.URL)
		if err != nil {
			return Listener{}, err
		}
		listener.Redirect.URL = normalizedURL
	default:
		return Listener{}, fmt.Errorf("unsupported redirect mode %q", listener.Redirect.Mode)
	}

	server, err := normalizeListenerServer(listener.Server)
	if err != nil {
		return Listener{}, err
	}
	listener.Server = server

	listener.Autocert.Cache = strings.TrimSpace(listener.Autocert.Cache)
	listener.Autocert.Domains = normalizeDomains(listener.Autocert.Domains)
	if listener.TLS.Mode == "autocert" && listener.Autocert.Cache == "" {
		listener.Autocert.Cache = khttp.DefaultCache
	}
	if listener.TLS.Mode != "autocert" {
		listener.Autocert = ListenerAutocert{}
	}

	return listener, nil
}

func normalizeRedirectURL(value string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("redirect mode url requires url")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", fmt.Errorf("invalid redirect url %q: %w", value, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("redirect url %q must include scheme and host", value)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("redirect url %q must not include a path; request path and query are preserved", value)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("redirect url %q must not include query or fragment; request path and query are preserved", value)
	}
	parsed.Path = ""
	return parsed.String(), nil
}

func normalizeListenerTLSMode(listener Listener) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(listener.TLS.Mode))
	hasCert := listener.TLS.CertData != "" || listener.TLS.CertKey != ""
	if mode == "" {
		switch {
		case hasCert:
			mode = "cert"
		case listener.Autocert.Cache != "" || len(listener.Autocert.Domains) > 0:
			mode = "autocert"
		default:
			mode = "disabled"
		}
	}
	switch mode {
	case "disabled":
		if hasCert {
			return "", fmt.Errorf("tls cert data/key require tls mode cert; set tls.mode to cert or, for legacy flags, set both --tls-cert-data and --tls-cert-key")
		}
		return mode, nil
	case "autocert":
		if hasCert {
			return "", fmt.Errorf("tls cert data/key cannot be combined with autocert mode; remove certdata/certkey or, for legacy flags, omit --tls-cert-data/--tls-cert-key to use autocert")
		}
		return mode, nil
	case "cert":
		if listener.TLS.CertData == "" || listener.TLS.CertKey == "" {
			return "", fmt.Errorf("tls mode cert requires both certdata and certkey; for legacy flags, set both --tls-cert-data and --tls-cert-key")
		}
		return mode, nil
	default:
		return "", fmt.Errorf("unsupported tls mode %q", listener.TLS.Mode)
	}
}

func normalizeListenerServer(server ListenerServer) (ListenerServer, error) {
	server.ReadTimeout = strings.TrimSpace(server.ReadTimeout)
	server.ReadHeaderTimeout = strings.TrimSpace(server.ReadHeaderTimeout)
	server.WriteTimeout = strings.TrimSpace(server.WriteTimeout)
	server.IdleTimeout = strings.TrimSpace(server.IdleTimeout)
	if _, err := parseOptionalDuration(server.ReadTimeout); err != nil {
		return ListenerServer{}, fmt.Errorf("invalid readtimeout: %w", err)
	}
	if _, err := parseOptionalDuration(server.ReadHeaderTimeout); err != nil {
		return ListenerServer{}, fmt.Errorf("invalid readheadertimeout: %w", err)
	}
	if _, err := parseOptionalDuration(server.WriteTimeout); err != nil {
		return ListenerServer{}, fmt.Errorf("invalid writetimeout: %w", err)
	}
	if _, err := parseOptionalDuration(server.IdleTimeout); err != nil {
		return ListenerServer{}, fmt.Errorf("invalid idletimeout: %w", err)
	}
	if server.MaxHeaderBytes < 0 {
		return ListenerServer{}, fmt.Errorf("maxheaderbytes must be >= 0")
	}
	if server.MaxHeaderBytes == 0 {
		server.MaxHeaderBytes = http.DefaultMaxHeaderBytes
	}
	return server, nil
}

func parseOptionalDuration(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	return time.ParseDuration(value)
}

func normalizeListenerBind(bind, tlsMode string) (string, error) {
	bind = strings.TrimSpace(bind)
	if bind == "" {
		return "", fmt.Errorf("missing bind address")
	}
	defaultPort := 80
	switch tlsMode {
	case "autocert", "cert":
		defaultPort = 443
	}
	return listenerAddDefaultPort(bind, defaultPort)
}

func validateListeners(listeners []Listener) error {
	if len(listeners) == 0 {
		return nil
	}
	seenNames := map[string]bool{}
	seenListenerKey := map[string]string{}
	for ix, listener := range listeners {
		if seenNames[listener.Name] {
			return fmt.Errorf("listener entry %d uses duplicate listener name %q", ix, listener.Name)
		}
		seenNames[listener.Name] = true
		key := knetwork.ListenerKey(listener.Name, listener.Bind)
		if previous, found := seenListenerKey[key]; found {
			return fmt.Errorf("listener entry %d uses duplicate bind address %q already used by listener %q", ix, listener.Bind, previous)
		}
		seenListenerKey[key] = listener.Name
	}

	for ix, listener := range listeners {
		switch listener.Redirect.Mode {
		case "disabled", "https", "url":
		default:
			return fmt.Errorf("listener entry %d uses unsupported redirect mode %q", ix, listener.Redirect.Mode)
		}
	}
	return nil
}

func resolveListenerSpecs(config Config, routeDomains []string) ([]normalizedListenerSpec, error) {
	if len(config.Listeners) == 0 {
		return nil, nil
	}

	specs := make([]normalizedListenerSpec, len(config.Listeners))
	for ix, listener := range config.Listeners {
		server, err := resolveNormalizedListenerServer(listener.Server)
		if err != nil {
			return nil, fmt.Errorf("listener %q - %w", listener.Name, err)
		}
		spec := normalizedListenerSpec{
			Name:      listener.Name,
			Bind:      listener.Bind,
			TLSMode:   listener.TLS.Mode,
			CertData:  []byte(listener.TLS.CertData),
			CertKey:   []byte(listener.TLS.CertKey),
			Redirect:  listener.Redirect,
			Server:    server,
			Autocert:  listener.Autocert,
			Domains:   normalizeDomains(append(append([]string{}, routeDomains...), listener.Autocert.Domains...)),
			Muxes:     append([]string{}, listener.Muxes...),
			Synthetic: isLegacyListenerName(listener.Name),
		}
		specs[ix] = spec
	}
	return specs, nil
}

func resolveNormalizedListenerServer(server ListenerServer) (normalizedListenerServer, error) {
	readTimeout, err := parseOptionalDuration(server.ReadTimeout)
	if err != nil {
		return normalizedListenerServer{}, err
	}
	readHeaderTimeout, err := parseOptionalDuration(server.ReadHeaderTimeout)
	if err != nil {
		return normalizedListenerServer{}, err
	}
	writeTimeout, err := parseOptionalDuration(server.WriteTimeout)
	if err != nil {
		return normalizedListenerServer{}, err
	}
	idleTimeout, err := parseOptionalDuration(server.IdleTimeout)
	if err != nil {
		return normalizedListenerServer{}, err
	}
	return normalizedListenerServer{
		ReadTimeout:       readTimeout,
		ReadHeaderTimeout: readHeaderTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    server.MaxHeaderBytes,
	}, nil
}
