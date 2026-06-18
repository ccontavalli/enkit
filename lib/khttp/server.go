package khttp

import (
	"context"
	"crypto/tls"
	"fmt"
	"github.com/ccontavalli/enkit/lib/goroutine"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp/kserver"
	"github.com/ccontavalli/enkit/lib/khttp/ktls"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/kirsle/configdir"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/net/http2"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

type FuncHandler func(w http.ResponseWriter, r *http.Request)

// RegisterFunc registers an HTTP handler for a path pattern.
type RegisterFunc func(pattern string, handler func(http.ResponseWriter, *http.Request))

type Flags struct {
	*ServerFlags
	*AutocertFlags

	HTTP *kserver.Flags
	TLS  *ktls.Flags
}

func DefaultFlags() *Flags {
	return &Flags{
		ServerFlags:   DefaultServerFlags(),
		AutocertFlags: DefaultAutocertFlags(),
		HTTP:          kserver.DefaultFlags(),
		TLS:           ktls.DefaultFlags(),
	}
}

func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	f.ServerFlags.Register(set, prefix)
	f.AutocertFlags.Register(set, prefix)

	f.HTTP.Register(set, prefix)
	f.TLS.Register(set, prefix)
	return f
}

func FromFlags(flags *Flags, doms ...string) ServerModifier {
	return func(opts *ServerBuilder) error {
		if err := ConfigFromFlags(flags, doms...)(&opts.ConfigBuilder); err != nil {
			return err
		}
		if flags.Cache == "" {
			opts.log("Let's encrypt autocert -- disabled, empty --cert-cache")
			return nil
		}
		domains := append(doms, strings.Split(flags.Domains, ",")...)
		opts.log("Let's encrypt autocert -- enabled, storing certificates in '%s'", flags.Cache)
		opts.log("Let's encrypt autocert -- allowing domains %q", domains)
		return nil
	}
}

func ConfigFromFlags(flags *Flags, doms ...string) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		if err := FromServerFlags(flags.ServerFlags)(opts); err != nil {
			return err
		}

		if err := WithServerOptions(kserver.FromFlags(flags.HTTP))(opts); err != nil {
			return err
		}

		if opts.HTTPS != nil && opts.HTTPS.Addr != "" {
			if err := FromAutocertFlags(flags.AutocertFlags, doms...)(opts); err != nil {
				return err
			}
			if err := WithTLSOptions(ktls.FromFlags(flags.TLS))(opts); err != nil {
				return err
			}
		}

		return nil
	}
}

type ServerFlags struct {
	HttpPort    int
	HttpAddress string

	HttpsPort    int
	HttpsAddress string
}

// EnvPort returns the port specified in the PORT env variable, or a default if not found.
//
// GCP, appengine, and a few other cloud or container environment default
// to reserving a port for the application and exporting it in the PORT environment
// variable. This function allows to use that port number as the default.
func EnvPort(ifnotfound int) int {
	iport := ifnotfound
	sport := os.Getenv("PORT")
	if sport != "" {
		pport, err := strconv.Atoi(sport)
		if err == nil && pport > 0 && pport <= 65535 {
			iport = pport
		}
	}

	return iport
}

var DefaultPort = EnvPort(9999)

var DefaultCache = configdir.LocalCache("enkit-certs")

// DefaultServerFlags returns a default flags object configured for http only.
//
// It also supplies other parameters so https can be enabled safely with
// a single flag (specifically, the cert default dir).
func DefaultServerFlags() *ServerFlags {
	return &ServerFlags{
		HttpPort: DefaultPort,
	}
}

