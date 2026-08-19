package nasshp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/ccontavalli/enkit/lib/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFailedUpgradeDoesNotPanic(t *testing.T) {
	proxy, err := New(srand.Default, nil,
		WithSymmetricOptions(token.WithGeneratedSymmetricKey(0)),
		WithOriginChecker(func(*http.Request) bool { return true }),
	)
	require.NoError(t, err)
	sid, err := proxy.encoder.Encode([]byte("127.0.0.1:22"))
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/connect?sid="+url.QueryEscape(string(sid))+"&ack=0&pos=0", nil)
	recorder := httptest.NewRecorder()
	assert.NotPanics(t, func() { proxy.ServeConnect(recorder, req) })
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}
