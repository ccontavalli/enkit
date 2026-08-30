// Package webdav provides config storage over WebDAV.
package webdav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp/krequest"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/multierror"
	"github.com/ccontavalli/enkit/lib/retry"
	"github.com/mitchellh/mapstructure"
)

type DNSFlags struct {
	Timeout time.Duration
	Prefix  string
	Retry   *retry.Flags
}

func DefaultDNSFlags() *DNSFlags {
	return &DNSFlags{
		Timeout: 3 * time.Second,
		Prefix:  "_enkit_config_v2",
		Retry:   retry.DefaultFlags(),
	}
}

func (fl *DNSFlags) Register(set kflags.FlagSet, prefix string) *DNSFlags {
	set.DurationVar(&fl.Timeout, prefix+"dns-timeout", fl.Timeout, "How long to wait for a DNS response before giving up")
	set.StringVar(&fl.Prefix, prefix+"dns-record", fl.Prefix, "Which DNS record to look up to find the relevant TXT fields")
	fl.Retry.Register(set, prefix+"dns-")
	return fl
}

type DNS struct {
	DNSFlags

	domain string

	log   logger.Logger
	retry *retry.Options
}

type DNSOptions map[string]string

func (do DNSOptions) Apply(target interface{}, fns ...mapstructure.DecodeHookFunc) ([]string, error) {
	md := mapstructure.Metadata{}
	config := &mapstructure.DecoderConfig{
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			append([]mapstructure.DecodeHookFunc{
				mapstructure.StringToTimeHookFunc(time.RFC3339Nano),
				mapstructure.StringToTimeDurationHookFunc()}, fns...)...),

		Result:           target,
		WeaklyTypedInput: true,
		Metadata:         &md,
	}
	decoder, err := mapstructure.NewDecoder(config)
	if err != nil {
		return nil, err
	}

	return md.Unused, decoder.Decode(do)
}

func ParseDNSOptions(value string) (DNSOptions, error) {
	fields := strings.Fields(value)

	var opts DNSOptions
	for _, field := range fields {
		option, err := url.PathUnescape(field)
		if err != nil {
			return nil, fmt.Errorf("invalid url encoding? could not unescape %s - %w", field, err)
		}

		equal := strings.Index(option, "=")
		if equal < 0 {
			return nil, fmt.Errorf("invalid option %s in %s - does not have equal", option, fields)
		}

		key := strings.TrimSpace(option[:equal])
		if len(key) <= 0 {
			return nil, fmt.Errorf("invalid empty key - an = sign with a space beforehand? %s", fields)
		}
		value := strings.TrimSpace(option[equal+1:])

		_, found := opts[key]
		if found {
			return nil, fmt.Errorf("option %s was already set in %s", option, fields)
		}
		if opts == nil {
			opts = DNSOptions{}
		}
		opts[key] = value
	}

	return opts, nil
}

// ParseTXTRecord decodes the content of a TXT record.
//
// TXT records are expected to either be a simple URL, like "http://mydomain.com/configs/",
// or a set of options followed by |, followed by the URL.
//
// For example:
//
//	timeout=3 retries=5|http://mydomain.com/configs/
//
// If the option needs to contain the | or any other forbidden character, the option can
// be URL path encoded, with characters replaced by % notation. % itself needs to be escaped.
func ParseTXTRecord(record string) (DNSOptions, *url.URL, error) {
	address := record
	options := ""
	ix := strings.Index(record, "|")
	if ix >= 0 {
		options = record[:ix]
		address = record[ix+1:]
	}

	u, err := url.Parse(address)
	if err != nil {
		return nil, nil, fmt.Errorf("record %s contains invalid URL - %w", record, err)
	}

	parsed, err := ParseDNSOptions(options)
	if err != nil {
		return nil, nil, fmt.Errorf("record %s contains invalid options - %w", record, err)
	}

	return parsed, u, nil
}

type DNSModifier func(*DNS)

type DNSModifiers []DNSModifier

func WithLogger(log logger.Logger) DNSModifier {
	return func(d *DNS) {
		d.log = log
	}
}

func WithTimeout(duration time.Duration) DNSModifier {
	return func(d *DNS) {
		d.Timeout = duration
	}
}

func WithPrefix(prefix string) DNSModifier {
	return func(d *DNS) {
		d.Prefix = prefix
	}
}

func WithRetry(retry *retry.Options) DNSModifier {
	return func(d *DNS) {
		d.retry = retry
	}
}

