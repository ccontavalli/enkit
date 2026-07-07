package kassets

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/stretchr/testify/require"
)

func TestPrefixMapperPreservesTrailingSlash(t *testing.T) {
	t.Parallel()

	var got []string
	mapper := PrefixMapper("/user", func(original, name string) []AssetRoute {
		got = append(got, name)
		return []AssetRoute{{Path: name}}
	})

	mapper("/index.html", "/")
	mapper("/dir/index.html", "/dir/")

	require.Equal(t, []string{"/user/", "/user/dir/"}, got)
}

func TestPrefixMapperWithBasicMapperIndex(t *testing.T) {
	t.Parallel()

	var got []string
	child := func(original, name string) []AssetRoute {
		got = append(got, name)
		return []AssetRoute{{Path: name}}
	}
	mapper := PrefixMapper("/user", BasicMapper(child))

	mapper("/index.html", "/index.html")

	require.Equal(t, []string{"/user/index", "/user/"}, got)
}

func TestStripExtensionMapperMarksSynthesizedRoutes(t *testing.T) {
	t.Parallel()

	mapper := StripExtensionMapper(func(original, name string) []AssetRoute {
		return []AssetRoute{{Path: name}}
	})
	routes := mapper("/foo.config", "/foo.config")
	require.Len(t, routes, 1)
	require.Equal(t, "/foo", routes[0].Path)
	require.True(t, routes[0].Synthesized())

	routes = mapper("/foo", "/foo")
	require.Len(t, routes, 1)
	require.Equal(t, "/foo", routes[0].Path)
	require.False(t, routes[0].Synthesized())
}

func TestRegisterAssetsAllowsNilStats(t *testing.T) {
	t.Parallel()

	paths := []string{}
	RegisterAssets(nil, map[string][]byte{
		"index.html": []byte("<html></html>"),
		"main.js":    []byte("console.log('ok')"),
	}, "", RegisterMapper(func(name string, handler func(http.ResponseWriter, *http.Request)) {
		paths = append(paths, name)
	}))

	require.ElementsMatch(t, []string{"/index.html", "/main.js"}, paths)
}

func TestRegisterAssetsDefaultPipeline(t *testing.T) {
	t.Parallel()

	js := []byte(strings.Repeat("console.log('ok');\n", 128))
	mux := http.NewServeMux()
	stats := AssetStats{}
	RegisterAssets(&stats, map[string][]byte{
		"index.html":                 []byte("<html></html>"),
		"control_main-H5OYRHKB.js":   js,
		"control_main-H5OYRHKB.css":  []byte(strings.Repeat("body{color:#000;}", 64)),
		"control_main-unhashed.json": []byte(`{"ok": true}`),
	}, "", BasicMapper(MuxMapper(mux)))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "no-cache, max-age=0", rec.Header().Get("Cache-Control"))

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/control_main-unhashed.json", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, DefaultLongCacheControl, rec.Header().Get("Cache-Control"))

	req := httptest.NewRequest(http.MethodGet, "/control_main-H5OYRHKB.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	require.Equal(t, DefaultLongCacheControl, rec.Header().Get("Cache-Control"))
	require.Equal(t, weakVariantETag(assetHash(js), "gzip"), rec.Header().Get("ETag"))
	require.Contains(t, rec.Header().Values("Vary"), "Accept-Encoding")

	var jsResource AssetResource
	for _, resource := range stats.Mapped {
		if resource.Name == "/control_main-H5OYRHKB.js" {
			jsResource = resource
			break
		}
	}
	require.Equal(t, assetHash(js), jsResource.Hash)
	require.Equal(t, strongETag(assetHash(js)), jsResource.ETag)
	require.Equal(t, DefaultLongCacheControl, jsResource.CacheControl)
	require.Equal(t, []string{"gzip"}, jsResource.Encodings)
	expectedGzipSize := len(gzipBytes(t, js))
	require.Equal(t, []AssetVariantResource{{
		Encoding: "gzip",
		Size:     expectedGzipSize,
	}}, jsResource.Variants)
	require.GreaterOrEqual(t, stats.VariantTotals["gzip"], uint64(expectedGzipSize))
	require.Equal(t, uint64(expectedGzipSize), stats.JsVariantTotals["gzip"])
}

