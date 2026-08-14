package remote

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type conditionalObject struct {
	data []byte
	etag string
}

type conditionalHandler struct {
	mu       sync.Mutex
	objects  map[string]conditionalObject
	revision int
	weak     bool
}

func newConditionalHandler() *conditionalHandler {
	return &conditionalHandler{objects: make(map[string]conditionalObject)}
}

func (h *conditionalHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	object, found := h.objects[r.URL.Path]
	switch r.Method {
	case http.MethodGet:
		if !found {
			http.NotFound(w, r)
			return
		}
		etag := object.etag
		if h.weak {
			etag = "W/" + etag
		}
		w.Header().Set("ETag", etag)
		_, _ = w.Write(object.data)
	case http.MethodPut:
		if r.Header.Get("If-None-Match") == "*" && found {
			w.Header().Set("ETag", object.etag)
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		if match := r.Header.Get("If-Match"); match != "" && (!found || object.etag != match) {
			if found {
				w.Header().Set("ETag", object.etag)
			}
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.revision++
		h.objects[r.URL.Path] = conditionalObject{data: data, etag: fmt.Sprintf("\"%d\"", h.revision)}
		if found {
			w.WriteHeader(http.StatusNoContent)
		} else {
			w.WriteHeader(http.StatusCreated)
		}
	case http.MethodDelete:
		if !found {
			http.NotFound(w, r)
			return
		}
		if match := r.Header.Get("If-Match"); match != "" && object.etag != match {
			w.Header().Set("ETag", object.etag)
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		delete(h.objects, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	case "MKCOL":
		w.WriteHeader(http.StatusMethodNotAllowed)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestRemoteAtomicConditions(t *testing.T) {
	handler := newConditionalHandler()
	server := httptest.NewServer(handler)
	defer server.Close()
	endpoint, err := url.Parse(server.URL + "/base/")
	require.NoError(t, err)
	workspace, err := NewHTTP([]Endpoint{{URL: endpoint}})
	require.NoError(t, err)
	loader, err := workspace.Open("app")
	require.NoError(t, err)

	require.NoError(t, loader.Write(config.Key("item"), []byte("initial")))
	first, _, err := loader.Read(config.Atomic(config.Key("item")))
	require.NoError(t, err)
	second, _, err := loader.Read(config.Atomic(config.Key("item")))
	require.NoError(t, err)
	require.NoError(t, loader.Write(first, []byte("updated")))
	err = loader.Write(second, []byte("stale"))
	assert.ErrorIs(t, err, config.ErrConflict)
	var conflict *config.ConflictError
	require.ErrorAs(t, err, &conflict)
	require.NotNil(t, conflict.Current)
	assert.Equal(t, "item", conflict.Current.Key())
	require.NoError(t, loader.Write(conflict.Current, []byte("retried")))
	err = loader.Delete(conflict.Current)
	require.ErrorIs(t, err, config.ErrConflict)
	var deleteConflict *config.ConflictError
	require.ErrorAs(t, err, &deleteConflict)
	require.NotNil(t, deleteConflict.Current)
	require.NoError(t, loader.Delete(deleteConflict.Current))

	require.NoError(t, loader.Write(config.Atomic(config.Key("created")), []byte("new")))
	assert.ErrorIs(t, loader.Write(config.Atomic(config.Key("created")), []byte("duplicate")), config.ErrConflict)
	latest, _, err := loader.Read(config.Atomic(config.Key("created")))
	require.NoError(t, err)
	require.NoError(t, loader.Delete(latest))
	assert.ErrorIs(t, loader.Delete(latest), config.ErrConflict)
	assert.ErrorIs(t, loader.Delete(config.Atomic(config.Key("item"))), config.ErrInvalidAtomicDescriptor)
}

func TestRemoteListDataDescriptorMatchesAtomicCapability(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("atomic=%t", enabled), func(t *testing.T) {
			handler := newConditionalHandler()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "PROPFIND" {
					w.Header().Set("Content-Type", "application/xml")
					w.WriteHeader(http.StatusMultiStatus)
					_, _ = io.WriteString(w, `<?xml version="1.0"?><multistatus xmlns="DAV:">
<response><href>/base/app/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response>
<response><href>/base/app/item</href><propstat><prop><resourcetype/></prop><status>HTTP/1.1 200 OK</status></propstat></response>
</multistatus>`)
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()

			endpoint, err := url.Parse(server.URL + "/base/")
			require.NoError(t, err)
			workspace, err := NewHTTP([]Endpoint{{URL: endpoint}}, WithAtomic(enabled))
			require.NoError(t, err)
			loader, err := workspace.Open("app")
			require.NoError(t, err)
			require.NoError(t, loader.Write(config.Key("item"), []byte("initial")))

			var listed config.Descriptor
			keys, err := loader.List(config.WithData(func(desc config.Descriptor, data []byte) error {
				listed = desc
				assert.Equal(t, []byte("initial"), data)
				return nil
			}))
			require.NoError(t, err)
			assert.Empty(t, keys)
			require.NotNil(t, listed)
			_, atomic := listed.(config.AtomicDescriptor)
			assert.Equal(t, enabled, atomic)

			require.NoError(t, loader.Write(config.Key("item"), []byte("changed")))
			err = loader.Write(listed, []byte("listed"))
			if enabled {
				assert.ErrorIs(t, err, config.ErrConflict)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestRemoteAtomicRequiresOneEndpointAndStrongETag(t *testing.T) {
	handler := newConditionalHandler()
	server := httptest.NewServer(handler)
	defer server.Close()
	endpoint, err := url.Parse(server.URL + "/")
	require.NoError(t, err)

	multiple, err := NewHTTP([]Endpoint{{URL: endpoint}, {URL: endpoint}})
	require.NoError(t, err)
	loader, err := multiple.Open("app")
	require.NoError(t, err)
	_, _, err = loader.Read(config.Atomic(config.Key("item")))
	assert.ErrorIs(t, err, config.ErrAtomicUnsupported)

	single, err := NewHTTP([]Endpoint{{URL: endpoint}})
	require.NoError(t, err)
	loader, err = single.Open("app")
	require.NoError(t, err)
	require.NoError(t, loader.Write(config.Key("item"), []byte("value")))
	handler.mu.Lock()
	handler.weak = true
	handler.mu.Unlock()
	_, _, err = loader.Read(config.Atomic(config.Key("item")))
	assert.ErrorIs(t, err, config.ErrAtomicUnsupported)
}

func TestReadEndpointKeepsRequestAliveWhileReadingBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "7")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, "payload")
	}))
	defer server.Close()

	endpoint, err := url.Parse(server.URL)
	require.NoError(t, err)
	data, err := ReadEndpoint(Endpoint{URL: endpoint, Timeout: time.Second}, "item")
	require.NoError(t, err)
	assert.Equal(t, []byte("payload"), data)
}

func TestRemoteWebDAVListExploreAndDelete(t *testing.T) {
	deleted := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<?xml version="1.0"?><multistatus xmlns="DAV:">
<response><href>/base/app/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response>
<response><href>/base/app/item</href><propstat><prop><resourcetype/></prop><status>HTTP/1.1 200 OK</status></propstat></response>
<response><href>/base/app/child/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response>
</multistatus>`)
		case http.MethodDelete:
			deleted <- r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	endpoint, err := url.Parse(server.URL + "/base/")
	require.NoError(t, err)
	workspace, err := NewHTTP([]Endpoint{{URL: endpoint}})
	require.NoError(t, err)
	loader, err := workspace.Open("app")
	require.NoError(t, err)
	keys, err := loader.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"item"}, keys)

	explorer, err := workspace.Explore("app")
	require.NoError(t, err)
	namespaces, err := explorer.List()
	require.NoError(t, err)
	require.Len(t, namespaces, 1)
	assert.Equal(t, "child", namespaces[0].Key())
	require.NoError(t, explorer.Delete(namespaces[0]))
	assert.Equal(t, "/base/app/child", <-deleted)
}

func TestRemoteWebDAVMissingCollectionsListEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	endpoint, err := url.Parse(server.URL + "/base/")
	require.NoError(t, err)
	workspace, err := NewHTTP([]Endpoint{{URL: endpoint}})
	require.NoError(t, err)

	loader, err := workspace.Open("app")
	require.NoError(t, err)
	keys, err := loader.List()
	require.NoError(t, err)
	assert.Empty(t, keys)

	explorer, err := workspace.Explore("app")
	require.NoError(t, err)
	namespaces, err := explorer.List()
	require.NoError(t, err)
	assert.Empty(t, namespaces)
}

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
				_, data, err := remote.Read(config.Key(tc.key))
				require.NoError(t, err)
				assert.Equal(t, []byte("response"), data)
			} else {
				require.NoError(t, remote.Write(config.Key(tc.key), []byte(tc.writeValue)))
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
	_, _, err = remote.Read(config.Key("key"))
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
