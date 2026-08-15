// Package enproxy provides a complete proxy implementation with support
// for HTTP, HTTP/2, and NASSH, with OAUTH authentication, all in a simple
// API to use.
//
// This package glues together the default go net/http/httputil ReverseProxy
// packaged in proxy/httpp and the SSH over HTTPs implementation in proxy/nasshp
// together witha frontend server implemented using net/http, packaged in
// lib/khttp.
//
// The simplest use of this library is via flags:
//
//	import (
//	    // Secure random numbers.
//	    "github.com/ccontavalli/enkit/lib/srand"
//	    "github.com/ccontavalli/enkit/lib/kflags"
//	    "flag"
//	)
//
//	flags := enproxy.DefaultFlags()
//	flags.Register(&kflags.GoFlagSet{FlagSet: flag.CommandLine})
//
//	// Parse flags after registering them!!
//	flag.Parse()
//
//	proxy, err := enproxy.New(srand.Default, enproxy.FromFlags(flags))
//	if err != nil {
//	  ...
//	}
//
//	proxy.Run()
//
// You can, of course, create a proxy manually with the desired options.
// In that case, you want to use `WithConfig` and other `With.*` modifiers
// to set all the desired options.
package enproxy

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/factory"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/khttp/multiserver"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/oauth"
	ocookie "github.com/ccontavalli/enkit/lib/oauth/cookie"
	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/proxy/httpp"
	"github.com/ccontavalli/enkit/proxy/nasshp"
	"github.com/ccontavalli/enkit/proxy/utils"
	"github.com/prometheus/client_golang/prometheus"
)

// Module structs configure named runtime handler instances. A route selects an
// instance with Mapping.Module and supplies per-route settings in Target.
// Several routes may intentionally share the same module instance so runtime
// state, metrics, caches, and future counters are shared across mounts. An
// empty module name selects the implicit "default" instance.
type ProxyModule struct {
	To        string           `json:"to,omitempty" yaml:"to,omitempty" toml:"to,omitempty"`
	Transform *httpp.Transform `json:"transform,omitempty" yaml:"transform,omitempty" toml:"transform,omitempty"`
}

type ProxyTarget struct {
	To        string           `json:"to,omitempty" yaml:"to,omitempty" toml:"to,omitempty"`
	Transform *httpp.Transform `json:"transform,omitempty" yaml:"transform,omitempty" toml:"transform,omitempty"`
}

type NasshModule struct {
	RelayHost string `json:"relayhost,omitempty" yaml:"relayhost,omitempty" toml:"relayhost,omitempty"`
}

type NasshTarget struct {
	RelayHost string `json:"relayhost,omitempty" yaml:"relayhost,omitempty" toml:"relayhost,omitempty"`
}

type MetricsModule struct {
}

type MetricsTarget struct {
}

type ControlModule struct {
}

type ControlTarget struct {
	WebUI *bool `json:"webui,omitempty" yaml:"webui,omitempty" toml:"webui,omitempty"`
}

type Target struct {
	Proxy   *ProxyTarget   `json:"proxy,omitempty" yaml:"proxy,omitempty" toml:"proxy,omitempty"`
	Nassh   *NasshTarget   `json:"nassh,omitempty" yaml:"nassh,omitempty" toml:"nassh,omitempty"`
	Metrics *MetricsTarget `json:"metrics,omitempty" yaml:"metrics,omitempty" toml:"metrics,omitempty"`
	Control *ControlTarget `json:"control,omitempty" yaml:"control,omitempty" toml:"control,omitempty"`
}

type Mapping struct {
	Name string            `json:"name,omitempty" yaml:"name,omitempty" toml:"name,omitempty"`
	From httpp.HostPath    `json:"from,omitempty" yaml:"from,omitempty" toml:"from,omitempty"`
	Auth httpp.MappingAuth `json:"auth,omitempty" yaml:"auth,omitempty" toml:"auth,omitempty"`
	// Module selects the named runtime handler instance for this route. If
	// empty, the route uses the implicit "default" instance for the target kind.
	Module string `json:"module,omitempty" yaml:"module,omitempty" toml:"module,omitempty"`
	Target Target `json:"target,omitempty" yaml:"target,omitempty" toml:"target,omitempty"`
}

type Mux struct {
	Mapping []Mapping `json:"mapping,omitempty" yaml:"mapping,omitempty" toml:"mapping,omitempty"`
}

const defaultModuleName = "default"
const defaultMuxName = "default"

// Config is the content of the proxy configuration file.
type Config struct {
	ProxyModules   map[string]ProxyModule   `json:"proxymodules,omitempty" yaml:"proxymodules,omitempty" toml:"proxymodules,omitempty"`
	NasshModules   map[string]NasshModule   `json:"nasshmodules,omitempty" yaml:"nasshmodules,omitempty" toml:"nasshmodules,omitempty"`
	MetricsModules map[string]MetricsModule `json:"metricsmodules,omitempty" yaml:"metricsmodules,omitempty" toml:"metricsmodules,omitempty"`
	ControlModules map[string]ControlModule `json:"controlmodules,omitempty" yaml:"controlmodules,omitempty" toml:"controlmodules,omitempty"`

	// Which URLs to map to which modules or targets.
	Mapping []Mapping `json:"mapping,omitempty" yaml:"mapping,omitempty" toml:"mapping,omitempty"`
	// Named route tables. Listeners select muxes by name, and selected mappings
	// are merged into that listener's route table in configured order.
	Muxes map[string]Mux `json:"muxes,omitempty" yaml:"muxes,omitempty" toml:"muxes,omitempty"`
	// Listeners serve one or more mux route tables.
	//
	// Listener reloads are best-effort, not all-or-nothing transactions. A
	// "safe" reload means enproxy tries to avoid closing the existing listen
	// socket before the replacement is ready; it does not guarantee zero failed
	// requests during the reload.
	//
	// Normally safe changes include route/module/auth changes, listener renames
	// that keep the same fixed bind address, and HTTP/TLS handler changes that
	// keep the same listener identity. Changes that can interrupt traffic
	// include changing a fixed bind address, removing a listener, adding a
	// listener whose bind cannot be opened, or any replacement that requires a
	// new socket.
	//
	// Fixed-port listeners are identified by bind address, so their names are
	// administrative labels. Ephemeral listeners, such as 127.0.0.1:0, are
	// identified by name and bind address; keeping the same name preserves the
	// assigned port across reloads, while renaming gets a new port.
	//
	// Saving config only writes the configured store. Applying config, or
	// reloading from the store, changes the running process.
	Listeners []Listener `json:"listeners,omitempty" yaml:"listeners,omitempty" toml:"listeners,omitempty"`
	// Extra domains for which to obtain a certificate.
	Domains []string `json:"domains,omitempty" yaml:"domains,omitempty" toml:"domains,omitempty"`
	// List of allowed tunnels.
	Tunnels []string `json:"tunnels,omitempty" yaml:"tunnels,omitempty" toml:"tunnels,omitempty"`
}