func (f *ServerFlags) Register(set kflags.FlagSet, prefix string) *ServerFlags {
	set.IntVar(&f.HttpPort, prefix+"http-port", f.HttpPort, "Default port number to listen on for HTTP connections - only used if the address does not include a port.")
	set.StringVar(&f.HttpAddress, prefix+"http-address", f.HttpAddress, "Address to bind on to wait for HTTP connections. 0.0.0.0 is assumed if not specified.")

	set.IntVar(&f.HttpsPort, prefix+"https-port", f.HttpsPort, "Default port number to listen on for HTTP connections - only used if the address does not include a port.")
	set.StringVar(&f.HttpsAddress, prefix+"https-address", f.HttpsAddress, "Address to bind on to wait for HTTP connections. 0.0.0.0 is assumed if not specified.")

	return f
}

func addDefaultPort(address string, port int) (string, error) {
	var err error
	var shost, sport string

	if address != "" {
		shost, sport, err = SplitHostPort(address)
		if err != nil {
			return "", err
		}

		if sport != "" {
			return address, nil
		}
	}

	if port <= 0 || port > 65535 {
		return "", fmt.Errorf("invalid default port - %d", port)
	}
	return net.JoinHostPort(shost, strconv.Itoa(port)), nil
}

type ServerBuilder struct {
	ConfigBuilder

	log logger.Printer
	run func(logger.Printer, *http.Server) error
}

type Server struct {
	Config

	// Function to use to log output.
	log logger.Printer

	// Function used to start the http (or https) server.
	run func(logger.Printer, *http.Server) error
}

type ServerModifier func(opts *ServerBuilder) error

type ServerModifiers []ServerModifier

func (mods ServerModifiers) Apply(opts *ServerBuilder) error {
	for _, m := range mods {
		if err := m(opts); err != nil {
			return err
		}
	}
	return nil
}

func WithConfigModifiers(mods ...ConfigModifier) ServerModifier {
	return func(opts *ServerBuilder) error {
		return ConfigModifiers(mods).Apply(&opts.ConfigBuilder)
	}
}

func FromServerFlags(flags *ServerFlags) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		httpsAddr, httpAddr := "", ""
		var err error
		if flags.HttpAddress != "" || flags.HttpPort > 0 {
			httpAddr, err = addDefaultPort(flags.HttpAddress, flags.HttpPort)
			if err != nil {
				return kflags.NewUsageErrorf("invalid or no http address - check --http-address or --http-port - %w", err)
			}
		}
		if flags.HttpsAddress != "" || flags.HttpsPort > 0 {
			httpsAddr, err = addDefaultPort(flags.HttpsAddress, flags.HttpsPort)
			if err != nil {
				return kflags.NewUsageErrorf("invalid or no https address - check --https-address or --https-port - %w", err)
			}
		}
		if httpAddr == "" && httpsAddr == "" {
			return kflags.NewUsageErrorf("neither an http or https address were specified - use --http(s)-address or --http(s)-port")
		}

		if err := WithHTTPSAddr(httpsAddr)(opts); err != nil {
			return err
		}
		return WithHTTPAddr(httpAddr)(opts)
	}
}

type AutocertFlags struct {
	Cache   string
	Domains string
}

func DefaultAutocertFlags() *AutocertFlags {
	return &AutocertFlags{
		Cache: DefaultCache,
	}
}

func (f *AutocertFlags) Register(set kflags.FlagSet, prefix string) *AutocertFlags {
	set.StringVar(&f.Cache, prefix+"cert-cache", f.Cache, "Location where certificates are cached. "+
		"If empty, 'let's encrypt' SSL autocerts are disabled.")
	set.StringVar(&f.Domains, prefix+"cert-domains", f.Domains,
		"Comma separated list of domains that are mapped to the IP of this server "+
			"for which certificates should be automatically generated using 'let's encrypt'. "+
			"Generally, this flags ADDs domains on top of those that the code already knows about "+
			"from other flags or configuration files")
	return f
}

func FromAutocertFlags(flags *AutocertFlags, doms ...string) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		cacheDir := ""
		if flags.Cache != "" {
			if err := os.MkdirAll(flags.Cache, 0700); err != nil {
				return kflags.NewUsageErrorf("could not create dir selected with --cert-cache: %w", err)
			}
			cacheDir = flags.Cache
		} else {
			return nil
		}

		domains := append(doms, strings.Split(flags.Domains, ",")...)
		return WithAutocert(cacheDir, domains...)(opts)
	}
}

