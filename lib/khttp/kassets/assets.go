// Package kassets provides functions and helpers to register static assets typically
// built into your binary with go_embed_data() in an http Mux object.
//
// The assets are minimally pre-processed so, for example:
//   - the MIME type is precomputed - once - and always reused.
//   - the path of the file is mangled so that modern conventions are followed
//     (file extension from .html file is stripped, for example, and an index.html
//     is used when a directory is requested)
//   - files are pre-compressed, so if gzip encoding by the browser is supported,
//     those files are not re-compressed on the fly every time. The pre-compression
//     is dropped if there is not enough saving.
//   - ...
//
// The assets preprocessing is configurable by chaining functions together in
// different ways.
package kassets

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/dustin/go-humanize"
)

const (
	DefaultNoCacheControl   = "no-cache, max-age=0"
	DefaultLongCacheControl = "public, max-age=21600"
)

// CacheControlMaxAge returns a Cache-Control value for the supplied duration.
func CacheControlMaxAge(duration time.Duration) string {
	if duration <= 0 {
		return DefaultNoCacheControl
	}
	seconds := duration / time.Second
	if duration%time.Second != 0 {
		seconds++
	}
	return "public, max-age=" + strconv.FormatInt(int64(seconds), 10)
}

// AcceptsEncoding returns true if the "Accept-Encoding" header supplied in the
// accepts parameter supports the encoding specified in the encoding parameter.
//
// Parsing here is incomplete and purposedly naive. The idea is to return true
// when the format is explicitly supported (eg, a widlcard statement by the browser
// is not sufficient), and there's no confusion around priorities.
//
// This can result in returning false when the encoding is actually accepted.
// This is generally considered conservative and safe when talking about
// gzip or compression related encodings, and sane browsers.
func AcceptsEncoding(accepts, encoding string) bool {
	index := strings.Index(accepts, encoding)
	if index < 0 {
		return false
	}
	left := strings.TrimLeft(accepts[index+len(encoding):], " \t")
	if !strings.HasPrefix(left, ";") {
		return true
	}
	left = strings.TrimLeft(left[1:], " \t")
	return !strings.HasPrefix(left, "q=0")
}

// Option configures RegisterAssets.
type Option func(*Options)

// Options stores the decorator pipeline used by RegisterAssets.
type Options struct {
	AssetDecorators []AssetDecorator
	RouteDecorators []RouteDecorator
}

// AssetDecorator mutates an asset once after its identity bytes are prepared.
type AssetDecorator func(*Asset)

// RouteDecorator mutates one final serving route before registration finishes.
type RouteDecorator func(*AssetRoute)

// CachePolicy describes how cache headers should be selected for a route.
type CachePolicy uint8

const (
	CacheNotStated CachePolicy = iota
	CacheNoCache
	CacheLongCache
)

type routeOptions uint

const (
	routeSynthesized routeOptions = 1 << iota
	routeCacheControlSet
	routeCachePolicyShift = iota
	routeCachePolicyMask  = routeOptions(3) << routeCachePolicyShift
)

// AssetVariant is one alternate wire representation of an asset.
type AssetVariant struct {
	Encoding string
	Data     []byte
	ETag     string
}

// Asset represents one source asset after startup-time preparation.
type Asset struct {
	Name string
	Mime string

	Data []byte
	Hash string
	ETag string

	Variants []AssetVariant
}

type Wrapper func(khttp.FuncHandler) khttp.FuncHandler

// AssetRoute represents one final registered route for a prepared asset.
type AssetRoute struct {
	Path    string
	Headers http.Header
	Asset   *Asset

	Register khttp.RegisterFunc
	Wrapper  Wrapper

	options routeOptions
}

// Synthesized returns true if this route was generated from another asset path.
func (route *AssetRoute) Synthesized() bool {
	return route.options&routeSynthesized != 0
}