func FromDNSFlags(flags *DNSFlags) DNSModifier {
	return func(d *DNS) {
		if flags == nil {
			return
		}

		d.DNSFlags = *flags
	}
}

func NewDNS(domain string, mods ...DNSModifier) *DNS {
	retval := &DNS{
		DNSFlags: *DefaultDNSFlags(),
		domain:   domain,
		log:      logger.Nil,
	}

	for _, m := range mods {
		m(retval)
	}

	if retval.retry == nil {
		retval.retry = retry.New(retry.WithLogger(retval.log), retry.FromFlags(retval.Retry))
	}
	return retval
}

func (d *DNS) Name() string {
	return d.Prefix + "." + d.domain
}

type NotFoundError struct {
	Record string
}

func (e *NotFoundError) Error() string {
	return "TXT record for " + e.Record + " not found"
}

func (d *DNS) GetEndpoints() ([]Endpoint, []error) {
	var records []string
	err := d.retry.Run(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), d.Timeout)
		defer cancel()

		var err error
		records, err = net.DefaultResolver.LookupTXT(ctx, d.Name())
		if derr, ok := err.(*net.DNSError); ok && derr.IsNotFound {
			return retry.Fatal(err)
		}
		return err
	})
	if err != nil {
		return nil, []error{fmt.Errorf("could not resolve %s - %w", d.Name(), err)}
	}

	errs := []error{}
	endpoints := []Endpoint{}
	for _, record := range records {
		options, url, err := ParseTXTRecord(record)
		if err != nil {
			errs = append(errs, fmt.Errorf("in %s TXT record - %w", d.Name(), err))
			continue
		}
		endpoints = append(endpoints, Endpoint{
			Options: options,
			URL:     url,
		})
	}
	return endpoints, errs
}

func (d *DNS) Open(app string, namespaces ...string) (*Loader, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	endpoints, errs := d.GetEndpoints()

	if len(endpoints) > 0 {
		workspace, err := New(endpoints)
		if err != nil {
			return nil, multierror.New(append(errs, err))
		}
		for _, e := range errs {
			d.log.Infof("endpoint ignored due to error: %s", e)
		}
		return workspace.openLoader(app, namespaces...)
	}

	return nil, multierror.NewOr(errs, &NotFoundError{Record: d.Name()})
}

type Endpoint struct {
	Options DNSOptions
	URL     *url.URL
	Timeout time.Duration
	Request krequest.Modifiers
}

// Flags configures a WebDAV loader workspace.
type Flags struct {
	URLs    []string
	Timeout time.Duration
	Request *krequest.Flags
}

func DefaultFlags() *Flags {
	return &Flags{Timeout: 10 * time.Second, Request: krequest.DefaultFlags()}
}

func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringArrayVar(&f.URLs, prefix+"config-store-webdav-url", f.URLs, "WebDAV config endpoint URL (repeatable)")
	set.DurationVar(&f.Timeout, prefix+"config-store-webdav-timeout", f.Timeout, "WebDAV config request timeout")
	if f.Request == nil {
		f.Request = krequest.DefaultFlags()
	}
	f.Request.Register(set, prefix+"config-store-webdav-")
	return f
}

// NewFromFlags constructs a WebDAV workspace from flags.
func NewFromFlags(flags *Flags, mods ...Modifier) (*Workspace, error) {
	if flags == nil {
		flags = DefaultFlags()
	}
	request, err := krequest.FromFlags(flags.Request)
	if err != nil {
		return nil, err
	}
	endpoints := make([]Endpoint, 0, len(flags.URLs))
	for _, raw := range flags.URLs {
		parsed, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid WebDAV URL %q: %w", raw, err)
		}
		endpoints = append(endpoints, Endpoint{URL: parsed, Timeout: flags.Timeout, Request: request})
	}
	return New(endpoints, mods...)
}

// Workspace opens WebDAV-backed config loaders and namespace explorers.
type Workspace struct {
	endpoints []Endpoint
	atomic    bool
}

// Modifier configures a Workspace.
type Modifier func(*Workspace)

// WithAtomic enables or disables ETag-based atomic descriptor operations.
// They are enabled by default.
func WithAtomic(enabled bool) Modifier {
	return func(workspace *Workspace) {
		workspace.atomic = enabled
	}
}

