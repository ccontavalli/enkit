package khttp

import (
	"flag"
	"fmt"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/stretchr/testify/assert"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestEnvPort(t *testing.T) {
	// Ensure the test is not picking up a PORT parameter from our CI/CD.
	os.Unsetenv("PORT")

	// No port, simple default.
	assert.Equal(t, 12345, EnvPort(12345))
	// Manually set default is returned as is even if not a valid port.
	assert.Equal(t, 1234567, EnvPort(1234567))

	// Empty port number is ignored.
	assert.NoError(t, os.Setenv("PORT", ""))
	assert.Equal(t, 12345, EnvPort(12345))

	// Invalid port number is ignored.
	assert.NoError(t, os.Setenv("PORT", "not-a-number"))
	assert.Equal(t, 12345, EnvPort(12345))
	assert.NoError(t, os.Setenv("PORT", "123456789"))
	assert.Equal(t, 12345, EnvPort(12345))
	assert.NoError(t, os.Setenv("PORT", "0"))
	assert.Equal(t, 12345, EnvPort(12345))
	assert.NoError(t, os.Setenv("PORT", "-1"))
	assert.Equal(t, 12345, EnvPort(12345))

	// Valid port number is used.
	assert.NoError(t, os.Setenv("PORT", "5421"))
	assert.Equal(t, 5421, EnvPort(12345))
}

func TestAddDefaultPort(t *testing.T) {
	address, err := addDefaultPort("", 0)
	assert.Error(t, err)

	address, err = addDefaultPort("", 65536)
	assert.Error(t, err)

	address, err = addDefaultPort("", 80)
	assert.NoError(t, err)
	assert.Equal(t, ":80", address)

	address, err = addDefaultPort("127.0.0.1", 80)
	assert.NoError(t, err)
	assert.Equal(t, "127.0.0.1:80", address)

	address, err = addDefaultPort("[::1]", 80)
	assert.NoError(t, err)
	assert.Equal(t, "[::1]:80", address)

	address, err = addDefaultPort("127.0.0.1:1234", 80)
	assert.NoError(t, err)
	assert.Equal(t, "127.0.0.1:1234", address)

	address, err = addDefaultPort("[::1]:1234", 80)
	assert.NoError(t, err)
	assert.Equal(t, "[::1]:1234", address)
}

func GetAllFlags(fs *flag.FlagSet) []string {
	flags := []string{}
	fs.VisitAll(func(fl *flag.Flag) {
		flags = append(flags, fl.Name)
	})
	return flags
}

func TestFlags(t *testing.T) {
	flags := DefaultFlags()

	// Make sure register panics if some flags are duplicate.
	set := &kflags.GoFlagSet{FlagSet: flag.NewFlagSet("test", flag.PanicOnError)}
	flags.Register(set, "test-prefix-")

	// Verify all registered flags have been prefixed correctly.
	found := GetAllFlags(set.FlagSet)
	for _, fl := range found {
		assert.Regexp(t, `^test-prefix-[^-]`, fl)
	}
}

func TestNewConfigDefaultsToPlainHTTPOnly(t *testing.T) {
	cfg, err := NewConfig()
	assert.NoError(t, err)
	assert.NotNil(t, cfg.HTTP)
	assert.Equal(t, fmt.Sprintf(":%d", DefaultPort), cfg.HTTP.Addr)
	assert.Nil(t, cfg.HTTP.TLSConfig)
	assert.Nil(t, cfg.HTTPS)
}

func TestConfigFromFlagsDoesNotEnableTLSWithoutHTTPS(t *testing.T) {
	cfg, err := NewConfig(ConfigFromFlags(DefaultFlags()))
	assert.NoError(t, err)
	assert.NotNil(t, cfg.HTTP)
	assert.Nil(t, cfg.HTTP.TLSConfig)
	assert.Nil(t, cfg.HTTPS)
}

func TestNewServerDefaultsToPlainHTTPOnly(t *testing.T) {
	server, err := New(WithConfigModifiers(WithHTTPAddr("127.0.0.1:0")))
	assert.NoError(t, err)
	assert.NotNil(t, server.HTTP)
	assert.Equal(t, "127.0.0.1:0", server.HTTP.Addr)
	assert.Nil(t, server.HTTP.TLSConfig)
	assert.Nil(t, server.HTTPS)
}

func TestWithHTTPSAddrEnablesTLS(t *testing.T) {
	cfg, err := NewConfig(WithHTTPSAddr(":0"))
	assert.NoError(t, err)
	assert.NotNil(t, cfg.HTTPS)
	assert.Equal(t, ":0", cfg.HTTPS.Addr)
	assert.NotNil(t, cfg.HTTPS.TLSConfig)
}

func TestWithHTTPWrapper(t *testing.T) {
	cfg, err := NewConfig(
		WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("base"))
		})),
		WithHTTPSAddr(":0"),
		WithHTTPWrapper(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("wrapped-"))
				next.ServeHTTP(w, r)
			})
		}),
	)
	assert.NoError(t, err)

	rec := httptest.NewRecorder()
	cfg.HTTP.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, "wrapped-base", rec.Body.String())

	rec = httptest.NewRecorder()
	cfg.HTTPS.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, "base", rec.Body.String())
}

func TestIsNonH2CUpgradeRequest(t *testing.T) {
	tests := []struct {
		name    string
		headers http.Header
		want    bool
	}{
		{
			name: "plain websocket upgrade",
			headers: http.Header{
				"Connection": []string{"Upgrade"},
				"Upgrade":    []string{"websocket"},
			},
			want: true,
		},
		{
			name: "single h2c upgrade",
			headers: http.Header{
				"Connection": []string{"Upgrade"},
				"Upgrade":    []string{"h2c"},
			},
			want: false,
		},
		{
			name: "token list containing h2c",
			headers: http.Header{
				"Connection": []string{"Upgrade"},
				"Upgrade":    []string{"websocket, h2c"},
			},
			want: false,
		},
		{
			name: "repeated headers containing h2c",
			headers: http.Header{
				"Connection": []string{"keep-alive", "Upgrade"},
				"Upgrade":    []string{"websocket", "h2c"},
			},
			want: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := &http.Request{Header: test.headers}
			assert.Equal(t, test.want, isNonH2CUpgradeRequest(req))
		})
	}
}
