package khttp

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

type Config struct {
	HTTP  *http.Server
	HTTPS *http.Server
	HTTP2 *http2.Server
}

type ConfigBuilder struct {
	Config

	Handler      http.Handler
	HTTPWrappers []func(http.Handler) http.Handler
}

type ConfigModifier func(opts *ConfigBuilder) error

type ConfigModifiers []ConfigModifier

func (mods ConfigModifiers) Apply(opts *ConfigBuilder) error {
	for _, m := range mods {
		if err := m(opts); err != nil {
			return err
		}
	}
	return nil
}

func NewConfig(mods ...ConfigModifier) (*Config, error) {
	builder := defaultConfigBuilder()
	if err := ConfigModifiers(mods).Apply(&builder); err != nil {
		return nil, err
	}
	return builder.finalize()
}

func defaultConfigBuilder() ConfigBuilder {
	return ConfigBuilder{
		Config: Config{
			HTTP: &http.Server{
				Addr: fmt.Sprintf(":%d", DefaultPort),
			},
		},
		Handler: http.NotFoundHandler(),
	}
}

func ConfigFromServer(s *Server) (*Config, error) {
	if s == nil {
		return nil, fmt.Errorf("nil server")
	}
	if s.run != nil {
		return nil, errors.New("servers using custom runners are not supported")
	}

	config := s.Config.Clone()
	return config, nil
}

func (c *Config) Clone() *Config {
	if c == nil {
		return nil
	}
	clone := &Config{
		HTTP:  cloneHTTPServer(c.HTTP),
		HTTPS: cloneHTTPServer(c.HTTPS),
		HTTP2: cloneHTTP2Server(c.HTTP2),
	}
	return clone
}

func (b *ConfigBuilder) finalize() (*Config, error) {
	config := b.Config.Clone()
	if config.HTTP2 != nil {
		if config.HTTPS == nil {
			config.HTTPS = &http.Server{}
		}
		if config.HTTPS.TLSConfig == nil {
			config.HTTPS.TLSConfig = &tls.Config{}
		}
	}

	base := b.Handler
	if config.HTTPS != nil {
		config.HTTPS.Handler = base
	}

	if config.HTTP != nil {
		httpHandler := base
		for _, wrapper := range b.HTTPWrappers {
			httpHandler = wrapper(httpHandler)
		}
		config.HTTP.Handler = httpHandler
	}

	if config.HTTP2 != nil {
		if err := http2.ConfigureServer(config.HTTPS, config.HTTP2); err != nil {
			return nil, err
		}
	}
	return config, nil
}

func ensureHTTPServer(opts *ConfigBuilder) *http.Server {
	if opts.HTTP == nil {
		opts.HTTP = &http.Server{}
	}
	return opts.HTTP
}

func ensureHTTPSServer(opts *ConfigBuilder) *http.Server {
	if opts.HTTPS == nil {
		opts.HTTPS = &http.Server{}
	}
	return opts.HTTPS
}

// WrapH2C wraps a handler so cleartext HTTP/2 is supported without hijacking
// non-h2c upgrade requests such as websocket handshakes.
func WrapH2C(handler http.Handler, h2server *http2.Server) http.Handler {
	if h2server == nil {
		h2server = &http2.Server{}
	}

	h2handler := h2c.NewHandler(handler, h2server)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isNonH2CUpgradeRequest(r) {
			handler.ServeHTTP(w, r)
			return
		}
		h2handler.ServeHTTP(w, r)
	})
}

func cloneHTTPServer(src *http.Server) *http.Server {
	if src == nil {
		return nil
	}
	clone := *src
	if src.TLSConfig != nil {
		clone.TLSConfig = src.TLSConfig.Clone()
	}
	if src.TLSNextProto != nil {
		clone.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){}
		for key, value := range src.TLSNextProto {
			clone.TLSNextProto[key] = value
		}
	}
	return &clone
}

func cloneHTTP2Server(src *http2.Server) *http2.Server {
	if src == nil {
		return nil
	}
	clone := *src
	return &clone
}