// New returns a WebDAV workspace using endpoints.
func New(endpoints []Endpoint, mods ...Modifier) (*Workspace, error) {
	if len(endpoints) <= 0 {
		return nil, fmt.Errorf("at least one endpoint must be specified")
	}

	for _, ep := range endpoints {
		if ep.URL.Scheme != "http" && ep.URL.Scheme != "https" {
			return nil, fmt.Errorf("url %s uses invalid scheme - must use either http or https", ep.URL)
		}
	}

	result := &Workspace{endpoints: endpoints, atomic: true}
	for _, mod := range mods {
		if mod != nil {
			mod(result)
		}
	}
	return result, nil
}

type Loader struct {
	workspace *Workspace
	path      string
}

func (u *Workspace) Open(app string, namespaces ...string) (config.Loader, error) {
	return u.openLoader(app, namespaces...)
}

func (u *Workspace) openLoader(app string, namespaces ...string) (*Loader, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	encodedPath, err := encodePath(append([]string{app}, namespaces...)...)
	if err != nil {
		return nil, err
	}
	return &Loader{workspace: u, path: encodedPath}, nil
}

func (u *Workspace) Explore(app string, namespaces ...string) (config.Explorer, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	encodedPath, err := encodePath(append([]string{app}, namespaces...)...)
	if err != nil {
		return nil, err
	}
	return &explorator{workspace: u, path: encodedPath, base: append([]string(nil), namespaces...)}, nil
}

func (u *Workspace) ParsePath(value string) (config.ParsedPath, error) {
	return config.DefaultParsePath(value)
}

func (u *Workspace) Close() error { return nil }

type atomicDescriptor struct {
	config.AtomicDescriptorBase
	etag string
}

type propfindResponse struct {
	Href     string         `xml:"href"`
	Propstat []propfindStat `xml:"propstat"`
}

type propfindStat struct {
	Status string        `xml:"status"`
	Prop   propfindProps `xml:"prop"`
}

type propfindProps struct {
	ResourceType propfindResourceType `xml:"resourcetype"`
}

type propfindResourceType struct {
	Collection *struct{} `xml:"collection"`
}

type propfindMultiStatus struct {
	Responses []propfindResponse `xml:"response"`
}

type entry struct {
	name       string
	collection bool
}

func endpointURL(endpoint Endpoint, relative string) url.URL {
	result := *endpoint.URL
	result.Path = appendPath(result.Path, relative)
	result.RawPath = ""
	return result
}

func endpointRequest(endpoint Endpoint, method, relative string, body io.Reader, headers http.Header) (*http.Response, error) {
	requestURL := endpointURL(endpoint, relative)
	req, err := http.NewRequest(method, requestURL.String(), body)
	if err != nil {
		return nil, err
	}
	if headers != nil {
		req.Header = headers
	}
	if err := endpoint.Request.Apply(req); err != nil {
		return nil, err
	}
	timeout := endpoint.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	return (&http.Client{Timeout: timeout}).Do(req)
}

func responseError(resp *http.Response, conflictName string) error {
	message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound {
		return os.ErrNotExist
	}
	if resp.StatusCode == http.StatusPreconditionFailed {
		etag := resp.Header.Get("ETag")
		if conflictName != "" && strongETag(etag) {
			return &config.ConflictError{Current: &atomicDescriptor{
				AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: config.Key(conflictName)},
				etag:                 etag,
			}}
		}
		return config.ErrConflict
	}
	return fmt.Errorf("request returned status code %d - %s: %s", resp.StatusCode, resp.Status, strings.TrimSpace(string(message)))
}

func WriteEndpoint(endpoint Endpoint, upath string, data []byte) error {
	_, err := writeEndpoint(endpoint, upath, data, nil, "")
	return err
}

func writeEndpoint(endpoint Endpoint, upath string, data []byte, headers http.Header, conflictName string) (string, error) {
	resp, err := endpointRequest(endpoint, http.MethodPut, upath, bytes.NewReader(data), headers)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		_, err = io.Copy(io.Discard, resp.Body)
		return resp.Header.Get("ETag"), err
	default:
		if resp.StatusCode == http.StatusConflict {
			return "", errMissingCollection
		}
		return "", responseError(resp, conflictName)
	}
}

var errMissingCollection = fmt.Errorf("WebDAV collection does not exist")

func ReadEndpoint(endpoint Endpoint, upath string) ([]byte, error) {
	data, _, err := readEndpoint(endpoint, upath)
	return data, err
}