func WithHandler(handler http.Handler) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		if handler == nil {
			return fmt.Errorf("nil handler")
		}
		opts.Handler = handler
		return nil
	}
}

func WithHTTPWrapper(wrapper func(http.Handler) http.Handler) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		if wrapper == nil {
			return fmt.Errorf("nil http wrapper")
		}
		opts.HTTPWrappers = append(opts.HTTPWrappers, wrapper)
		return nil
	}
}

func WithAutocert(cachedir string, domains ...string) ConfigModifier {
	certManager := autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(domains...),
		Cache:      autocert.DirCache(cachedir),
	}

	return func(opts *ConfigBuilder) error {
		if err := WithHTTPWrapper(certManager.HTTPHandler)(opts); err != nil {
			return err
		}
		return WithTLSOptions(ktls.WithGetCertificate(certManager.GetCertificate))(opts)
	}
}

func WithTLSOptions(mods ...ktls.Modifier) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		server := ensureHTTPSServer(opts)
		config := server.TLSConfig
		if config == nil {
			config = &tls.Config{}
		} else {
			config = config.Clone()
		}
		server.TLSConfig = config

		return ktls.Modifiers(mods).Apply(config)
	}
}

func WithHTTPServerOptions(mods ...kserver.Modifier) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		return kserver.Modifiers(mods).Apply(ensureHTTPServer(opts))
	}
}

func WithHTTPSServerOptions(mods ...kserver.Modifier) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		return kserver.Modifiers(mods).Apply(ensureHTTPSServer(opts))
	}
}

func WithServerOptions(mods ...kserver.Modifier) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		if opts.HTTP != nil {
			if err := kserver.Modifiers(mods).Apply(opts.HTTP); err != nil {
				return err
			}
		}
		if opts.HTTPS != nil {
			if err := kserver.Modifiers(mods).Apply(opts.HTTPS); err != nil {
				return err
			}
		}
		return nil
	}
}

func WithHTTP2ServerOptions(mods ...kserver.Modifier2) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		if opts.HTTP2 == nil {
			opts.HTTP2 = &http2.Server{}
		}

		return kserver.Modifiers2(mods).Apply(opts.HTTP2)
	}
}

func WithHTTPAddr(addr string) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		ensureHTTPServer(opts).Addr = addr
		return nil
	}
}

func WithHTTPSAddr(addr string) ConfigModifier {
	return func(opts *ConfigBuilder) error {
		if addr == "" {
			opts.HTTPS = nil
			return nil
		}
		server := ensureHTTPSServer(opts)
		server.Addr = addr
		if server.TLSConfig == nil {
			server.TLSConfig = &tls.Config{}
		}
		return nil
	}
}

func WithLogger(log logger.Printer) ServerModifier {
	return func(opts *ServerBuilder) error {
		opts.log = log
		return nil
	}
}

func WithWaiter(wg *sync.WaitGroup, httpa, httpsa **net.TCPAddr) ServerModifier {
	defer wg.Done()

	return func(opts *ServerBuilder) error {
		if opts.run != nil {
			return fmt.Errorf("WithWaiter is overriding the final runner - incorrect API usage")
		}

		opts.run = func(log logger.Printer, s *http.Server) error {
			if s.Addr == "" {
				wg.Done()
				return nil
			}

			ln, err := net.Listen("tcp", s.Addr)
			if err != nil {
				wg.Done()
				return err
			}
			defer ln.Close()

			if s.TLSConfig != nil {
				if httpsa != nil {
					*httpsa = ln.Addr().(*net.TCPAddr)
				}
				wg.Done()

				log("Listening on HTTPs address %s - configured for %s", ln.Addr(), s.Addr)
				return s.ServeTLS(ln, "", "")
			}

			if httpa != nil {
				*httpa = ln.Addr().(*net.TCPAddr)
			}
			wg.Done()

			log("Listening on HTTP address %s - configured for %s", ln.Addr(), s.Addr)
			return s.Serve(ln)
		}

		return nil
	}
}