// SetSynthesized marks whether this route was generated from another asset path.
func (route *AssetRoute) SetSynthesized(synthesized bool) {
	if synthesized {
		route.options |= routeSynthesized
		return
	}
	route.options &^= routeSynthesized
}

// CachePolicy returns the cache policy explicitly selected for this route.
func (route *AssetRoute) CachePolicy() CachePolicy {
	return CachePolicy((route.options & routeCachePolicyMask) >> routeCachePolicyShift)
}

// SetCachePolicy selects the cache policy for this route.
func (route *AssetRoute) SetCachePolicy(policy CachePolicy) {
	route.options &^= routeCachePolicyMask
	route.options |= routeOptions(policy) << routeCachePolicyShift
}

// Wrap adds a handler wrapper to this route.
func (route *AssetRoute) Wrap(wrapper Wrapper) {
	if route.Wrapper == nil {
		route.Wrapper = wrapper
		return
	}
	previous := route.Wrapper
	route.Wrapper = func(handler khttp.FuncHandler) khttp.FuncHandler {
		return previous(wrapper(handler))
	}
}

// AddVariant adds an encoded representation using an ETag derived from the identity hash.
func (asset *Asset) AddVariant(encoding string, data []byte) {
	hash := sha256.New()
	hash.Write([]byte(asset.Hash))
	hash.Write([]byte{0})
	hash.Write([]byte(encoding))
	asset.Variants = append(asset.Variants, AssetVariant{
		Encoding: encoding,
		Data:     data,
		ETag:     `W/"` + hex.EncodeToString(hash.Sum(nil)) + `"`,
	})
}

// WithAssetDecorators appends startup-time asset decorators.
func WithAssetDecorators(decorators ...AssetDecorator) Option {
	return func(opts *Options) {
		opts.AssetDecorators = append(opts.AssetDecorators, decorators...)
	}
}

// WithRouteDecorators appends final-route decorators.
func WithRouteDecorators(decorators ...RouteDecorator) Option {
	return func(opts *Options) {
		opts.RouteDecorators = append(opts.RouteDecorators, decorators...)
	}
}

// ClearAssetDecorators removes all startup-time asset decorators.
func ClearAssetDecorators() Option {
	return func(opts *Options) {
		opts.AssetDecorators = nil
	}
}

// ClearRouteDecorators removes all final-route decorators.
func ClearRouteDecorators() Option {
	return func(opts *Options) {
		opts.RouteDecorators = nil
	}
}

// ClearDecorators removes all asset and route decorators.
func ClearDecorators() Option {
	return func(opts *Options) {
		opts.AssetDecorators = nil
		opts.RouteDecorators = nil
	}
}

// GzipVariant adds a gzip representation when compression saves enough bytes.
func GzipVariant() AssetDecorator {
	return func(asset *Asset) {
		compressed := &bytes.Buffer{}
		writer := gzip.NewWriter(compressed)
		_, _ = writer.Write(asset.Data)
		_ = writer.Close()
		if float32(compressed.Len()) >= float32(len(asset.Data))*0.98 {
			return
		}
		asset.AddVariant("gzip", compressed.Bytes())
	}
}

// FixedCacheControl sets the same Cache-Control value on every route.
func FixedCacheControl(value string) RouteDecorator {
	return func(route *AssetRoute) {
		if value == "" {
			route.Headers.Del("Cache-Control")
			route.options |= routeCacheControlSet
			return
		}
		route.Headers.Set("Cache-Control", value)
		route.options |= routeCacheControlSet
	}
}

// NoCacheControl removes Cache-Control from every route.
func NoCacheControl() RouteDecorator {
	return FixedCacheControl("")
}

// CacheControlFunc computes Cache-Control per route.
func CacheControlFunc(fn func(*AssetRoute) string) RouteDecorator {
	return func(route *AssetRoute) {
		FixedCacheControl(fn(route))(route)
	}
}

// DefaultCachePolicy returns the cache policy for routes that did not state one.
func DefaultCachePolicy(route *AssetRoute) CachePolicy {
	if route.Synthesized() {
		return CacheNoCache
	}
	return CacheLongCache
}