func TestCacheControlMaxAge(t *testing.T) {
	t.Parallel()

	require.Equal(t, DefaultNoCacheControl, CacheControlMaxAge(0))
	require.Equal(t, DefaultNoCacheControl, CacheControlMaxAge(-time.Second))
	require.Equal(t, "public, max-age=1", CacheControlMaxAge(time.Nanosecond))
	require.Equal(t, "public, max-age=2", CacheControlMaxAge(1500*time.Millisecond))
	require.Equal(t, DefaultLongCacheControl, CacheControlMaxAge(6*time.Hour))
}

func TestRegisterAssetsCachePolicies(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{
		"index.html": []byte("<html></html>"),
		"app.js":     []byte("console.log('ok');"),
	}, "", BasicMapper(MuxMapper(mux)),
		ClearRouteDecorators(),
		WithRouteDecorators(CacheControl("private, max-age=60", "public, max-age=3600")),
	)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "private, max-age=60", rec.Header().Get("Cache-Control"))

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "public, max-age=3600", rec.Header().Get("Cache-Control"))

	mux = http.NewServeMux()
	child := BasicMapper(MuxMapper(mux))
	mapper := func(original, name string) []AssetRoute {
		routes := child(original, name)
		for i := range routes {
			if routes[i].Path == "/" {
				routes[i].SetCachePolicy(CacheLongCache)
			}
			if routes[i].Path == "/app.js" {
				routes[i].SetCachePolicy(CacheNoCache)
			}
		}
		return routes
	}
	RegisterAssets(nil, map[string][]byte{
		"index.html": []byte("<html></html>"),
		"app.js":     []byte("console.log('ok');"),
	}, "", mapper)

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, DefaultLongCacheControl, rec.Header().Get("Cache-Control"))

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, DefaultNoCacheControl, rec.Header().Get("Cache-Control"))
}

func TestRegisterAssetsStripExtensionRoutesAreNoCache(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{
		"foo.config": []byte("config"),
	}, "", StripExtensionMapper(MuxMapper(mux)))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/foo", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "config", rec.Body.String())
	require.Equal(t, DefaultNoCacheControl, rec.Header().Get("Cache-Control"))
}

func TestRegisterAssetsClearDecorators(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{
		"big.txt": []byte(strings.Repeat("plain text ", 128)),
	}, "", MuxMapper(mux), ClearDecorators())

	req := httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, rec.Header().Get("Content-Encoding"))
	require.Empty(t, rec.Header().Values("Vary"))
	require.Empty(t, rec.Header().Get("Cache-Control"))
	require.Equal(t, strongETag(assetHash([]byte(strings.Repeat("plain text ", 128)))), rec.Header().Get("ETag"))
}

func TestRegisterAssetsCustomCacheDecorators(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{
		"app-12345678.js": []byte("console.log('ok');"),
	}, "", MuxMapper(mux), WithRouteDecorators(CacheControlFunc(func(route *AssetRoute) string {
		return "private, max-age=42"
	})))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app-12345678.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "private, max-age=42", rec.Header().Get("Cache-Control"))

	mux = http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{
		"app-12345678.js": []byte("console.log('ok');"),
	}, "", MuxMapper(mux), WithRouteDecorators(NoCacheControl()))

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app-12345678.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, rec.Header().Get("Cache-Control"))
}