// WithH2C wraps the cleartext HTTP handler with h2c support.
//
// Config modifiers are order-dependent: call WithHTTP2ServerOptions before
// WithH2C if the h2c wrapper should use custom HTTP/2 server options.
func WithH2C() ConfigModifier {
	return func(opts *ConfigBuilder) error {
		h2server := cloneHTTP2Server(opts.HTTP2)
		return WithHTTPWrapper(func(handler http.Handler) http.Handler {
			return WrapH2C(handler, h2server)
		})(opts)
	}
}

func isNonH2CUpgradeRequest(r *http.Request) bool {
	if r == nil || !headerValuesContainToken(r.Header.Values("Connection"), "upgrade") {
		return false
	}
	return len(r.Header.Values("Upgrade")) > 0 && !headerValuesContainToken(r.Header.Values("Upgrade"), "h2c")
}

func headerValuesContainToken(values []string, token string) bool {
	for _, value := range values {
		if headerContainsToken(value, token) {
			return true
		}
	}
	return false
}

func headerContainsToken(value, token string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

func New(mods ...ServerModifier) (*Server, error) {
	builder := &ServerBuilder{
		ConfigBuilder: defaultConfigBuilder(),
		log:           logger.Nil.Infof,
	}

	if err := ServerModifiers(mods).Apply(builder); err != nil {
		return nil, err
	}

	config, err := builder.ConfigBuilder.finalize()
	if err != nil {
		return nil, err
	}

	return &Server{
		Config: *config,
		log:    builder.log,
		run:    builder.run,
	}, nil
}

func (opts *Server) Run() error {
	if opts.HTTPS != nil {
		defer opts.HTTPS.Close()
	}
	if opts.HTTP != nil {
		defer opts.HTTP.Close()
	}

	runner := opts.run
	if runner == nil {
		runner = ListenAndServe
	}
	var runs []func() error
	if opts.HTTPS != nil {
		runs = append(runs, func() error {
			return runner(opts.log, opts.HTTPS)
		})
	}
	if opts.HTTP != nil {
		runs = append(runs, func() error {
			return runner(opts.log, opts.HTTP)
		})
	}

	return goroutine.WaitFirstError(runs...)
}

func (opts *Server) Shutdown(ctx context.Context) error {
	var shutdowns []func() error
	if opts.HTTP != nil {
		shutdowns = append(shutdowns, func() error {
			return opts.HTTP.Shutdown(ctx)
		})
	}
	if opts.HTTPS != nil {
		shutdowns = append(shutdowns, func() error {
			return opts.HTTPS.Shutdown(ctx)
		})
	}
	return goroutine.WaitAll(shutdowns...)
}

func Run(mods ...ServerModifier) error {
	server, err := New(mods...)
	if err != nil {
		return err
	}

	return server.Run()
}

// ListenAndServe invokes the correct ListenAndServe on the passed http.Server.
//
// It invokes ListenAndServeTLS if the server has a TLSConfig assigned while
// it invokes ListenAndServe if there is no TLSConfig.
//
// Rather than listen on the default http port, if no address is specified
// no server is started.
//
// This function is a commodity wrapper convenient when starting servers
// from flags or configuration files, where a lack of address means nothing
// to start, and where the server type is determined by its configuration.
func ListenAndServe(log logger.Printer, s *http.Server) error {
	if s.Addr == "" {
		return nil
	}

	if s.TLSConfig != nil {
		log("Listening on HTTPs address %s", s.Addr)
		return s.ListenAndServeTLS("", "")
	}

	log("Listening on HTTP address %s", s.Addr)
	return s.ListenAndServe()
}