// DefaultCacheControl applies the default Cache-Control values based on route cache policy.
func DefaultCacheControl() RouteDecorator {
	return CacheControl(DefaultNoCacheControl, DefaultLongCacheControl)
}

// CacheControl applies Cache-Control values based on route cache policy.
func CacheControl(noCache, longCache string) RouteDecorator {
	return func(route *AssetRoute) {
		if route.options&routeCacheControlSet != 0 {
			return
		}
		policy := route.CachePolicy()
		if policy == CacheNotStated {
			policy = DefaultCachePolicy(route)
		}
		switch policy {
		case CacheNoCache:
			FixedCacheControl(noCache)(route)
		case CacheLongCache:
			FixedCacheControl(longCache)(route)
		}
	}
}

// AssetMapper is a function capable of taking a file name as found in the
// assets (original), the desired name or path to be used on the web server
// (name), and returning the routes to register.
//
// Mappers may mark returned routes as synthesized when they generate friendly
// paths from the original asset path.
//
// AssetMappers are designed to be chained together: imagine that a file,
// index.html is to be served in the web server.
//
// The first AssetMapper in the chain may strip the extension (turning
// /path/index.html into /path/index), the second AssettMapper may decide to
// use index.html as a directory index, mapping /path/ to the file, together
// with /path/index (serving the same file) and /path (serving a redirect to
// /path/). This second AssetMapper would invoke child AssetMappers multiple
// times with the original name (/path/index.html) and each one of the names
// listed.
//
// It would then return all the names generated by concatenating the names
// returned by each child AssetMapper, which may in turn mangle, change, drop
// or add additional names.
type AssetMapper func(original, name string) []AssetRoute

// RegisterMapper returns an AssetMapper that registers handlers using a function.
func RegisterMapper(register khttp.RegisterFunc) AssetMapper {
	return func(original, name string) []AssetRoute {
		return []AssetRoute{{
			Path:     name,
			Register: register,
		}}
	}
}

// MuxMapper returns an AssetMapper that registers handlers using an http.ServeMux.
func MuxMapper(mux *http.ServeMux) AssetMapper {
	return RegisterMapper(mux.HandleFunc)
}

// WrapMapper will wrap the computed handler with a handler of your choice.
//
// For example, you can use WrapMapper to wrap the handler for a path behind
// oauth.MakeAuthHandler, or oauth.MakeLoginHandler.
//
// The function you provide (Wrapper) will be invoked and expected to return
// a new handler replacing the originally computed one.
func WrapMapper(wrap Wrapper, mapper AssetMapper) AssetMapper {
	return func(original, name string) []AssetRoute {
		routes := mapper(original, name)
		for i := range routes {
			routes[i].Wrap(wrap)
		}
		return routes
	}
}

// MapWrapper allows to use different wrappers for different URLs.
//
// For example, you can use MapWrapper to wrap "/index.html" with
// oauth.MakeAuthHandler, while leaving the other pages alone.
//
// The map uses the full "original" name in your assets as the path to
// match against, not the path mangled by other AssetMapper.
//
// Using an empty string "" as a key in the map configures a default
// action for URLs that cannot be otherwise found in the map.
//
// If a match in the map results in nil, the URL is not wrapped with
// any wrapper.
// If neither a match nor a default match can be found, the URL is
// EXCLUDED from further processing - no other AssetMapper is applied.
func MapWrapper(mapping map[string]Wrapper, child AssetMapper) AssetMapper {
	return func(original, name string) []AssetRoute {
		wrapper, found := mapping[original]
		if !found {
			wrapper, found = mapping[""]

			if !found {
				return []AssetRoute{}
			}
		}

		routes := child(original, name)
		if wrapper == nil {
			return routes
		}
		for i := range routes {
			routes[i].Wrap(wrapper)
		}
		return routes
	}
}