type MissingConfigPolicy string

const (
	MissingConfigAuto     MissingConfigPolicy = "auto"
	MissingConfigEmbedded MissingConfigPolicy = "embedded"
	MissingConfigError    MissingConfigPolicy = "error"
)

var errMissingConfig = errors.New("missing config")
var errConfigStoreUnavailable = errors.New("configuration store is not available")

func (m MissingConfigPolicy) Valid() bool {
	switch m {
	case MissingConfigAuto, MissingConfigEmbedded, MissingConfigError:
		return true
	default:
		return false
	}
}

func canonicalModuleName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return defaultModuleName
	}
	return name
}

func validateModuleName(kind, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("%s module map cannot use an empty name; use %q", kind, defaultModuleName)
	}
	if trimmed != name {
		return fmt.Errorf("%s module %q must not have leading or trailing whitespace", kind, name)
	}
	return nil
}

func validateModuleNames[T any](kind string, modules map[string]T) error {
	for name := range modules {
		if err := validateModuleName(kind, name); err != nil {
			return err
		}
	}
	return nil
}

func validateRouteNames(mappings []Mapping) error {
	seen := map[string]int{}
	for ix, mapping := range mappings {
		name := strings.TrimSpace(mapping.Name)
		if name == "" {
			continue
		}
		if previous, found := seen[name]; found {
			return fmt.Errorf("mapping entry %d uses duplicate route name %q already used by mapping entry %d", ix, name, previous)
		}
		seen[name] = ix
	}
	return nil
}

func resolveModule[T any](kind string, modules map[string]T, name string) (T, error) {
	name = canonicalModuleName(name)
	var zero T
	if name == defaultModuleName {
		if modules == nil {
			return zero, nil
		}
		return modules[defaultModuleName], nil
	}

	module, ok := modules[name]
	if !ok {
		return zero, fmt.Errorf("unknown %s module %q", kind, name)
	}
	return module, nil
}

// ConfigNormalizer materializes the effective config seen by CLI inspection
// and runtime reload.
//
// NormalizeConfig applies representable target defaults and cross-cutting
// policy rewrites that are part of the config enproxy will actually use. The
// result is what Parse, ApplyConfigStruct, config check, and config print all
// consume so those paths stay in sync.
type ConfigNormalizer struct {
	moduleKinds                []moduleKind
	withoutAuthentication      bool
	unsafeIgnoreAuthentication bool
}

// NewConfigNormalizer returns a normalizer configured with the provided
// runtime defaults and authentication policy.
func NewConfigNormalizer(defaultNasshRelayHost string, withoutAuthentication, unsafeIgnoreAuthentication bool) (*ConfigNormalizer, error) {
	if unsafeIgnoreAuthentication && !withoutAuthentication {
		return nil, kflags.NewUsageErrorf("--unsafe-ignore-authentication requires --without-authentication")
	}
	return &ConfigNormalizer{
		moduleKinds:                newModuleKinds(defaultNasshRelayHost),
		withoutAuthentication:      withoutAuthentication,
		unsafeIgnoreAuthentication: unsafeIgnoreAuthentication,
	}, nil
}

// NormalizeConfig returns a copy of config with representable runtime defaults
// and policy rewrites applied explicitly.
func (normalizer *ConfigNormalizer) NormalizeConfig(config Config) (Config, Warnings, error) {
	normalized := config
	normalized.Domains = normalizeDomains(config.Domains)
	if len(config.Mapping) > 0 && len(config.Muxes[defaultMuxName].Mapping) > 0 {
		return Config{}, nil, fmt.Errorf("config defines both top-level mapping and muxes.%s.mapping; move default routes to one place", defaultMuxName)
	}
	listeners, err := normalizeListeners(config.Listeners)
	if err != nil {
		return Config{}, nil, err
	}
	normalized.Listeners = listeners
	var warnings Warnings

	normalized.Mapping, err = normalizer.normalizeMappings(&normalized, config.Mapping, &warnings)
	if err != nil {
		return Config{}, nil, err
	}
	normalized.Muxes = make(map[string]Mux, len(config.Muxes))
	for _, name := range sortedMuxNames(config.Muxes) {
		trimmedName := strings.TrimSpace(name)
		if trimmedName == "" {
			return Config{}, nil, fmt.Errorf("mux map cannot use an empty name; use %q", defaultMuxName)
		}
		if trimmedName != name {
			return Config{}, nil, fmt.Errorf("mux %q must not have leading or trailing whitespace", name)
		}
		mux := config.Muxes[name]
		mapping, err := normalizer.normalizeMappings(&normalized, mux.Mapping, &warnings)
		if err != nil {
			return Config{}, nil, fmt.Errorf("mux %q: %w", name, err)
		}
		mux.Mapping = mapping
		normalized.Muxes[name] = mux
	}
	if len(allMuxMappings(normalized)) > 0 {
		muxNames := map[string]bool{}
		for _, mux := range effectiveMuxes(normalized) {
			muxNames[mux.Name] = true
		}
		for ix, listener := range normalized.Listeners {
			for _, mux := range listener.Muxes {
				if muxNames[mux] {
					continue
				}
				return Config{}, nil, fmt.Errorf("listener entry %d references unknown mux %q", ix, mux)
			}
		}
	}

	return normalized, warnings, nil
}

