package kgrpc

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/improbable-eng/grpc-web/go/grpcweb"
	"google.golang.org/grpc"
)

// GRPCWebFlags defines the common flags used to configure browser cross-origin
// access to gRPC-Web endpoints.
type GRPCWebFlags struct {
	AllowedOrigins        []string
	UnsafeAllowAllOrigins bool
}

func DefaultGRPCWebFlags() *GRPCWebFlags {
	return &GRPCWebFlags{}
}

// Register registers the common grpc-web CORS flags.
func (f *GRPCWebFlags) Register(set kflags.FlagSet, prefix string) *GRPCWebFlags {
	set.StringArrayVar(
		&f.AllowedOrigins,
		prefix+"grpc-web-allowed-origin",
		f.AllowedOrigins,
		"Allowed browser Origin for cross-origin gRPC-Web requests. Repeat for multiple origins. Same-origin UI requests do not need this.",
	)
	set.BoolVar(
		&f.UnsafeAllowAllOrigins,
		prefix+"grpc-web-unsafe-allow-all-origins",
		f.UnsafeAllowAllOrigins,
		"Allow any browser Origin for gRPC-Web. Unsafe with cookie authentication; use only for local development.",
	)
	return f
}

// GRPCWebOptions controls the grpc-web compatibility wrapper.
//
// By default, cross-origin browser requests are denied. Same-origin browser
// requests do not need CORS and continue to work without configuring allowed
// origins.
type GRPCWebOptions struct {
	AllowedOrigins        []string
	UnsafeAllowAllOrigins bool
	Websockets            bool
	AllowNonRootResource  bool
}

// GRPCWebModifier changes GRPCWebOptions.
type GRPCWebModifier func(*GRPCWebOptions) error

// GRPCWebModifiers applies a sequence of GRPCWebModifier values.
type GRPCWebModifiers []GRPCWebModifier

func (mods GRPCWebModifiers) Apply(opts *GRPCWebOptions) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

func defaultGRPCWebOptions() *GRPCWebOptions {
	return &GRPCWebOptions{
		Websockets:           true,
		AllowNonRootResource: true,
	}
}

// WithGRPCWebFlags applies grpc-web options from flags.
func WithGRPCWebFlags(flags *GRPCWebFlags) GRPCWebModifier {
	return func(opts *GRPCWebOptions) error {
		opts.UnsafeAllowAllOrigins = flags.UnsafeAllowAllOrigins
		return WithAllowedOrigins(flags.AllowedOrigins...)(opts)
	}
}

// WithAllowedOrigins allows the provided browser origins to use cross-origin
// grpc-web. Same-origin browser calls do not need to be listed here.
func WithAllowedOrigins(origins ...string) GRPCWebModifier {
	return func(opts *GRPCWebOptions) error {
		for _, origin := range origins {
			normalized, err := normalizeOrigin(origin)
			if err != nil {
				return err
			}
			opts.AllowedOrigins = append(opts.AllowedOrigins, normalized)
		}
		return nil
	}
}

// WithAllowedOriginURL allows the origin of rawURL. Paths, queries and
// fragments do not participate in the browser Origin value and are ignored.
func WithAllowedOriginURL(rawURL string) GRPCWebModifier {
	return WithAllowedOrigins(rawURL)
}

// WithUnsafeAllowAllOrigins allows any browser origin. This is unsafe with
// cookie authentication and should only be used for local development.
func WithUnsafeAllowAllOrigins() GRPCWebModifier {
	return func(opts *GRPCWebOptions) error {
		opts.UnsafeAllowAllOrigins = true
		return nil
	}
}

// WithGRPCWebsockets enables or disables grpc-web over websockets.
func WithGRPCWebsockets(enabled bool) GRPCWebModifier {
	return func(opts *GRPCWebOptions) error {
		opts.Websockets = enabled
		return nil
	}
}

// WithAllowNonRootGRPCWebResource controls whether grpc-web endpoints can be
// mounted below a non-root HTTP path.
func WithAllowNonRootGRPCWebResource(enabled bool) GRPCWebModifier {
	return func(opts *GRPCWebOptions) error {
		opts.AllowNonRootResource = enabled
		return nil
	}
}