// BasicMapper returns an AssetMapper to apply simple normalizations to paths.
//
// Specifically:
// - leaves favicon.ico alone.
// - removes .html and .htm extensions.
// - maps index HTML files to /.
func BasicMapper(mapper AssetMapper) AssetMapper {
	return func(original, name string) []AssetRoute {
		if name == "/favicon.ico" {
			return mapper(original, name)
		}

		ext := path.Ext(name)
		if ext == ".html" || ext == ".htm" {
			mapped := strings.TrimSuffix(name, ext)
			routes := mapper(original, mapped)
			for i := range routes {
				routes[i].SetSynthesized(true)
			}

			base := path.Base(name)
			stem := strings.TrimSuffix(base, ext)
			if stem == "index" {
				target := strings.TrimSuffix(name, base)
				indexRoutes := mapper(original, target)
				for i := range indexRoutes {
					indexRoutes[i].SetSynthesized(true)
				}
				routes = append(routes, indexRoutes...)
			}
			return routes
		}

		return mapper(original, name)
	}
}

// PrefixMapper returns an AssetMapper that always prepends a prefix.
func PrefixMapper(prefix string, mapper AssetMapper) AssetMapper {
	return func(original, name string) []AssetRoute {
		hasTrailing := strings.HasSuffix(name, "/")
		joined := path.Join(prefix, name)
		if hasTrailing && !strings.HasSuffix(joined, "/") {
			joined += "/"
		}
		return mapper(original, joined)
	}
}

// StripExtensionMapper returns an AssetMapper to strip all extensions.
func StripExtensionMapper(mapper AssetMapper) AssetMapper {
	return func(original, name string) []AssetRoute {
		ext := path.Ext(name)
		routes := mapper(original, strings.TrimSuffix(name, ext))
		if ext != "" {
			for i := range routes {
				routes[i].SetSynthesized(true)
			}
		}
		return routes
	}
}

// DefaultMapper returns a mapper doing the bare minimum necessary.
func DefaultMapper(register khttp.RegisterFunc) AssetMapper {
	return BasicMapper(RegisterMapper(register))
}

// DefaultMuxMapper returns a mapper using an http.ServeMux.
func DefaultMuxMapper(mux *http.ServeMux) AssetMapper {
	return DefaultMapper(mux.HandleFunc)
}

// AssetVariantResource represents one encoded variant of an asset.
type AssetVariantResource struct {
	Encoding string
	Size     int
}

// AssetResource represents an asset after beign pre-processed.
type AssetResource struct {
	Base string

	Name         string
	Mime         string
	Hash         string
	ETag         string
	CacheControl string

	Size int

	Paths     []string
	Encodings []string
	Variants  []AssetVariantResource
}

// AssetStats represents asset statistics useful for debugging.
type AssetStats struct {
	Skipped []AssetResource
	Mapped  []AssetResource

	Total   uint64
	JsTotal uint64

	VariantTotals   map[string]uint64
	JsVariantTotals map[string]uint64
}

func (as *AssetStats) AddSkipped(res AssetResource) {
	if as == nil {
		return
	}
	as.Skipped = append(as.Skipped, res)
}
func (as *AssetStats) AddMapped(res AssetResource) {
	if as == nil {
		return
	}
	as.Mapped = append(as.Mapped, res)
}

func (as *AssetStats) AddTotal(mime string, data []byte) {
	if as == nil {
		return
	}
	size := uint64(len(data))
	as.Total += size
	if !strings.Contains(mime, "javascript") {
		return
	}
	as.JsTotal += size
}
func (as *AssetStats) addVariant(totals *map[string]uint64, encoding string, data []byte) {
	if *totals == nil {
		*totals = map[string]uint64{}
	}
	(*totals)[encoding] += uint64(len(data))
}

func (as *AssetStats) AddVariant(mime, encoding string, data []byte) {
	if as == nil {
		return
	}
	as.addVariant(&as.VariantTotals, encoding, data)
	if !strings.Contains(mime, "javascript") {
		return
	}
	as.addVariant(&as.JsVariantTotals, encoding, data)
}