func (normalizer *ConfigNormalizer) normalizeMappings(config *Config, mappings []Mapping, warnings *Warnings) ([]Mapping, error) {
	normalized := make([]Mapping, len(mappings))
	for ix, mapping := range mappings {
		normalizedMapping := mapping
		normalizedMapping.Name = strings.TrimSpace(mapping.Name)
		normalizedMapping.From.Host = utils.NormalizeHost(mapping.From.Host)
		if normalizedMapping.From.Path == "" {
			normalizedMapping.From.Path = "/"
		}

		kind, err := moduleKindForTarget(normalizer.moduleKinds, normalizedMapping.Target)
		if err != nil {
			return nil, fmt.Errorf("error in mapping entry %d - %w", ix, err)
		}
		target, err := kind.NormalizeTarget(config, ix, normalizedMapping)
		if err != nil {
			return nil, err
		}
		normalizedMapping.Target = target
		if normalizedMapping.Auth != httpp.MappingPublic && normalizedMapping.Target.Nassh == nil && normalizer.withoutAuthentication {
			if !normalizer.unsafeIgnoreAuthentication {
				return nil, fmt.Errorf("error in mapping entry %d - authentication was requested, but --without-authentication was specified; pass --unsafe-ignore-authentication to treat it as public for testing", ix)
			}
			warnings.Add(fmt.Sprintf("mapping entry %d requested authentication, but it is being treated as public due to --unsafe-ignore-authentication", ix))
			normalizedMapping.Auth = httpp.MappingPublic
		}
		normalized[ix] = normalizedMapping
	}
	return normalized, nil
}

// NormalizeConfig returns a copy of config with representable runtime defaults
// applied explicitly.
func NormalizeConfig(config Config, defaultNasshRelayHost string) (Config, error) {
	normalizer, err := NewConfigNormalizer(defaultNasshRelayHost, false, false)
	if err != nil {
		return Config{}, err
	}
	normalized, _, err := normalizer.NormalizeConfig(config)
	return normalized, err
}

// EffectiveConfig returns NormalizeConfig for backward compatibility.
func EffectiveConfig(config Config, defaultNasshRelayHost string) (Config, error) {
	return NormalizeConfig(config, defaultNasshRelayHost)
}

// Warnings represents a list of warnings.
type Warnings []string

// Add adds a new warning.
func (w *Warnings) Add(warning string) {
	(*w) = append(*w, warning)
}

func (w *Warnings) AddOnce(warning string) {
	for _, existing := range *w {
		if existing == warning {
			return
		}
	}
	w.Add(warning)
}

// Print prints the list of warnings.
//
// For example:
//
//	warnings.Print(log.Printf)
//
// or:
//
//	warnings.Print(klogger.Warnf)
func (w *Warnings) Print(printer logger.Printer) {
	for _, warn := range *w {
		printer("%s", warn)
	}
}

// ActiveConfig is a read-only snapshot of the current runtime state.
// Callers must not mutate slices or nested values returned in it.
type ActiveConfig struct {
	Config            Config
	Warnings          Warnings
	AppliedGeneration uint64
	AppliedAt         time.Time
	ConfigStore       string
	ListenerStatus    []ListenerStatus
	ListenerErrors    []ListenerError
}

// Parse verifies and indexes a loaded Config.
//
// Returns the parsed whitelist of tunnels allowed, followed by a list of warnings.
func (config *Config) Parse() (utils.PatternList, Warnings, error) {
	var warn Warnings

	mappings := allMuxMappings(*config)
	if len(mappings) <= 0 {
		return nil, warn, kflags.NewUsageErrorf("config file: has no Mapping(s) defined")
	}
	for _, kind := range moduleKinds {
		for _, name := range kind.ModuleNames(config) {
			if err := validateModuleName(kind.Kind(), name); err != nil {
				return nil, warn, kflags.NewUsageErrorf("config file: %w", err)
			}
		}
	}
	if err := validateRouteNames(mappings); err != nil {
		return nil, warn, kflags.NewUsageErrorf("config file: %w", err)
	}
	if err := validateListeners(config.Listeners); err != nil {
		return nil, warn, kflags.NewUsageErrorf("config file: %w", err)
	}

	for _, mux := range effectiveMuxes(*config) {
		for ix, mapping := range mux.Mapping {
			label := muxMappingLabel(mux, ix)
			kind, err := moduleKindForTarget(moduleKinds, mapping.Target)
			if err != nil {
				return nil, warn, kflags.NewUsageErrorf("config file: %s %w", label, err)
			}
			if err := kind.Check(config, ix, mapping, &warn); err != nil {
				return nil, warn, kflags.NewUsageErrorf("config file: %s - %w", label, err)
			}
		}
	}

	wl, err := utils.NewPatternList(config.Tunnels)
	if err != nil {
		return nil, warn, kflags.NewUsageErrorf("config file: illegal patterns specified in tunnels: %s", err)
	}

	return wl, warn, nil
}

// Flags represents command line flags necessary to define a proxy.
type Flags struct {
	Http       *khttp.Flags
	Oauth      *oauth.RedirectorFlags
	Nassh      *nasshp.Flags
	Prometheus *khttp.Flags
	// ConfigStore controls the backend used to resolve and read --config.
	ConfigStore *factory.Flags

	// ConfigPath identifies the config entry to read from ConfigStore.
	ConfigPath string
	// ConfigMissing controls what happens when the selected config is missing.
	ConfigMissing              MissingConfigPolicy
	DisabledAuthentication     bool
	UnsafeIgnoreAuthentication bool
}

// DefaultFlags returns the default flags.
//
// The default is generally a valid, working, one except for mandatory
// configuration parameters.
func DefaultFlags() *Flags {
	fl := &Flags{
		Http:          khttp.DefaultFlags(),
		Oauth:         oauth.DefaultRedirectorFlags(),
		Nassh:         nasshp.DefaultFlags(),
		Prometheus:    khttp.DefaultFlags(),
		ConfigStore:   factory.DefaultAppConfigFlags(),
		ConfigMissing: MissingConfigAuto,
	}

	// By default, disable the prometheus server.
	fl.Prometheus.HttpPort = 0
	return fl
}

