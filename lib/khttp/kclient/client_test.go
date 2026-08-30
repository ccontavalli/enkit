package kclient

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/retry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type observedBody struct {
	io.Reader
	closed atomic.Bool
}

func (b *observedBody) Close() error {
	b.closed.Store(true)
	return nil
}

func response(status int, body io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{},
		Body:       body,
	}
}

func retryModifiers(attempts int) []retry.Modifier {
	return []retry.Modifier{
		retry.WithAttempts(attempts),
		retry.WithWait(0),
		retry.WithFuzzy(0),
	}
}

func TestNewFromFlagsConfiguresTransportAndTimeout(t *testing.T) {
	flags := DefaultFlags()
	flags.Timeout = 2 * time.Second
	flags.HTTP.ResponseHeaderTimeout = 3 * time.Second
	flags.HTTP.MaxIdleConns = 17
	flags.HTTP.MaxIdleConnsPerHost = 7
	flags.HTTP.MaxConnsPerHost = 11
	flags.HTTP.DialTimeout = 4 * time.Second
	flags.HTTP.DialKeepAlive = 5 * time.Second

	client, err := New(FromFlags(flags))

	require.NoError(t, err)
	assert.Equal(t, 2*time.Second, client.Timeout)
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Equal(t, 3*time.Second, transport.ResponseHeaderTimeout)
	assert.Equal(t, 17, transport.MaxIdleConns)
	assert.Equal(t, 7, transport.MaxIdleConnsPerHost)
	assert.Equal(t, 11, transport.MaxConnsPerHost)
	assert.NotNil(t, transport.DialContext)
	assert.NotNil(t, transport.Proxy)
}

func TestFromFlagsConfiguresTLSRootCA(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	certificate, err := x509.ParseCertificate(server.Certificate().Raw)
	require.NoError(t, err)
	flags := DefaultFlags()
	flags.TLS.RootCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw})

	client, err := New(FromFlags(flags))
	require.NoError(t, err)
	resp, err := client.Get(server.URL)

	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
}

func TestWithTimeoutLimitsRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	client, err := New(WithTimeout(10 * time.Millisecond))
	require.NoError(t, err)

	_, err = client.Get(server.URL)

	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRetryTransportRetriesStatusAndClosesPreviousResponse(t *testing.T) {
	firstBody := &observedBody{Reader: strings.NewReader("retry")}
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			return response(http.StatusServiceUnavailable, firstBody), nil
		}
		return response(http.StatusOK, http.NoBody), nil
	})
	client, err := New(
		WithTransport(transport),
		WithRetryOptions(retryModifiers(2)...),
	)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodGet, "http://example.test/item", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)

	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int32(2), attempts.Load())
	assert.True(t, firstBody.closed.Load())
}

func TestRetryTransportRetriesTransportErrors(t *testing.T) {
	temporary := errors.New("temporary network failure")
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			return nil, temporary
		}
		return response(http.StatusOK, http.NoBody), nil
	})
	client, err := New(WithTransport(transport), WithRetryOptions(retryModifiers(2)...))
	require.NoError(t, err)

	resp, err := client.Get("http://example.test/item")

	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, int32(2), attempts.Load())
}

func TestRetryTransportReplaysRequestBody(t *testing.T) {
	var bodies []string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
			return response(http.StatusServiceUnavailable, http.NoBody), nil
		}
		return response(http.StatusOK, http.NoBody), nil
	})
	client, err := New(WithTransport(transport), WithRetryOptions(retryModifiers(2)...))
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPut, "http://example.test/item", strings.NewReader("payload"))
	require.NoError(t, err)
	require.NotNil(t, req.GetBody)

	resp, err := client.Do(req)

	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, []string{"payload", "payload"}, bodies)
}

func TestRetryTransportDoesNotRetryStreamingRequestBody(t *testing.T) {
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return response(http.StatusServiceUnavailable, http.NoBody), nil
	})
	client, err := New(WithTransport(transport), WithRetryOptions(retryModifiers(3)...))
	require.NoError(t, err)
	req, err := http.NewRequest(
		http.MethodPut,
		"http://example.test/item",
		io.NopCloser(strings.NewReader("stream")),
	)
	require.NoError(t, err)
	require.Nil(t, req.GetBody)

	resp, err := client.Do(req)

	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, int32(1), attempts.Load())
}

func TestRetryTransportDoesNotRetryNonIdempotentMethod(t *testing.T) {
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return response(http.StatusServiceUnavailable, http.NoBody), nil
	})
	client, err := New(WithTransport(transport), WithRetryOptions(retryModifiers(3)...))
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, "http://example.test/item", strings.NewReader("replayable"))
	require.NoError(t, err)
	require.NotNil(t, req.GetBody)

	resp, err := client.Do(req)

	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, int32(1), attempts.Load())
}

func TestRetryTransportAcceptsCustomPolicy(t *testing.T) {
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			return response(http.StatusTeapot, http.NoBody), nil
		}
		return response(http.StatusOK, http.NoBody), nil
	})
	policy := func(_ *http.Request, response *http.Response, _ error) bool {
		return response != nil && response.StatusCode == http.StatusTeapot
	}
	client, err := New(
		WithTransport(transport),
		WithRetryPolicy(policy, retryModifiers(2)...),
	)
	require.NoError(t, err)

	resp, err := client.Get("http://example.test/item")

	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int32(2), attempts.Load())
}

func TestRetryTransportReturnsFinalHTTPResponse(t *testing.T) {
	firstBody := &observedBody{Reader: strings.NewReader("first")}
	lastBody := &observedBody{Reader: strings.NewReader("last")}
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			return response(http.StatusServiceUnavailable, firstBody), nil
		}
		return response(http.StatusServiceUnavailable, lastBody), nil
	})
	client, err := New(WithTransport(transport), WithRetryOptions(retryModifiers(2)...))
	require.NoError(t, err)

	resp, err := client.Get("http://example.test/item")

	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.True(t, firstBody.closed.Load())
	assert.False(t, lastBody.closed.Load())
	require.NoError(t, resp.Body.Close())
}

func TestRetryTransportHonorsCanceledContext(t *testing.T) {
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, errors.New("unexpected request")
	})
	client, err := New(WithTransport(transport), WithRetryOptions(retryModifiers(3)...))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.test/item", nil)
	require.NoError(t, err)

	_, err = client.Do(req)

	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, attempts.Load())
}

func TestRetryTransportBackoffHonorsClientTimeout(t *testing.T) {
	var attempts atomic.Int32
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return response(http.StatusServiceUnavailable, http.NoBody), nil
	})
	client, err := New(
		WithTransport(transport),
		WithRetryOptions(
			retry.WithAttempts(3),
			retry.WithWait(time.Second),
			retry.WithFuzzy(0),
		),
		WithTimeout(20*time.Millisecond),
	)
	require.NoError(t, err)
	started := time.Now()

	_, err = client.Get("http://example.test/item")

	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(started), 500*time.Millisecond)
	assert.Equal(t, int32(1), attempts.Load())
}