func TestRegisterAssetsETagsAndConditionalRequests(t *testing.T) {
	t.Parallel()

	data := []byte(strings.Repeat("cache validators ", 128))
	mux := http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{"big.txt": data}, "", MuxMapper(mux))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/big.txt", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	identityETag := rec.Header().Get("ETag")
	require.Equal(t, strongETag(assetHash(data)), identityETag)

	req := httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("If-None-Match", identityETag)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotModified, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	gzipETag := rec.Header().Get("ETag")
	require.Equal(t, weakVariantETag(assetHash(data), "gzip"), gzipETag)
	require.NotEqual(t, strongETag(assetHash(gzipBytes(t, data))), gzipETag)

	req = httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("If-None-Match", gzipETag)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotModified, rec.Code)
}

func TestRegisterAssetsRangeRequests(t *testing.T) {
	t.Parallel()

	data := []byte(strings.Repeat("0123456789", 64))
	mux := http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{"big.txt": data}, "", MuxMapper(mux))

	req := httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("Range", "bytes=0-3")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusPartialContent, rec.Code)
	require.Equal(t, "0123", rec.Body.String())
	require.Equal(t, "bytes 0-3/640", rec.Header().Get("Content-Range"))

	req = httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Range", "bytes=0-9")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusPartialContent, rec.Code)
	require.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	require.Len(t, rec.Body.Bytes(), 10)
	require.True(t, strings.HasPrefix(rec.Header().Get("Content-Range"), "bytes 0-9/"))
}

func TestRegisterAssetsIfRangeRequests(t *testing.T) {
	t.Parallel()

	data := []byte(strings.Repeat("0123456789", 8))
	mux := http.NewServeMux()
	RegisterAssets(nil, map[string][]byte{"big.txt": data}, "", MuxMapper(mux))
	etag := strongETag(assetHash(data))

	req := httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("Range", "bytes=0-3")
	req.Header.Set("If-Range", etag)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusPartialContent, rec.Code)
	require.Equal(t, "0123", rec.Body.String())

	req = httptest.NewRequest(http.MethodGet, "/big.txt", nil)
	req.Header.Set("Range", "bytes=0-3")
	req.Header.Set("If-Range", `"different"`)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, string(data), rec.Body.String())
}

func TestRegisterAssetsKeepsWrapperMappers(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	wrap := func(handler khttp.FuncHandler) khttp.FuncHandler {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wrapped", "yes")
			handler(w, r)
		}
	}
	RegisterAssets(nil, map[string][]byte{
		"index.html": []byte("index"),
	}, "", MapWrapper(map[string]Wrapper{"/index.html": wrap}, BasicMapper(MuxMapper(mux))))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "yes", rec.Header().Get("X-Wrapped"))
}

func TestAcceptsEncoding(t *testing.T) {
	t.Parallel()

	require.True(t, AcceptsEncoding("gzip", "gzip"))
	require.True(t, AcceptsEncoding("br, gzip", "gzip"))
	require.True(t, AcceptsEncoding("gzip;level=1", "gzip"))
	require.False(t, AcceptsEncoding("gzip;q=0", "gzip"))
	require.False(t, AcceptsEncoding("gzip ;q=0", "gzip"))
	require.False(t, AcceptsEncoding("gzip; q=0", "gzip"))
	require.False(t, AcceptsEncoding("gzip ; q=0", "gzip"))
	require.False(t, AcceptsEncoding("gzip;q=0.0", "gzip"))
	require.False(t, AcceptsEncoding("br;q=0, *;q=1", "gzip"))
	require.True(t, AcceptsEncoding("*;q=0, gzip;q=1", "gzip"))
	require.False(t, AcceptsEncoding("*;q=1, gzip;q=0", "gzip"))
	require.False(t, AcceptsEncoding("gzip;q=0.1", "gzip"))
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()

	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	_, err := writer.Write(data)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	out, err := io.ReadAll(&buf)
	require.NoError(t, err)
	return out
}

func strongETag(hash string) string {
	return `"` + hash + `"`
}

func weakVariantETag(identityHash, encoding string) string {
	hash := sha256.New()
	hash.Write([]byte(identityHash))
	hash.Write([]byte{0})
	hash.Write([]byte(encoding))
	return `W/"` + hex.EncodeToString(hash.Sum(nil)) + `"`
}