// Register register the flags necessary to configure enproxy.
func (fl *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	fl.Http.Register(set, prefix)
	fl.Oauth.Register(set, prefix)
	fl.Nassh.Register(set, prefix)
	fl.Prometheus.Register(set, prefix+"prometheus-")
	fl.ConfigStore.Register(set, prefix)

	set.StringVar(&fl.ConfigPath, prefix+"config", fl.ConfigPath,
		"Path of the proxy config entry to load from the configured config store. Directory-backed stores accept filesystem paths; other backends typically use app/ns/key.")
	set.StringVar((*string)(&fl.ConfigMissing), prefix+"config-missing", string(fl.ConfigMissing), "What to do when the selected config is missing: auto, embedded, or error.")
	set.BoolVar(&fl.DisabledAuthentication, prefix+"without-authentication", false, "disable authentication for all routes")
	set.BoolVar(&fl.UnsafeIgnoreAuthentication, prefix+"unsafe-ignore-authentication", false, "testing only: with --without-authentication, treat proxy and metrics routes requesting authentication as public instead of rejecting the config")

	return fl
}

// Starter is a function capable of starting a web server.
//
// Requires providing a logger, an http.Handler (typically some form of mux), and
// a list of domains for which an https certificate is necessary.
type Starter func(log logger.Printer, handler http.Handler, domains ...string) error

// StarterFromFlags creates a starter from kserver.Flags.
func StarterFromFlags(flags *khttp.Flags) Starter {
	if flags.HttpPort == 0 && flags.HttpsPort == 0 {
		return nil
	}

	return func(log logger.Printer, handler http.Handler, domains ...string) error {
		return khttp.Run(khttp.WithLogger(log), khttp.FromFlags(flags, domains...), khttp.WithConfigModifiers(khttp.WithHandler(handler)))
	}
}

type Options struct {
	rng srand.Rand
	log logger.Logger

	metrics       Starter
	flagListeners []Listener

	gatherer prometheus.Gatherer
	register prometheus.Registerer

	configWorkspace  config.StoreWorkspace
	configStore      config.Store
	configBinding    config.Binding
	configStoreLabel string
	configMissing    MissingConfigPolicy
	defaultConfig    *Config
	config           *Config

	pmods []httpp.Modifier
	nmods []nasshp.Modifier

	authenticate               oauth.Authenticate
	withoutNasshAuthentication bool
	withoutAuthentication      bool
	unsafeIgnoreAuthentication bool
}

// Modifier updates enproxy construction options.
//
// Modifiers are applied in order, and later modifiers win. In particular,
// config source modifiers such as FromFlags, WithConfig, WithConfigFile, and
// WithConfigStore intentionally override earlier config sources.
type Modifier func(opt *Options) error
type Modifiers []Modifier

func (mods Modifiers) Apply(o *Options) error {
	for _, m := range mods {
		if err := m(o); err != nil {
			return err
		}
	}
	return nil
}

func (op *Options) closeConfigStore() error {
	store := op.configStore
	workspace := op.configWorkspace
	op.configBinding = nil
	op.configStore = nil
	op.configWorkspace = nil
	op.configStoreLabel = ""

	var errs []error
	if store != nil {
		errs = append(errs, store.Close())
	}
	if workspace != nil {
		errs = append(errs, workspace.Close())
	}
	return errors.Join(errs...)
}

func WithConfig(config Config) Modifier {
	return func(op *Options) error {
		if err := op.closeConfigStore(); err != nil {
			return err
		}
		op.config = &config
		return nil
	}
}

// WithConfigFile parses the provided config immediately and overrides any
// earlier config source modifier.
func WithConfigFile(name string, data []byte) Modifier {
	return func(op *Options) error {
		if err := op.closeConfigStore(); err != nil {
			return err
		}
		var parsed Config
		if err := marshal.UnmarshalDefault(name, data, marshal.Json, &parsed); err != nil {
			return kflags.NewUsageErrorf("Invalid configuration file '%s': %w", name, err)
		}
		op.config = &parsed
		return nil
	}
}

func withConfigStore(workspace config.StoreWorkspace, store config.Store, binding config.Binding, explicit bool, label string) Modifier {
	return func(op *Options) error {
		if err := op.closeConfigStore(); err != nil {
			return err
		}
		op.configWorkspace = workspace
		op.configStore = store
		op.configBinding = binding
		op.configStoreLabel = strings.TrimSpace(label)

		var loaded Config
		err := binding.Unmarshal(&loaded)
		if err == nil {
			op.config = &loaded
			return nil
		}
		if !os.IsNotExist(err) {
			_ = op.closeConfigStore()
			return fmt.Errorf("failed to load configuration from the configured store: %w", err)
		}

		missingErr := kflags.NewUsageErrorf("Default configuration %q does not exist in the configured store", defaultConfigTargetLabel)
		if explicit {
			missingErr = kflags.NewUsageErrorf("Configuration does not exist in the configured store")
		}

		switch op.configMissing {
		case MissingConfigAuto:
			if explicit {
				_ = op.closeConfigStore()
				return missingErr
			}
		case MissingConfigError:
			_ = op.closeConfigStore()
			return missingErr
		case MissingConfigEmbedded:
			// fall through
		default:
			if !op.configMissing.Valid() {
				_ = op.closeConfigStore()
				return kflags.NewUsageErrorf("Invalid value for --config-missing: %q", op.configMissing)
			}
		}

		if op.defaultConfig == nil {
			_ = op.closeConfigStore()
			return missingErr
		}
		op.config = op.defaultConfig
		return nil
	}
}

// WithConfigStore installs an explicitly selected config store binding and
// loads it immediately.
//
// Order matters: later config source modifiers override earlier ones. Apply
// WithDefaultConfigFile before WithConfigStore if you want the embedded config
// to be used as the missing-config fallback when the missing-config policy
// allows it.
func WithConfigStore(workspace config.StoreWorkspace, store config.Store, binding config.Binding) Modifier {
	return withConfigStore(workspace, store, binding, true, "configured store")
}

// WithDefaultConfigStore installs the implicit default config store binding and
// loads it immediately.
//
// Order matters: later config source modifiers override earlier ones. Apply
// WithDefaultConfigFile before WithDefaultConfigStore if you want the embedded
// config to be used as the missing-config fallback when the missing-config
// policy allows it.
func WithDefaultConfigStore(workspace config.StoreWorkspace, store config.Store, binding config.Binding) Modifier {
	return withConfigStore(workspace, store, binding, false, defaultConfigTargetLabel)
}