func readEndpoint(endpoint Endpoint, upath string) ([]byte, string, error) {
	resp, err := endpointRequest(endpoint, http.MethodGet, upath, nil, nil)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", responseError(resp, "")
	}
	data, err := io.ReadAll(resp.Body)
	return data, resp.Header.Get("ETag"), err
}

func deleteEndpoint(endpoint Endpoint, upath string, headers http.Header, conflictName string) error {
	resp, err := endpointRequest(endpoint, http.MethodDelete, upath, nil, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent:
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	default:
		return responseError(resp, conflictName)
	}
}

func ensureCollections(endpoint Endpoint, relative string) error {
	parts := strings.Split(strings.Trim(relative, "/"), "/")
	for index := range parts {
		collection := strings.Join(parts[:index+1], "/")
		resp, err := endpointRequest(endpoint, "MKCOL", collection, nil, nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusMethodNotAllowed {
			err = responseError(resp, "")
		}
		resp.Body.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func propfindEndpoint(endpoint Endpoint, upath string) ([]entry, error) {
	body := strings.NewReader(`<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:"><prop><resourcetype/></prop></propfind>`)
	resp, err := endpointRequest(endpoint, "PROPFIND", upath, body, http.Header{"Depth": []string{"1"}, "Content-Type": []string{"application/xml"}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, responseError(resp, "")
	}
	var multi propfindMultiStatus
	if err := xml.NewDecoder(resp.Body).Decode(&multi); err != nil {
		return nil, err
	}
	requestPath := strings.TrimSuffix(endpointURL(endpoint, upath).Path, "/")
	entries := make([]entry, 0, len(multi.Responses))
	for _, item := range multi.Responses {
		parsed, err := url.Parse(item.Href)
		if err != nil {
			return nil, err
		}
		itemPath := strings.TrimSuffix(parsed.Path, "/")
		if itemPath == requestPath {
			continue
		}
		physical := path.Base(itemPath)
		logical, err := config.DefaultKeyCodec().Decode(physical)
		if err != nil {
			return nil, err
		}
		collection := false
		for _, stat := range item.Propstat {
			if strings.Contains(stat.Status, " 200 ") && stat.Prop.ResourceType.Collection != nil {
				collection = true
			}
		}
		entries = append(entries, entry{name: logical, collection: collection})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	return entries, nil
}

func (u *Workspace) listEntries(encodedPath string) ([]entry, error) {
	var failures []error
	notFound := 0
	for _, endpoint := range u.endpoints {
		entries, err := propfindEndpoint(endpoint, encodedPath)
		if err == nil {
			return entries, nil
		}
		if os.IsNotExist(err) {
			notFound++
		}
		failures = append(failures, err)
	}
	if notFound == len(u.endpoints) {
		return nil, nil
	}
	return nil, multierror.New(failures)
}

func (r *Loader) List(mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	entries, err := r.workspace.listEntries(r.path)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.collection {
			keys = append(keys, entry.name)
		}
	}
	return opts.FinalizeKeys(r.Read, keys, 0)
}

func (r *Loader) Read(desc config.Descriptor) (config.Descriptor, []byte, error) {
	name := desc.Key()
	atomic := config.IsAtomic(desc)
	if atomic && (!r.workspace.atomic || len(r.workspace.endpoints) != 1) {
		return nil, nil, config.ErrAtomicUnsupported
	}
	encodedName, err := encodePath(name)
	if err != nil {
		return nil, nil, err
	}
	objectPath := appendPath(r.path, encodedName)
	errs := []error{}
	for _, endpoint := range r.workspace.endpoints {
		data, etag, err := readEndpoint(endpoint, objectPath)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		result := config.Descriptor(config.Key(name))
		if atomic {
			if !strongETag(etag) {
				return nil, nil, config.ErrAtomicUnsupported
			}
			result = &atomicDescriptor{
				AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: config.Key(name)},
				etag:                 etag,
			}
		}
		return result, data, nil
	}
	return nil, nil, multierror.New(errs)
}

func strongETag(etag string) bool {
	etag = strings.TrimSpace(etag)
	return etag != "" && !strings.HasPrefix(strings.ToUpper(etag), "W/")
}

func (r *Loader) Write(desc config.Descriptor, data []byte) (config.Descriptor, error) {
	observed, hasObservation := desc.(*atomicDescriptor)
	atomicDesc, atomic := desc.(config.AtomicDescriptor)
	headers := http.Header{}
	if hasObservation {
		headers.Set("If-Match", observed.etag)
	} else if atomic {
		headers.Set("If-None-Match", "*")
	}
	name := desc.Key()
	if atomic && (!r.workspace.atomic || len(r.workspace.endpoints) != 1) {
		return nil, config.ErrAtomicUnsupported
	}
	encodedName, err := encodePath(name)
	if err != nil {
		return nil, err
	}
	objectPath := appendPath(r.path, encodedName)
	errs := []error{}
	var writtenETag string
	for _, endpoint := range r.workspace.endpoints {
		etag, err := writeEndpoint(endpoint, objectPath, data, headers, name)
		if errors.Is(err, errMissingCollection) {
			if err = ensureCollections(endpoint, r.path); err == nil {
				etag, err = writeEndpoint(endpoint, objectPath, data, headers, name)
			}
		}
		if headers.Get("If-Match") != "" && errors.Is(err, os.ErrNotExist) {
			err = config.ErrConflict
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		writtenETag = etag
	}
	if err := multierror.New(errs); err != nil {
		return nil, err
	}
	if r.workspace.atomic && len(r.workspace.endpoints) == 1 && strongETag(writtenETag) {
		base := desc
		if atomic {
			base = atomicDesc.Unwrap()
		}
		return &atomicDescriptor{
			AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: base},
			etag:                 writtenETag,
		}, nil
	}
	if atomic {
		return nil, config.ErrAtomicWriteUnobserved
	}
	return desc, nil
}

func (r *Loader) Delete(desc config.Descriptor) error {
	observed, hasObservation := desc.(*atomicDescriptor)
	atomic := config.IsAtomic(desc)
	headers := http.Header{}
	if hasObservation {
		headers.Set("If-Match", observed.etag)
	}
	if atomic && (!r.workspace.atomic || len(r.workspace.endpoints) != 1) {
		return config.ErrAtomicUnsupported
	}
	if atomic && !hasObservation {
		return config.ErrInvalidAtomicDescriptor
	}
	encodedName, err := encodePath(desc.Key())
	if err != nil {
		return err
	}
	objectPath := appendPath(r.path, encodedName)
	failures := []error{}
	for _, endpoint := range r.workspace.endpoints {
		err := deleteEndpoint(endpoint, objectPath, headers, desc.Key())
		if atomic && errors.Is(err, os.ErrNotExist) {
			err = config.ErrConflict
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
	}
	return multierror.New(failures)
}

func (r *Loader) Close() error { return nil }

type explorator struct {
	workspace *Workspace
	path      string
	base      []string
}

func (e *explorator) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if opts.Unmarshal != nil || opts.Data != nil {
		return nil, fmt.Errorf("namespace list does not support data")
	}
	entries, err := e.workspace.listEntries(e.path)
	if err != nil {
		return nil, err
	}
	children := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.collection {
			children = append(children, entry.name)
		}
	}
	return opts.Finalize(nil, config.SortedNamespaceDescriptors(e.base, children), 0)
}

func (e *explorator) Delete(desc config.Descriptor) error {
	components := config.NamespacePathFromDescriptor(e.base, desc)
	if len(components) == 0 {
		return fmt.Errorf("namespace descriptor is required")
	}
	encoded, err := encodePath(components[len(e.base):]...)
	if err != nil {
		return err
	}
	target := appendPath(e.path, encoded)
	failures := []error{}
	for _, endpoint := range e.workspace.endpoints {
		if err := deleteEndpoint(endpoint, target, nil, ""); err != nil {
			failures = append(failures, err)
		}
	}
	return multierror.New(failures)
}

func (e *explorator) Close() error { return nil }

func encodePath(components ...string) (string, error) {
	codec := config.DefaultKeyCodec()
	encoded := make([]string, len(components))
	for i, component := range components {
		value, err := codec.Encode(component)
		if err != nil {
			return "", fmt.Errorf("encode WebDAV path component %d: %w", i, err)
		}
		// URL path processors may normalize exact dot segments even when no
		// logical slash was present, so keep their physical form unambiguous.
		switch value {
		case ".":
			value = "%2E"
		case "..":
			value = "%2E%2E"
		}
		encoded[i] = value
	}
	return strings.Join(encoded, "/"), nil
}

func appendPath(base string, relative string) string {
	if relative == "" {
		return base
	}
	left := strings.TrimRight(base, "/")
	right := strings.TrimLeft(relative, "/")
	if left == "" {
		if strings.HasPrefix(base, "/") {
			return "/" + right
		}
		return right
	}
	return left + "/" + right
}
