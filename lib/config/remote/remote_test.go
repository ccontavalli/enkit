package remote

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type capturedRemoteRequest struct {
	method string
	path   string
	body   string
}

func TestRemotePathsPreserveLogicalComponents(t *testing.T) {
	requests := make(chan capturedRemoteRequest, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		requests <- capturedRemoteRequest{method: r.Method, path: r.URL.Path, body: string(body)}
		_, err = w.Write([]byte("response"))
		if err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer server.Close()

	endpointURL, err := url.Parse(server.URL + "/base/")
	require.NoError(t, err)
	client, err := NewHTTP([]Endpoint{{URL: endpointURL}})
	require.NoError(t, err)

	tests := []struct {
		name       string
		app        string
		namespace  []string
		key        string
		wantPath   string
		writeValue string
	}{
		{
			name:      "slash remains in one component",
			app:       "app/name",
			key:       "key/name",
			wantPath:  "/base/app%2Fname/key%2Fname",
			namespace: nil,
		},
		{
			name:      "slash separates explicit components",
			app:       "app",
			namespace: []string{"name"},
			key:       "key/name",
			wantPath:  "/base/app/name/key%2Fname",
		},
		{
			name:     "percent remains literal",
			app:      "app%name",
			key:      "key%name",
			wantPath: "/base/app%25name/key%25name",
		},
		{
			name:       "dot segments remain literal",
			app:        ".",
			namespace:  []string{".."},
			key:        "..",
			wantPath:   "/base/%2E/%2E%2E/%2E%2E",
			writeValue: "payload",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			remote, err := client.Open(tc.app, tc.namespace...)
			require.NoError(t, err)
			if tc.writeValue == "" {
				data, err := remote.Read(tc.key)
				require.NoError(t, err)
				assert.Equal(t, []byte("response"), data)
			} else {
				require.NoError(t, remote.Write(tc.key, []byte(tc.writeValue)))
			}
			request := <-requests
			assert.Equal(t, tc.wantPath, request.path)
			if tc.writeValue == "" {
				assert.Equal(t, http.MethodGet, request.method)
			} else {
				assert.Equal(t, http.MethodPut, request.method)
				assert.Equal(t, tc.writeValue, request.body)
			}
		})
	}
}

func TestRemoteEndpointBasePathWithoutTrailingSlash(t *testing.T) {
	requests := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path
		_, _ = w.Write([]byte("response"))
	}))
	defer server.Close()

	endpointURL, err := url.Parse(server.URL + "/base")
	require.NoError(t, err)
	client, err := NewHTTP([]Endpoint{{URL: endpointURL}})
	require.NoError(t, err)
	remote, err := client.Open("app")
	require.NoError(t, err)
	_, err = remote.Read("key")
	require.NoError(t, err)
	assert.Equal(t, "/base/app/key", <-requests)
}

func TestParseOptions(t *testing.T) {
	o, err := ParseDNSOptions("")
	assert.Nil(t, err)
	assert.Nil(t, o)

	o, err = ParseDNSOptions("foo=bar")
	assert.Nil(t, err)
	assert.Equal(t, DNSOptions{"foo": "bar"}, o)

	o, err = ParseDNSOptions("foo%20=bar   bar=baz")
	assert.Nil(t, err)
	assert.Equal(t, DNSOptions{"foo": "bar", "bar": "baz"}, o)

	o, err = ParseDNSOptions("foo%20=bar   bar=baz =")
	assert.NotNil(t, err)

	o, err = ParseDNSOptions("foo%=bar   bar=baz")
	assert.NotNil(t, err)

	o, err = ParseDNSOptions("foo=bar   bar")
	assert.NotNil(t, err)
}

func TestParseTXT(t *testing.T) {
	o, u, err := ParseTXTRecord("foo=bar|https://www.google.com")
	assert.Nil(t, err)
	assert.Equal(t, DNSOptions{"foo": "bar"}, o)
	assert.Equal(t, "https://www.google.com", u.String())

	o, u, err = ParseTXTRecord("|https://www.google.com")
	assert.Nil(t, err)
	assert.Equal(t, DNSOptions(nil), o)
	assert.Equal(t, "https://www.google.com", u.String())

	o, u, err = ParseTXTRecord("   |https://www.google.com")
	assert.Nil(t, err)
	assert.Equal(t, DNSOptions(nil), o)
	assert.Equal(t, "https://www.google.com", u.String())

	o, u, err = ParseTXTRecord("https://www.google.com")
	assert.Nil(t, err)
	assert.Equal(t, DNSOptions(nil), o)
	assert.Equal(t, "https://www.google.com", u.String())

	o, u, err = ParseTXTRecord("www.google.com")
	assert.Nil(t, err)
	assert.Equal(t, DNSOptions(nil), o)
	assert.Equal(t, "www.google.com", u.String())
}

func TestDNSOptionsApply(t *testing.T) {
	o, err := ParseDNSOptions("timeout=3s retries=12")
	assert.Nil(t, err)

	unknown, err := o.Apply(nil)
	assert.NotNil(t, err)

	dest1 := &struct{}{}
	unknown, err = o.Apply(&dest1)
	assert.ElementsMatch(t, []string{"timeout", "retries"}, unknown)

	dest2 := &struct {
		Timeout time.Duration
	}{}
	unknown, err = o.Apply(&dest2)
	assert.Equal(t, []string{"retries"}, unknown)
	assert.Equal(t, 3*time.Second, dest2.Timeout)

	dest3 := &struct {
		Timeout time.Duration
		Retries int
	}{}
	unknown, err = o.Apply(&dest3)
	assert.Equal(t, []string{}, unknown)
	assert.Equal(t, 3*time.Second, dest3.Timeout)
	assert.Equal(t, 12, dest3.Retries)

	o, err = ParseDNSOptions("timeout=invalid retries=12")
	unknown, err = o.Apply(&dest3)
	assert.NotNil(t, err, "%s", err)
}