// WithDefaultConfigFile provides an embedded fallback config used when the
// selected config is missing and the missing-config policy allows it.
//
// Order matters: apply this before WithConfigStore or FromFlags if you want it
// to affect their eager config loading.
func WithDefaultConfigFile(name string, data []byte) Modifier {
	return func(op *Options) error {
		var parsed Config
		if err := marshal.UnmarshalDefault(name, data, marshal.Json, &parsed); err != nil {
			return kflags.NewUsageErrorf("Invalid configuration file '%s': %w", name, err)
		}
		op.defaultConfig = &parsed
		return nil
	}
}

func WithConfigMissing(policy MissingConfigPolicy) Modifier {
	return func(op *Options) error {
		if !policy.Valid() {
			return kflags.NewUsageErrorf("Invalid value for --config-missing: %q", policy)
		}
		op.configMissing = policy
		return nil
	}
}

func WithDisabledAuthentication(disabled bool) Modifier {
	return func(op *Options) error {
		op.withoutAuthentication = disabled
		if disabled {
			op.authenticate = nil
		}
		return nil
	}
}

// WithDisabledNasshAuthentication disables authentication only for NASSH routes.
func WithDisabledNasshAuthentication(disabled bool) Modifier {
	return func(op *Options) error {
		op.withoutNasshAuthentication = disabled
		return nil
	}
}

func WithUnsafeIgnoreAuthentication(unsafe bool) Modifier {
	return func(op *Options) error {
		op.unsafeIgnoreAuthentication = unsafe
		return nil
	}
}

func WithAuthenticator(auth oauth.Authenticate) Modifier {
	return func(op *Options) error {
		op.authenticate = auth
		return nil
	}
}

func WithMetricsStarter(starter Starter) Modifier {
	return func(op *Options) error {
		op.metrics = starter
		return nil
	}
}

func WithHttpFlags(flags *khttp.Flags) Modifier {
	return func(op *Options) error {
		listeners, err := synthesizeLegacyListeners(flags)
		if err != nil {
			return err
		}
		op.flagListeners = listeners
		return nil
	}
}

func WithMetricsFlags(flags *khttp.Flags) Modifier {
	return func(op *Options) error {
		return WithMetricsStarter(StarterFromFlags(flags))(op)
	}
}

func WithPrometheus(gatherer prometheus.Gatherer, register prometheus.Registerer) Modifier {
	return func(op *Options) error {
		op.gatherer = gatherer
		op.register = register
		return nil
	}
}

func WithProxyMods(pmods ...httpp.Modifier) Modifier {
	return func(op *Options) error {
		op.pmods = append(op.pmods, pmods...)
		return nil
	}
}

func WithNasshpMods(nmods ...nasshp.Modifier) Modifier {
	return func(op *Options) error {
		op.nmods = append(op.nmods, nmods...)
		return nil
	}
}

func WithOauthRedirector(rflags *oauth.RedirectorFlags) Modifier {
	return func(op *Options) error {
		redirector, err := oauth.NewRedirector(oauth.WithRedirectorFlags(rflags))
		if err != nil {
			return err
		}
		if err := WithAuthenticator(redirector.Authenticate)(op); err != nil {
			return err
		}
		return WithProxyMods(
			httpp.WithStripCookie([]string{redirector.CredentialsCookieName()}),
		)(op)
	}
}

func WithOauthCookieStripper(baseCookie string) Modifier {
	return WithProxyMods(httpp.WithStripCookie([]string{ocookie.CredentialsCookieName(baseCookie)}))
}

func WithLogging(logger logger.Logger) Modifier {
	return func(op *Options) error {
		op.log = logger
		return nil
	}
}

// OpenConfigBinding opens the config store entry selected by flags.
//
// The explicit return reports whether the caller selected an explicit --config
// path instead of the implicit default config target.
func OpenConfigBinding(rng srand.Rand, flags *Flags) (config.StoreWorkspace, config.Store, config.Binding, bool, error) {
	path := strings.TrimSpace(flags.ConfigPath)
	storeFlags := flags.ConfigStore
	if path != "" && storeFlags.Directory.Path == "" {
		flagsClone := *storeFlags
		dirClone := *storeFlags.Directory
		dirClone.Path = "/"
		flagsClone.Directory = &dirClone
		storeFlags = &flagsClone
	}

	workspace, err := factory.NewStore(rng, factory.FromFlags(storeFlags))
	if err != nil {
		return nil, nil, nil, false, err
	}

	explicit := path != ""
	parsed := config.ParsedPath{}
	if explicit {
		parsed, err = config.ResolvePathNative(workspace, path)
	} else {
		parsed, err = config.ResolvePathWithinStore(config.StoreRoot{AppName: "enproxy"}, "enproxy")
	}
	if err != nil {
		_ = workspace.Close()
		return nil, nil, nil, false, err
	}

	store, err := parsed.OpenStore(workspace)
	if err != nil {
		_ = workspace.Close()
		target := defaultConfigTargetLabel
		if explicit {
			target = path
		}
		return nil, nil, nil, false, fmt.Errorf("failed to open config namespace for %q: %w", target, err)
	}

	return workspace, store, parsed.Bind(store), explicit, nil
}

func normalizeAndParseConfig(config Config, normalizer *ConfigNormalizer) (Config, utils.PatternList, Warnings, error) {
	return normalizeAndParseConfigWithFlagListeners(config, normalizer, nil)
}

func normalizeAndParseConfigWithFlagListeners(config Config, normalizer *ConfigNormalizer, flagListeners []Listener) (Config, utils.PatternList, Warnings, error) {
	mergedListeners, err := mergeListeners(config.Listeners, flagListeners)
	if err != nil {
		return Config{}, nil, nil, err
	}
	config.Listeners = mergedListeners

	normalized, warnings, err := normalizer.NormalizeConfig(config)
	if err != nil {
		return Config{}, nil, nil, err
	}
	warnings = append(warnings, legacyHTTPSCertificateWarnings(flagListeners)...)
	wl, parseWarnings, err := normalized.Parse()
	if err != nil {
		return Config{}, nil, nil, err
	}
	warnings = append(warnings, parseWarnings...)
	return normalized, wl, warnings, nil
}

