package blob

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"

	"github.com/ccontavalli/enkit/lib/config"
)

func ignoreNotExist(err error) error {
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func statFromMetadata(read func(any) error) (Stat, error) {
	var state serveObjectMetadata
	if err := read(&state); err != nil {
		return Stat{}, err
	}
	return state.Stat, nil
}

type nonClosingWriteCloser struct {
	io.Writer
}

func (nonClosingWriteCloser) Close() error {
	return nil
}

type streamLayout struct {
	loader StreamLoader
}

// NewStreamLayout adapts a StreamLoader as a payload-only ObjectLayout.
//
// The payload bytes are stored exactly as the underlying StreamLoader stores
// them. Object metadata is not stored, and Stat and Metadata return
// ErrMetadataUnsupported.
//
// Use this layout when existing objects are raw payload files, when metadata is
// unnecessary, or when metadata is managed through an independent system. This
// layout works with seekable and non-seekable StreamLoader implementations.
// To transform payload bytes, wrap loader before passing it to NewStreamLayout.
func NewStreamLayout(loader StreamLoader) (ObjectLayout, error) {
	if loader == nil {
		return nil, fmt.Errorf("stream loader is required")
	}
	return &streamLayout{loader: loader}, nil
}

func listLayout(loader StreamLoader, mods ...ListModifier) ([]string, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	configMods := []config.ListModifier{}
	if opts.Key != nil {
		configMods = append(configMods, config.WithKey(func(desc config.Descriptor, _ []byte) error {
			return opts.Key(desc, nil)
		}))
	}
	keys, err := loader.List(configMods...)
	if err != nil {
		return nil, err
	}
	return opts.FinalizeKeys(keys)
}

func (l *streamLayout) List(mods ...ListModifier) ([]string, error) {
	return listLayout(l.loader, mods...)
}

func (l *streamLayout) Reader(key string) (ObjectReader, error) {
	raw, err := l.loader.Reader(key)
	if err != nil {
		return nil, err
	}
	return &streamObjectReader{payload: raw}, nil
}

func (l *streamLayout) Writer(key string) (ObjectWriter, error) {
	raw, err := l.loader.Writer(key)
	if err != nil {
		return nil, err
	}
	return &streamObjectWriter{layout: l, key: key, payload: raw}, nil
}

func (l *streamLayout) Stat(string) (Stat, error) {
	return Stat{}, ErrMetadataUnsupported
}

func (l *streamLayout) Delete(key string) error {
	return l.loader.Delete(key)
}

func (l *streamLayout) Close() error {
	return l.loader.Close()
}

type streamObjectReader struct {
	payload io.ReadCloser
}

func (r *streamObjectReader) Payload() io.Reader { return r.payload }

func (*streamObjectReader) Metadata(any) error { return ErrMetadataUnsupported }

func (r *streamObjectReader) Close() error {
	return r.payload.Close()
}

type streamObjectWriter struct {
	layout  *streamLayout
	key     string
	payload io.WriteCloser
}

func (w *streamObjectWriter) Payload() io.Writer {
	return w.payload
}

func (*streamObjectWriter) Metadata(any) error { return ErrMetadataUnsupported }

func (w *streamObjectWriter) Commit() error {
	return w.payload.Close()
}

func (w *streamObjectWriter) Abort() error {
	return errors.Join(w.payload.Close(), ignoreNotExist(w.layout.loader.Delete(w.key)))
}

type headerLayout struct {
	loader       StreamLoader
	payloadCodec PayloadCodec
}

// NewHeaderLayout stores metadata and payload in one object.
//
// Each object starts with a fixed-size JSON metadata header followed by the
// payload. Readers hide the header and expose only payload bytes from Payload.
// Metadata is bounded by the header size and remains readable without opening
// the payload.
//
// The underlying writer must implement io.WriteSeeker so the header can be
// reserved before writing the payload and filled in during Commit. This makes
// the layout suitable for file-like backends and unsuitable for append-only or
// purely streaming writers.
//
// If payloadCodec is non-nil, only the payload after the header is wrapped.
// Header metadata remains cleartext.
func NewHeaderLayout(loader StreamLoader, payloadCodec PayloadCodec) (ObjectLayout, error) {
	if loader == nil {
		return nil, fmt.Errorf("stream loader is required")
	}
	return &headerLayout{loader: loader, payloadCodec: payloadCodec}, nil
}

func (l *headerLayout) List(mods ...ListModifier) ([]string, error) {
	return listLayout(l.loader, mods...)
}

func (l *headerLayout) Reader(key string) (ObjectReader, error) {
	raw, err := l.loader.Reader(key)
	if err != nil {
		return nil, err
	}
	header, err := readHeaderRaw(raw)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	payload := io.ReadCloser(raw)
	if rsc, ok := raw.(readSeekCloser); ok {
		// Preserve seek support for API users, such as HTTP range downloads.
		// readHeaderRaw already consumed the header, so future seeks are made
		// relative to the payload rather than the physical object.
		payload = &offsetReadSeeker{r: rsc, offset: headerSize}
	}
	if l.payloadCodec != nil {
		wrapped, err := l.payloadCodec.WrapReader(key, payload)
		if err != nil {
			_ = payload.Close()
			return nil, err
		}
		payload = wrapped
	}
	return &headerObjectReader{payload: payload, header: header}, nil
}

func (l *headerLayout) Writer(key string) (ObjectWriter, error) {
	raw, err := l.loader.Writer(key)
	if err != nil {
		return nil, err
	}
	wsc, ok := raw.(writeSeekCloser)
	if !ok {
		return nil, fmt.Errorf("header layout requires a seekable writer")
	}
	if _, err := wsc.Seek(headerSize, io.SeekStart); err != nil {
		return nil, err
	}
	// Payload writes go to the same physical object as raw, but payload.Close
	// must not close raw. Commit first closes payload to flush any payload codec,
	// then seeks raw back to write the header, and only then closes raw to publish.
	payload := io.WriteCloser(nonClosingWriteCloser{Writer: wsc})
	if l.payloadCodec != nil {
		wrapped, err := l.payloadCodec.WrapWriter(key, payload)
		if err != nil {
			return nil, err
		}
		payload = wrapped
	}
	return &headerObjectWriter{loader: l.loader, key: key, raw: wsc, payload: payload}, nil
}

func (l *headerLayout) Stat(key string) (Stat, error) {
	raw, err := l.loader.Reader(key)
	if err != nil {
		return Stat{}, err
	}
	defer raw.Close()
	header, err := readHeaderRaw(raw)
	if err != nil {
		return Stat{}, err
	}
	return statFromMetadata(func(metadata any) error {
		return decodeHeader(header, metadata)
	})
}

func (l *headerLayout) Delete(key string) error {
	return l.loader.Delete(key)
}

func (l *headerLayout) Close() error {
	return l.loader.Close()
}

type headerObjectReader struct {
	payload io.ReadCloser
	header  []byte
}

func (r *headerObjectReader) Payload() io.Reader { return r.payload }

func (r *headerObjectReader) Metadata(metadata any) error {
	return decodeHeader(r.header, metadata)
}

func (r *headerObjectReader) Close() error {
	return r.payload.Close()
}

type headerObjectWriter struct {
	loader  StreamLoader
	key     string
	raw     writeSeekCloser
	payload io.WriteCloser
	// encodedHeader snapshots Metadata input at call time. nil means Metadata
	// was not called, so Commit writes an empty metadata header.
	encodedHeader []byte
}

func (w *headerObjectWriter) Payload() io.Writer {
	return w.payload
}

func (w *headerObjectWriter) Metadata(metadata any) error {
	header, err := encodeHeader(metadata)
	if err != nil {
		return err
	}
	w.encodedHeader = header
	return nil
}

func (w *headerObjectWriter) Commit() error {
	header := w.encodedHeader
	if header == nil {
		var err error
		header, err = encodeHeader(nil)
		if err != nil {
			return err
		}
	}
	if err := w.payload.Close(); err != nil {
		return err
	}
	if _, err := w.raw.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := w.raw.Write(header); err != nil {
		return err
	}
	if err := w.raw.Close(); err != nil {
		return err
	}
	return nil
}

func (w *headerObjectWriter) Abort() error {
	return errors.Join(
		w.payload.Close(),
		w.raw.Close(),
		ignoreNotExist(w.loader.Delete(w.key)),
	)
}

type sidecarLayout struct {
	payload  StreamLoader
	metadata config.Store
}

// NewSidecarLayout stores payload and metadata separately.
//
// Payload bytes are stored through payload using the object key. Metadata is
// marshaled through metadata using the same key. The metadata store controls the
// metadata encoding, persistence, and size limits.
//
// Use this layout when payload storage is non-seekable, metadata should live in
// a database or a different backend, or metadata should not consume bytes in the
// payload object. List returns keys from the payload loader only.
//
// If payload and metadata share one backing store, pass separate namespaces or
// otherwise isolate the metadata store. Otherwise metadata records may appear as
// payload objects in List results, depending on the backing implementation.
// To transform payload bytes, wrap payload before passing it to NewSidecarLayout.
func NewSidecarLayout(payload StreamLoader, metadata config.Store) (ObjectLayout, error) {
	if payload == nil {
		return nil, fmt.Errorf("payload stream loader is required")
	}
	if metadata == nil {
		return nil, fmt.Errorf("metadata store is required")
	}
	return &sidecarLayout{payload: payload, metadata: metadata}, nil
}

func (l *sidecarLayout) List(mods ...ListModifier) ([]string, error) {
	return listLayout(l.payload, mods...)
}

func (l *sidecarLayout) Reader(key string) (ObjectReader, error) {
	raw, err := l.payload.Reader(key)
	if err != nil {
		return nil, err
	}
	return &sidecarObjectReader{metadata: l.metadata, key: key, payload: raw}, nil
}

func (l *sidecarLayout) Writer(key string) (ObjectWriter, error) {
	raw, err := l.payload.Writer(key)
	if err != nil {
		return nil, err
	}
	return &sidecarObjectWriter{payloadStore: l.payload, metadataStore: l.metadata, key: key, payload: raw}, nil
}

func (l *sidecarLayout) Stat(key string) (Stat, error) {
	return statFromMetadata(func(metadata any) error {
		_, err := l.metadata.Unmarshal(Key(key), metadata)
		return err
	})
}

func (l *sidecarLayout) Delete(key string) error {
	if err := l.payload.Delete(key); err != nil {
		return err
	}
	return ignoreNotExist(l.metadata.Delete(Key(key)))
}

func (l *sidecarLayout) Close() error {
	return errors.Join(l.payload.Close(), l.metadata.Close())
}

type sidecarObjectReader struct {
	metadata config.Store
	key      string
	payload  io.ReadCloser
}

func (r *sidecarObjectReader) Payload() io.Reader {
	return r.payload
}

func (r *sidecarObjectReader) Metadata(metadata any) error {
	_, err := r.metadata.Unmarshal(Key(r.key), metadata)
	return err
}

func (r *sidecarObjectReader) Close() error {
	return r.payload.Close()
}

type sidecarObjectWriter struct {
	payloadStore  StreamLoader
	metadataStore config.Store
	key           string
	payload       io.WriteCloser
	metadata      any
}

func (w *sidecarObjectWriter) Payload() io.Writer {
	return w.payload
}

func (w *sidecarObjectWriter) Metadata(metadata any) error {
	w.metadata = metadata
	return nil
}

func (w *sidecarObjectWriter) Commit() error {
	if err := w.payload.Close(); err != nil {
		return errors.Join(err, ignoreNotExist(w.payloadStore.Delete(w.key)))
	}
	if w.metadata != nil {
		// Sidecar writes span two stores. There is no cross-store transaction, so
		// publish metadata only after payload succeeds, then roll back the payload
		// if metadata publication fails.
		if err := w.metadataStore.Marshal(Key(w.key), w.metadata); err != nil {
			return errors.Join(
				err,
				ignoreNotExist(w.payloadStore.Delete(w.key)),
				ignoreNotExist(w.metadataStore.Delete(Key(w.key))),
			)
		}
	}
	return nil
}

func (w *sidecarObjectWriter) Abort() error {
	return errors.Join(
		w.payload.Close(),
		ignoreNotExist(w.payloadStore.Delete(w.key)),
		ignoreNotExist(w.metadataStore.Delete(Key(w.key))),
	)
}

type streamLayoutWorkspace struct {
	mu        sync.Mutex
	workspace StreamWorkspace
}

// NewStreamLayoutWorkspace adapts a StreamWorkspace into an ObjectWorkspace
// whose opened layouts use NewStreamLayout.
func NewStreamLayoutWorkspace(workspace StreamWorkspace) ObjectWorkspace {
	return &streamLayoutWorkspace{workspace: workspace}
}

func (w *streamLayoutWorkspace) Open(name string, namespace ...string) (ObjectLayout, error) {
	if err := config.ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.workspace == nil {
		return nil, fs.ErrClosed
	}
	loader, err := w.workspace.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	layout, err := NewStreamLayout(loader)
	if err != nil {
		_ = loader.Close()
		return nil, err
	}
	return layout, nil
}

func (w *streamLayoutWorkspace) Close() error {
	w.mu.Lock()
	workspace := w.workspace
	w.workspace = nil
	w.mu.Unlock()
	if workspace == nil {
		return nil
	}
	return workspace.Close()
}

type headerLayoutWorkspace struct {
	mu           sync.Mutex
	workspace    StreamWorkspace
	payloadCodec PayloadCodec
}

// NewHeaderLayoutWorkspace adapts a StreamWorkspace into an ObjectWorkspace
// whose opened layouts use NewHeaderLayout.
func NewHeaderLayoutWorkspace(workspace StreamWorkspace, payloadCodec PayloadCodec) ObjectWorkspace {
	return &headerLayoutWorkspace{workspace: workspace, payloadCodec: payloadCodec}
}

func (w *headerLayoutWorkspace) Open(name string, namespace ...string) (ObjectLayout, error) {
	if err := config.ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.workspace == nil {
		return nil, fs.ErrClosed
	}
	loader, err := w.workspace.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	layout, err := NewHeaderLayout(loader, w.payloadCodec)
	if err != nil {
		_ = loader.Close()
		return nil, err
	}
	return layout, nil
}

func (w *headerLayoutWorkspace) Close() error {
	w.mu.Lock()
	workspace := w.workspace
	w.workspace = nil
	w.mu.Unlock()
	if workspace == nil {
		return nil
	}
	return workspace.Close()
}

type sidecarLayoutWorkspace struct {
	mu       sync.Mutex
	payload  StreamWorkspace
	metadata config.StoreWorkspace
}

// NewSidecarLayoutWorkspace adapts payload and metadata workspaces into an
// ObjectWorkspace whose opened layouts use NewSidecarLayout.
//
// If both workspaces share the same backing storage, they should use distinct
// namespaces or otherwise isolate payload objects from metadata records.
func NewSidecarLayoutWorkspace(payload StreamWorkspace, metadata config.StoreWorkspace) ObjectWorkspace {
	return &sidecarLayoutWorkspace{payload: payload, metadata: metadata}
}

func (w *sidecarLayoutWorkspace) Open(name string, namespace ...string) (ObjectLayout, error) {
	if err := config.ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.payload == nil || w.metadata == nil {
		return nil, fs.ErrClosed
	}
	payload, err := w.payload.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	metadata, err := w.metadata.Open(name, namespace...)
	if err != nil {
		_ = payload.Close()
		return nil, err
	}
	layout, err := NewSidecarLayout(payload, metadata)
	if err != nil {
		_ = payload.Close()
		_ = metadata.Close()
		return nil, err
	}
	return layout, nil
}

func (w *sidecarLayoutWorkspace) Close() error {
	w.mu.Lock()
	payload := w.payload
	metadata := w.metadata
	w.payload = nil
	w.metadata = nil
	w.mu.Unlock()
	var err error
	if payload != nil {
		err = errors.Join(err, payload.Close())
	}
	if metadata != nil {
		err = errors.Join(err, metadata.Close())
	}
	return err
}