// Log will log all statistics collected by an AssetStats object.
func (as AssetStats) Log(p logger.Printer) {
	p("-------------------------------")
	p("Registered assets")

	if len(as.Skipped) > 0 {
		p("  Skipped:")
		for _, res := range as.Skipped {
			base := ""
			if res.Base != "" {
				base = res.Base + ": "
			}
			p("  - %s%s (%s)", base, res.Name, humanize.Bytes(uint64(res.Size)))
		}
	}

	if len(as.Mapped) > 0 {
		p("  Mapped:")
		mapped := make([]AssetResource, len(as.Mapped))
		copy(mapped, as.Mapped)
		sort.Slice(mapped, func(i, j int) bool {
			return assetPrimaryPath(mapped[i]) < assetPrimaryPath(mapped[j])
		})

		for _, res := range mapped {
			primary := assetPrimaryPath(res)
			base := ""
			if res.Base != "" {
				base = res.Base + ": "
			}
			variants := ""
			for _, variant := range res.Variants {
				if variants == "" {
					variants = " - variants"
				}
				variants += " " + variant.Encoding + " " + humanize.Bytes(uint64(variant.Size))
			}
			p("  - %s (from %s%s) - %s - size %s%s", primary, base, res.Name, res.Mime, humanize.Bytes(uint64(res.Size)), variants)
			if len(res.Paths) > 0 {
				paths := append([]string(nil), res.Paths...)
				sort.Strings(paths)
				for _, path := range paths {
					if path == primary {
						continue
					}
					p("    - also mapped as %s", path)
				}
			}
		}
	}

	if len(as.Mapped) > 0 {
		p("  Top 5 largest assets:")
		largest := make([]AssetResource, len(as.Mapped))
		copy(largest, as.Mapped)
		sort.Slice(largest, func(i, j int) bool {
			return largest[i].Size < largest[j].Size
		})

		count := 5
		if len(largest) < count {
			count = len(largest)
		}
		for _, res := range largest[len(largest)-count:] {
			p("  - %s - %s", assetPrimaryPath(res), humanize.Bytes(uint64(res.Size)))
		}
	}

	p("-------------------------------")
	p("Total: size %s", humanize.Bytes(as.Total))
	for _, encoding := range sortedKeys(as.VariantTotals) {
		size := as.VariantTotals[encoding]
		gain := float64(0)
		if as.Total > 0 {
			gain = (100 * float64(size)) / float64(as.Total)
		}
		p("  %s variants: size %s (%0.2f%% of total)", encoding, humanize.Bytes(size), gain)
	}
	p("Javascript: size %s", humanize.Bytes(as.JsTotal))
	for _, encoding := range sortedKeys(as.JsVariantTotals) {
		size := as.JsVariantTotals[encoding]
		gain := float64(0)
		if as.JsTotal > 0 {
			gain = (100 * float64(size)) / float64(as.JsTotal)
		}
		p("  %s javascript variants: size %s (%0.2f%% of javascript total)", encoding, humanize.Bytes(size), gain)
	}
	p("Mapped: %d, skipped %d", len(as.Mapped), len(as.Skipped))
	p("-------------------------------")
}

func sortedKeys(values map[string]uint64) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func assetPrimaryPath(res AssetResource) string {
	if len(res.Paths) == 0 {
		return res.Name
	}
	primary := res.Paths[0]
	for _, path := range res.Paths[1:] {
		if path < primary {
			primary = path
		}
	}
	return primary
}