// ParseConfigBinding loads the bound config as the current Config format,
// normalizes representable defaults, and validates the resulting config.
func (normalizer *ConfigNormalizer) ParseConfigBinding(binding config.Binding) (Config, Warnings, error) {
	var loaded Config
	if err := binding.Unmarshal(&loaded); err != nil {
		return Config{}, nil, err
	}
	normalized, _, warnings, err := normalizeAndParseConfig(loaded, normalizer)
	if err != nil {
		return Config{}, nil, err
	}
	return normalized, warnings, nil
}

// ParseConfigBinding loads the bound config as the current Config format,
// normalizes representable defaults, and validates the resulting config.
func ParseConfigBinding(binding config.Binding, defaultNasshRelayHost string) (Config, Warnings, error) {
	normalizer, err := NewConfigNormalizer(defaultNasshRelayHost, false, false)
	if err != nil {
		return Config{}, nil, err
	}
	return normalizer.ParseConfigBinding(binding)
}

// RuntimeModifiersFromFlags returns the non-config modifiers implied by flags.
//
// Callers that already hold a config snapshot can combine these with WithConfig
// to validate or start enproxy without reopening the configured store.
func RuntimeModifiersFromFlags(flags *Flags) (Modifiers, error) {
	if flags.UnsafeIgnoreAuthentication && !flags.DisabledAuthentication {
		return nil, kflags.NewUsageErrorf("--unsafe-ignore-authentication requires --without-authentication")
	}

	mods := Modifiers{
		WithConfigMissing(flags.ConfigMissing),
		WithDisabledAuthentication(flags.DisabledAuthentication),
		WithUnsafeIgnoreAuthentication(flags.UnsafeIgnoreAuthentication),
		WithNasshpMods(nasshp.FromFlags(flags.Nassh)),
		WithHttpFlags(flags.Http),
		WithMetricsFlags(flags.Prometheus),
	}
	if flags.Oauth.AuthURL != "" {
		if flags.DisabledAuthentication {
			mods = append(mods, WithOauthCookieStripper(flags.Oauth.BaseCookie))
		} else {
			mods = append(mods, WithOauthRedirector(flags.Oauth))
		}
	}
	return mods, nil
}

// FromFlags applies the current CLI configuration to enproxy.
//
// Like every other modifier, order matters: later modifiers may override the
// config source, HTTP starter, metrics starter, or authentication configured
// here. FromFlags is intentionally a thin wrapper around the corresponding
// With* modifiers. It also loads the selected config store binding
// immediately, so apply WithDefaultConfigFile before FromFlags if you want
// embedded fallback to participate in missing-config handling.
func FromFlags(flags *Flags) Modifier {
	return func(op *Options) error {
		mods, err := RuntimeModifiersFromFlags(flags)
		if err != nil {
			return err
		}
		if err := mods.Apply(op); err != nil {
			return err
		}

		workspace, store, binding, explicit, err := OpenConfigBinding(op.rng, flags)
		if err != nil {
			return err
		}

		label := defaultConfigTargetLabel
		if explicit {
			label = strings.TrimSpace(flags.ConfigPath)
		}
		if err := withConfigStore(workspace, store, binding, explicit, label)(op); err != nil {
			return err
		}
		return nil
	}
}

type Enproxy struct {
	rng srand.Rand

	log logger.Logger

	applyMu sync.Mutex
	mu      sync.Mutex

	domains    []string
	listeners  []normalizedListenerSpec
	server     *multiserver.MultiServer
	serverDone chan struct{}

	activeConfig     Config
	activeWarnings   Warnings
	activeGeneration uint64
	activeAppliedAt  time.Time
	listenerErrors   []ListenerError

	whitelist     *utils.ReplaceableWhitelist
	modules       map[string]runtimeModule
	moduleMetrics *moduleMetricsManager

	register prometheus.Registerer
	gatherer prometheus.Gatherer

	configWorkspace  config.StoreWorkspace
	configStore      config.Store
	configBinding    config.Binding
	configStoreLabel string

	flagListeners []Listener
	listenerMods  []multiserver.Modifier
	metrics       Starter

	pmods                      []httpp.Modifier
	nmods                      []nasshp.Modifier
	normalizer                 *ConfigNormalizer
	authenticate               oauth.Authenticate
	withoutNasshAuthentication bool
	withoutAuthentication      bool
	unsafeIgnoreAuthentication bool
}

// New constructs an Enproxy by applying modifiers in order.
//
// Modifier order is part of the API. Callers are expected to choose a coherent
// sequence, and later modifiers override earlier ones.
func New(rng srand.Rand, mods ...Modifier) (*Enproxy, error) {
	op := &Options{
		rng:           rng,
		log:           &logger.DefaultLogger{Printer: log.Printf},
		configMissing: MissingConfigAuto,
	}
	if err := Modifiers(mods).Apply(op); err != nil {
		return nil, err
	}

	ep := &Enproxy{
		rng:                        rng,
		log:                        op.log,
		whitelist:                  utils.NewReplaceableWhitelist(),
		modules:                    map[string]runtimeModule{},
		flagListeners:              append([]Listener(nil), op.flagListeners...),
		metrics:                    op.metrics,
		listeners:                  nil,
		gatherer:                   op.gatherer,
		register:                   op.register,
		pmods:                      append([]httpp.Modifier{httpp.WithLogging(op.log), httpp.WithAuthenticator(op.authenticate)}, op.pmods...),
		authenticate:               op.authenticate,
		withoutNasshAuthentication: op.withoutNasshAuthentication,
		withoutAuthentication:      op.withoutAuthentication,
		unsafeIgnoreAuthentication: op.unsafeIgnoreAuthentication,
	}
	ep.nmods = append([]nasshp.Modifier{nasshp.WithFilter(ep.whitelist.Allow), nasshp.WithLogging(op.log)}, op.nmods...)
	defaultRelayHost, err := nasshp.RelayHostFromModifiers(rng, ep.nmods...)
	if err != nil {
		return nil, err
	}
	ep.normalizer, err = NewConfigNormalizer(defaultRelayHost, op.withoutAuthentication, op.unsafeIgnoreAuthentication)
	if err != nil {
		return nil, err
	}
	if op.authenticate == nil && !op.withoutAuthentication && !op.withoutNasshAuthentication {
		op.log.Warnf("ssh gateway disabled as no authentication was configured")
	}
	if op.withoutAuthentication {
		op.log.Errorf("Watch out! The proxy is being started without authentication!")
	} else if op.withoutNasshAuthentication {
		op.log.Errorf("Watch out! SSH tunneling is being started without authentication!")
	}

	cleanupConfig := true
	defer func() {
		if cleanupConfig {
			_ = ep.closeConfigStore()
		}
	}()

	gatherer, register, err := resolvePrometheus(op.gatherer, op.register)
	if err != nil {
		return nil, err
	}
	ep.gatherer = gatherer
	ep.register = register
	ep.moduleMetrics = newModuleMetricsManager(ep.register)

	ep.configWorkspace = op.configWorkspace
	ep.configStore = op.configStore
	ep.configBinding = op.configBinding
	ep.configStoreLabel = op.configStoreLabel

	config := Config{}
	if op.config != nil {
		config = *op.config
	}
	if err := ep.ApplyConfigStruct(config); err != nil {
		return nil, err
	}

	cleanupConfig = false
	return ep, nil
}