func newGRPCWebOptions(mods ...GRPCWebModifier) (*GRPCWebOptions, error) {
	opts := defaultGRPCWebOptions()
	if err := GRPCWebModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	return opts, nil
}

func (opts *GRPCWebOptions) grpcwebOptions() []grpcweb.Option {
	var gwopts []grpcweb.Option
	if opts.AllowNonRootResource {
		gwopts = append(gwopts, grpcweb.WithAllowNonRootResource(true))
	}
	if opts.Websockets {
		gwopts = append(gwopts, grpcweb.WithWebsockets(true))
	}

	originFunc := opts.originFunc()
	if originFunc != nil {
		gwopts = append(gwopts, grpcweb.WithOriginFunc(originFunc))
	}
	websocketOriginFunc := opts.websocketOriginFunc(originFunc)
	if websocketOriginFunc != nil {
		gwopts = append(gwopts, grpcweb.WithWebsocketOriginFunc(websocketOriginFunc))
	}
	return gwopts
}

func (opts *GRPCWebOptions) originFunc() func(string) bool {
	if opts.UnsafeAllowAllOrigins {
		return func(string) bool { return true }
	}
	if len(opts.AllowedOrigins) == 0 {
		return nil
	}

	allowed := make(map[string]struct{}, len(opts.AllowedOrigins))
	for _, origin := range opts.AllowedOrigins {
		allowed[origin] = struct{}{}
	}
	return func(origin string) bool {
		normalized, err := normalizeOrigin(origin)
		if err != nil {
			return false
		}
		_, ok := allowed[normalized]
		return ok
	}
}

func (opts *GRPCWebOptions) websocketOriginFunc(originFunc func(string) bool) func(*http.Request) bool {
	if !opts.Websockets || originFunc == nil {
		return nil
	}
	return func(req *http.Request) bool {
		origin := req.Header.Get("Origin")
		if origin == "" {
			return false
		}
		if isSameHostOrigin(origin, req.Host) {
			return true
		}
		return originFunc(origin)
	}
}

// GRPCWebHandler returns an http.Handler that serves gRPC-Web requests for grpcs.
func GRPCWebHandler(grpcs *grpc.Server, mods ...GRPCWebModifier) (http.Handler, error) {
	opts, err := newGRPCWebOptions(mods...)
	if err != nil {
		return nil, err
	}
	return grpcweb.WrapServer(grpcs, opts.grpcwebOptions()...), nil
}

// IsGRPCWebRequest reports whether req should be handled by a gRPC-Web wrapper.
func IsGRPCWebRequest(req *http.Request) bool {
	return isGRPCWebPost(req) || isGRPCWebPreflight(req) || isGRPCWebSocket(req)
}

func isGRPCWebPost(req *http.Request) bool {
	return req.Method == http.MethodPost && strings.HasPrefix(strings.ToLower(req.Header.Get("content-type")), "application/grpc-web")
}

func isGRPCWebPreflight(req *http.Request) bool {
	return req.Method == http.MethodOptions && strings.Contains(strings.ToLower(req.Header.Get("Access-Control-Request-Headers")), "x-grpc-web")
}

func isGRPCWebSocket(req *http.Request) bool {
	return strings.EqualFold(req.Header.Get("Upgrade"), "websocket") && strings.EqualFold(req.Header.Get("Sec-Websocket-Protocol"), "grpc-websockets")
}

func normalizeOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty grpc-web allowed origin")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid grpc-web allowed origin %q: %w", raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("invalid grpc-web allowed origin %q: scheme must be http or https", raw)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("invalid grpc-web allowed origin %q: host is required", raw)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("invalid grpc-web allowed origin %q: userinfo is not allowed", raw)
	}
	return strings.ToLower(parsed.Scheme) + "://" + canonicalOriginHost(parsed), nil
}

func canonicalOriginHost(parsed *url.URL) string {
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if port == "" || (parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443") {
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host + ":" + port
}

func isSameHostOrigin(origin string, host string) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, host)
}