// RegisterAssets goes over each asset supplied, creates an http handler, and registers it with AssetMapper.
//
// assets is a dict generated via a go_embed_data target, basically a map between a path and byte array
// with the content of the file.
// stats is optional; pass nil if asset statistics are not needed.
// base is a string determining the top level directory containing the assets, can be empty.
// mapper is a function in charge of mapping the asset and detected handler with the mux.
//
// Example:
// if you set base to be "/data/", assets like "foo/bar/baz/data/test.html" will be mapped
// as "test.html", all that's after "/data/". Files not containing "/data/" will be skipped.
func RegisterAssets(stats *AssetStats, assets map[string][]byte, base string, mapper AssetMapper, options ...Option) {
	now := time.Now()
	opts := Options{
		AssetDecorators: []AssetDecorator{
			GzipVariant(),
		},
		RouteDecorators: []RouteDecorator{
			DefaultCacheControl(),
		},
	}
	for _, option := range options {
		option(&opts)
	}

	for name, data := range assets {
		if base != "" {
			ix := strings.Index(name, base)
			if ix < 0 {
				stats.AddSkipped(AssetResource{Base: base, Name: name, Size: len(data)})
				continue
			}

			name = name[ix+len(base):]
		}

		if len(name) <= 0 {
			stats.AddSkipped(AssetResource{Base: base, Name: name, Size: len(data)})
			continue
		}

		name = path.Clean(name)
		if name[0] != '/' {
			name = "/" + name
		}

		mtype := mime.TypeByExtension(filepath.Ext(name))
		if mtype == "" {
			mtype = "text/plain"
		}
		asset := &Asset{
			Name: name,
			Mime: mtype,
			Data: data,
			Hash: assetHash(data),
		}
		asset.ETag = `"` + asset.Hash + `"`
		for _, decorator := range opts.AssetDecorators {
			decorator(asset)
		}

		routes := mapper(name, name)
		paths := make([]string, 0, len(routes))
		assetCacheControl := ""
		for i := range routes {
			route := &routes[i]
			route.Asset = asset
			if route.Headers == nil {
				route.Headers = http.Header{}
			}
			for _, decorator := range opts.RouteDecorators {
				decorator(route)
			}
			if route.Headers.Get("Content-Type") == "" {
				route.Headers.Set("Content-Type", asset.Mime)
			}
			route.Headers.Set("ETag", asset.ETag)
			if len(asset.Variants) > 0 && !strings.Contains(route.Headers.Get("Vary"), "Accept-Encoding") {
				route.Headers.Add("Vary", "Accept-Encoding")
			}
			if len(paths) == 0 {
				assetCacheControl = route.Headers.Get("Cache-Control")
			}

			headers := route.Headers
			handler := func(w http.ResponseWriter, r *http.Request) {
				maps.Copy(w.Header(), headers)

				data := asset.Data
				acceptEncoding := r.Header.Get("Accept-Encoding")
				for i := range asset.Variants {
					variant := &asset.Variants[i]
					if AcceptsEncoding(acceptEncoding, variant.Encoding) {
						data = variant.Data
						w.Header().Set("Content-Encoding", variant.Encoding)
						w.Header().Set("ETag", variant.ETag)
						break
					}
				}
				http.ServeContent(w, r, "", now, bytes.NewReader(data))
			}
			if route.Wrapper != nil {
				handler = route.Wrapper(handler)
			}
			route.Register(route.Path, handler)
			paths = append(paths, route.Path)
		}

		stats.AddTotal(asset.Mime, asset.Data)

		encodings := make([]string, 0, len(asset.Variants))
		variants := make([]AssetVariantResource, 0, len(asset.Variants))
		for _, variant := range asset.Variants {
			encodings = append(encodings, variant.Encoding)
			res := AssetVariantResource{
				Encoding: variant.Encoding,
				Size:     len(variant.Data),
			}
			variants = append(variants, res)
			stats.AddVariant(asset.Mime, variant.Encoding, variant.Data)
		}

		stats.AddMapped(AssetResource{
			Base:         base,
			Name:         asset.Name,
			Mime:         asset.Mime,
			Hash:         asset.Hash,
			ETag:         asset.ETag,
			CacheControl: assetCacheControl,
			Size:         len(asset.Data),
			Paths:        paths,
			Encodings:    encodings,
			Variants:     variants,
		})
	}
}

func assetHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
