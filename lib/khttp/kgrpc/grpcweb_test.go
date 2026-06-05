package kgrpc

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccontavalli/enkit/lib/khttp/kgrpc/testdata/proto"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
)

func TestGRPCWebCORSDeniedByDefault(t *testing.T) {
	handler := newCORSHandler(t)

	response := grpcWebPreflight(handler, "https://evil.example.com")
	assert.Empty(t, response.Header().Get("Access-Control-Allow-Origin"))
	assert.Empty(t, response.Header().Get("Access-Control-Allow-Methods"))
}

func TestGRPCWebCORSAllowedOrigin(t *testing.T) {
	handler := newCORSHandler(t, WithAllowedOrigins("https://ui.example.com"))

	response := grpcWebPreflight(handler, "https://ui.example.com")
	assert.Equal(t, "https://ui.example.com", response.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "POST", response.Header().Get("Access-Control-Allow-Methods"))
}

func TestGRPCWebCORSAllowedOriginNormalizesDefaultPort(t *testing.T) {
	handler := newCORSHandler(t, WithAllowedOriginURL("https://ui.example.com:443/control/"))

	response := grpcWebPreflight(handler, "https://ui.example.com")
	assert.Equal(t, "https://ui.example.com", response.Header().Get("Access-Control-Allow-Origin"))
}

func TestGRPCWebCORSAllowedOriginRejectsOtherOrigins(t *testing.T) {
	handler := newCORSHandler(t, WithAllowedOrigins("https://ui.example.com"))

	response := grpcWebPreflight(handler, "https://evil.example.com")
	assert.Empty(t, response.Header().Get("Access-Control-Allow-Origin"))
}

func TestGRPCWebFlagsConfigureAllowedOrigins(t *testing.T) {
	flags := &GRPCWebFlags{AllowedOrigins: []string{"https://ui.example.com"}}
	handler := newCORSHandler(t, WithGRPCWebFlags(flags))

	response := grpcWebPreflight(handler, "https://ui.example.com")
	assert.Equal(t, "https://ui.example.com", response.Header().Get("Access-Control-Allow-Origin"))
}

func TestGRPCWebUnsafeAllowAllOrigins(t *testing.T) {
	handler := newCORSHandler(t, WithUnsafeAllowAllOrigins())

	response := grpcWebPreflight(handler, "https://evil.example.com")
	assert.Equal(t, "https://evil.example.com", response.Header().Get("Access-Control-Allow-Origin"))
}

func TestIsGRPCWebRequest(t *testing.T) {
	post := httptest.NewRequest(http.MethodPost, "/service/method", nil)
	post.Header.Set("Content-Type", "application/grpc-web+proto")
	assert.True(t, IsGRPCWebRequest(post))

	preflight := httptest.NewRequest(http.MethodOptions, "/service/method", nil)
	preflight.Header.Set("Access-Control-Request-Headers", "content-type, x-grpc-web")
	assert.True(t, IsGRPCWebRequest(preflight))

	websocket := httptest.NewRequest(http.MethodGet, "/service/method", nil)
	websocket.Header.Set("Upgrade", "websocket")
	websocket.Header.Set("Sec-Websocket-Protocol", "grpc-websockets")
	assert.True(t, IsGRPCWebRequest(websocket))

	plain := httptest.NewRequest(http.MethodGet, "/service/method", nil)
	assert.False(t, IsGRPCWebRequest(plain))
}

func newCORSHandler(t *testing.T, mods ...GRPCWebModifier) http.Handler {
	t.Helper()

	grpcs := grpc.NewServer()
	proto.RegisterFortuneServer(grpcs, &FortuneServer{})
	handler, err := GRPCHandlerWithGRPCWeb(http.NotFoundHandler(), grpcs, mods...)
	if !assert.NoError(t, err) {
		return http.NotFoundHandler()
	}
	return handler
}

func grpcWebPreflight(handler http.Handler, origin string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodOptions, "/server.proto.Fortune/Ask", nil)
	request.Header.Set("Origin", origin)
	request.Header.Set("Access-Control-Request-Method", "POST")
	request.Header.Set("Access-Control-Request-Headers", "content-type, x-grpc-web")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}