func normalizeDomains(domains []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, domain := range domains {
		normalized := utils.NormalizeHost(khttp.LooselyGetHost(domain))
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	return out
}

const defaultConfigTargetLabel = "enproxy/enproxy"

func collectDomains(desired *desiredState, plans map[string]modulePlan) []string {
	domains := append([]string{}, desired.Domains...)
	for _, table := range desired.RouteTables {
		for _, route := range table.Routes {
			domains = append(domains, route.Target.From.Host)
		}
	}
	for _, desiredModule := range desired.Modules {
		plan := plans[desiredModule.ID()]
		domains = append(domains, plan.Domains()...)
	}
	return normalizeDomains(domains)
}

func closeRuntimeModules(log logger.Logger, modules []runtimeModule) {
	for _, module := range modules {
		if err := module.Close(); err != nil {
			log.Warnf("failed closing stale module %s: %v", module.ID(), err)
		}
	}
}

func (ep *Enproxy) GetActiveConfig() ActiveConfig {
	ep.mu.Lock()
	active := ActiveConfig{
		Config:            ep.activeConfig,
		Warnings:          ep.activeWarnings,
		AppliedGeneration: ep.activeGeneration,
		AppliedAt:         ep.activeAppliedAt,
		ConfigStore:       ep.configStoreLabel,
		ListenerErrors:    ep.listenerErrors,
		ListenerStatus:    listenerStatuses(ep.listeners, ep.server),
	}
	ep.mu.Unlock()

	return active
}

func (ep *Enproxy) ValidateConfigStruct(config Config) (Config, Warnings, ListenerPlan, error) {
	normalized, warnings, listeners, err := ep.validateConfigStruct(config)
	if err != nil {
		return Config{}, nil, ListenerPlan{}, err
	}
	plan, err := ep.listenerPlan(listeners)
	if err != nil {
		return Config{}, nil, ListenerPlan{}, err
	}
	return normalized, warnings, plan, nil
}

func (ep *Enproxy) validateConfigStruct(config Config) (Config, Warnings, []normalizedListenerSpec, error) {
	normalized, wl, warns, err := normalizeAndParseConfigWithFlagListeners(config, ep.normalizer, ep.flagListeners)
	if err != nil {
		return Config{}, nil, nil, err
	}

	builder, err := httpp.NewBuilder(ep.pmods...)
	if err != nil {
		return Config{}, nil, nil, err
	}
	desired, err := compileDesiredState(builder, ep, normalized, wl, warns)
	if err != nil {
		return Config{}, nil, nil, err
	}

	modules, _, err := reconcileModules(desired.Modules, map[string]runtimeModule{})
	if err != nil {
		return Config{}, nil, nil, err
	}
	defer func() {
		for _, module := range modules {
			_ = module.Close()
		}
	}()

	_, plans, err := planModules(desired.Modules, modules)
	if err != nil {
		return Config{}, nil, nil, err
	}

	muxTables, err := buildMuxRouteTables(desired, plans)
	if err != nil {
		return Config{}, nil, nil, err
	}

	domains := collectDomains(desired, plans)
	listeners, err := resolveListenerSpecs(normalized, domains)
	if err != nil {
		return Config{}, nil, nil, err
	}
	if _, err := listenerHandlers(listeners, muxTables, logger.Nil); err != nil {
		return Config{}, nil, nil, err
	}
	return normalized, warns, listeners, nil
}

func (ep *Enproxy) ApplyConfigFile(name string, data []byte) error {
	var config Config
	if err := marshal.UnmarshalDefault(name, data, marshal.Json, &config); err != nil {
		return kflags.NewUsageErrorf("Invalid configuration file '%s': %w", name, err)
	}
	return ep.ApplyConfigStruct(config)
}

func (ep *Enproxy) closeConfigStore() error {
	store := ep.configStore
	workspace := ep.configWorkspace
	ep.configBinding = nil
	ep.configStore = nil
	ep.configWorkspace = nil
	ep.configStoreLabel = ""

	var errs []error
	if store != nil {
		errs = append(errs, store.Close())
	}
	if workspace != nil {
		errs = append(errs, workspace.Close())
	}
	return errors.Join(errs...)
}

// ReadAndApplyConfig reads the configured store binding and applies it to the runtime.
func (ep *Enproxy) ReadAndApplyConfig() error {
	ep.applyMu.Lock()
	defer ep.applyMu.Unlock()

	ep.mu.Lock()
	binding := ep.configBinding
	ep.mu.Unlock()
	if binding == nil {
		return errConfigStoreUnavailable
	}
	var loaded Config
	err := binding.Unmarshal(&loaded)
	if err == nil {
		return ep.applyConfigStructLocked(loaded)
	}
	if os.IsNotExist(err) {
		return fmt.Errorf("configuration does not exist in the configured store")
	}
	return fmt.Errorf("failed to load configuration from the configured store: %w", err)
}

func (ep *Enproxy) ValidateAndWriteConfigStruct(config Config) (Config, Warnings, error) {
	normalized, warnings, _, err := ep.ValidateConfigStruct(config)
	if err != nil {
		return Config{}, nil, err
	}

	if err := ep.writeConfigStruct(normalized); err != nil {
		return Config{}, nil, err
	}
	return normalized, warnings, nil
}

func (ep *Enproxy) writeConfigStruct(config Config) error {
	ep.mu.Lock()
	binding := ep.configBinding
	ep.mu.Unlock()
	if binding == nil {
		return errConfigStoreUnavailable
	}
	config = stripLegacyListeners(config)
	if err := binding.Marshal(config); err != nil {
		return fmt.Errorf("failed to write configuration to the configured store: %w", err)
	}
	return nil
}

func (ep *Enproxy) ApplyConfigStruct(config Config) error {
	ep.applyMu.Lock()
	defer ep.applyMu.Unlock()
	return ep.applyConfigStructLocked(config)
}

func (ep *Enproxy) applyConfigStructLocked(config Config) error {
	normalized, wl, warns, err := normalizeAndParseConfigWithFlagListeners(config, ep.normalizer, ep.flagListeners)
	if err != nil {
		return err
	}

	builder, err := httpp.NewBuilder(ep.pmods...)
	if err != nil {
		return err
	}

	ep.mu.Lock()
	currentModules := ep.modules
	ep.mu.Unlock()

	desired, err := compileDesiredState(builder, ep, normalized, wl, warns)
	if err != nil {
		return err
	}

	modules, stale, err := reconcileModules(desired.Modules, currentModules)
	if err != nil {
		return err
	}
	cleanupModules := true
	defer func() {
		if cleanupModules {
			for id, module := range modules {
				if currentModules[id] == module {
					continue
				}
				_ = module.Close()
			}
		}
	}()

	orderedPlans, plans, err := planModules(desired.Modules, modules)
	if err != nil {
		return err
	}

	muxTables, err := buildMuxRouteTables(desired, plans)
	if err != nil {
		return err
	}

	domains := collectDomains(desired, plans)
	listeners, err := resolveListenerSpecs(normalized, domains)
	if err != nil {
		return err
	}

	ep.mu.Lock()
	server := ep.server
	ep.mu.Unlock()

	handlers, err := listenerHandlers(listeners, muxTables, ep.log)
	if err != nil {
		return err
	}
	listenerMods, err := listenerModifiers(listeners, handlers)
	if err != nil {
		return err
	}

	var listenerPlan *multiserver.Plan
	ep.mu.Lock()
	if server != nil {
		listenerPlan, err = server.Plan(listenerMods...)
	} else {
		_, err = multiserver.New().Plan(listenerMods...)
	}
	if err != nil {
		ep.mu.Unlock()
		return err
	}
	if err := ep.moduleMetrics.Apply(modules); err != nil {
		ep.mu.Unlock()
		return err
	}

	commitModulePlans(orderedPlans)
	desired.Warnings.Print(ep.log.Warnf)
	ep.modules = modules
	ep.domains = domains
	ep.listeners = listeners
	ep.listenerMods = listenerMods
	ep.activeConfig = normalized
	ep.activeWarnings = desired.Warnings
	ep.activeGeneration++
	ep.activeAppliedAt = time.Now()
	ep.listenerErrors = nil
	ep.mu.Unlock()

	cleanupModules = false
	if listenerPlan != nil {
		drains := multiserver.NewDrainWaitGroup(multiserver.OnDrain(func(event multiserver.DrainEvent) {
			if event.Err != nil {
				ep.log.Warnf("listener %q drain after %s completed with error: %v", event.Name, event.Operation, event.Err)
			}
		}))
		err := listenerPlan.Apply(multiserver.WithDrainWaitGroup(drains))
		ep.mu.Lock()
		if err != nil {
			ep.listenerErrors = listenerErrorsFromApplyError(err)
		} else {
			ep.listenerErrors = nil
		}
		ep.mu.Unlock()
		if err != nil {
			return err
		}
		if len(stale) > 0 {
			go func() {
				drains.Wait()
				closeRuntimeModules(ep.log, stale)
			}()
		}
		return nil
	}
	closeRuntimeModules(ep.log, stale)
	return nil
}

func (ep *Enproxy) Close() error {
	ep.applyMu.Lock()
	defer ep.applyMu.Unlock()

	ep.mu.Lock()
	modules := ep.modules
	ep.modules = map[string]runtimeModule{}
	server := ep.server
	serverDone := ep.serverDone
	ep.server = nil
	ep.serverDone = nil
	ep.listenerMods = nil
	configErr := ep.closeConfigStore()
	ep.mu.Unlock()

	var errs []error
	if server != nil {
		errs = append(errs, server.Close())
		if serverDone != nil {
			<-serverDone
		}
	}
	ep.moduleMetrics.Close()
	for _, module := range modules {
		errs = append(errs, module.Close())
	}
	errs = append(errs, configErr)
	return errors.Join(errs...)
}

func (ep *Enproxy) ListenerAddr(name string) (string, bool) {
	ep.mu.Lock()
	server := ep.server
	ep.mu.Unlock()
	if server == nil {
		return "", false
	}
	addr := server.Addr(name)
	return addr, addr != ""
}

func (ep *Enproxy) RunProxy() error {
	server := multiserver.New()
	done := make(chan struct{})

	ep.mu.Lock()
	listenerMods := ep.listenerMods
	ep.server = server
	ep.serverDone = done
	ep.mu.Unlock()
	defer func() {
		ep.mu.Lock()
		if ep.server == server {
			ep.server = nil
			ep.serverDone = nil
		}
		ep.mu.Unlock()
		close(done)
	}()

	err := server.Run(listenerMods...)
	if err != nil {
		ep.mu.Lock()
		ep.listenerErrors = listenerErrorsFromApplyError(err)
		ep.mu.Unlock()
	}

	return err
}

func (ep *Enproxy) Run() error {
	if ep.metrics != nil {
		if ep.gatherer == nil {
			return fmt.Errorf("metrics listener requires a prometheus gatherer")
		}
		go ep.RunMetrics()
	}
	return ep.RunProxy()
}
