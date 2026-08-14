package cryptstore

import (
	"errors"
	"fmt"
	"io"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
)

// WrapStreamLoader wraps a blob stream loader with key/value encryption.
func WrapStreamLoader(loader blob.StreamLoader, mods ...Modifier) (blob.StreamLoader, error) {
	return NewStreamLoader(loader, mods...)
}

// WrapStreamWorkspace wraps a blob stream workspace with key/value encryption.
func WrapStreamWorkspace(workspace blob.StreamWorkspace, mods ...Modifier) (blob.StreamWorkspace, error) {
	return NewStreamWorkspace(workspace, mods...)
}

// NewStreamLoader wraps a blob stream loader with key and value encryption.
//
// The returned writer is not seekable. ServeStore users that need metadata
// should use blob.SidecarLayout, or blob.NewHeaderLayout with NewPayloadCodec
// when a single object with a cleartext header and encrypted payload is
// required.
func NewStreamLoader(loader blob.StreamLoader, mods ...Modifier) (blob.StreamLoader, error) {
	if loader == nil {
		return nil, fmt.Errorf("loader is required")
	}
	opts, err := newValidatedOptions(options.ValidateStream, mods...)
	if err != nil {
		return nil, err
	}
	return &streamLoaderWrap{loader: loader, options: opts}, nil
}

// NewStreamWorkspace wraps a blob stream workspace with key/value encryption.
func NewStreamWorkspace(workspace blob.StreamWorkspace, mods ...Modifier) (blob.StreamWorkspace, error) {
	if workspace == nil {
		return nil, fmt.Errorf("workspace is required")
	}
	opts, err := newValidatedOptions(options.ValidateStream, mods...)
	if err != nil {
		return nil, err
	}
	return &streamWorkspaceWrap{workspace: workspace, options: opts}, nil
}

type streamLoaderWrap struct {
	loader blob.StreamLoader
	options
}

type nonCommittingWriteCloser struct {
	io.Writer
}

func (nonCommittingWriteCloser) Close() error {
	return nil
}

type encryptedStreamWriter struct {
	payload    io.WriteCloser
	underlying config.StreamWriter
}

func (w *encryptedStreamWriter) Write(data []byte) (int, error) {
	return w.payload.Write(data)
}

func (w *encryptedStreamWriter) Commit() error {
	if err := w.payload.Close(); err != nil {
		return errors.Join(err, w.underlying.Abort())
	}
	return w.underlying.Commit()
}

func (w *encryptedStreamWriter) Abort() error {
	return errors.Join(w.payload.Close(), w.underlying.Abort())
}

func (w *streamLoaderWrap) List(mods ...config.ListModifier) ([]string, error) {
	read := func(desc config.Descriptor) (config.Descriptor, []byte, error) {
		if config.IsAtomic(desc) {
			return nil, nil, config.ErrAtomicUnsupported
		}
		data, err := w.Read(desc.Key())
		if err != nil {
			return nil, nil, err
		}
		return config.Key(desc.Key()), data, nil
	}
	return listDecodedKeys(read, w.loader.List, w.keyCodec, mods...)
}

func (w *streamLoaderWrap) Read(name string) ([]byte, error) {
	reader, err := w.Reader(name)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func (w *streamLoaderWrap) Reader(name string) (io.ReadCloser, error) {
	encoded, err := w.keyCodec.Encode(name)
	if err != nil {
		return nil, err
	}
	reader, err := w.loader.Reader(encoded)
	if err != nil {
		return nil, err
	}
	wrapped, err := w.streamEncoder.WrapReader(reader, []byte(encoded))
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	return wrapped, nil
}

func (w *streamLoaderWrap) Write(name string, data []byte) error {
	writer, err := w.Writer(name)
	if err != nil {
		return err
	}
	if _, err := writer.Write(data); err != nil {
		return errors.Join(err, writer.Abort())
	}
	return writer.Commit()
}

func (w *streamLoaderWrap) Writer(name string) (config.StreamWriter, error) {
	encoded, err := w.keyCodec.Encode(name)
	if err != nil {
		return nil, err
	}
	writer, err := w.loader.Writer(encoded)
	if err != nil {
		return nil, err
	}
	wrapped, err := w.streamEncoder.WrapWriter(
		nonCommittingWriteCloser{Writer: writer},
		[]byte(encoded),
	)
	if err != nil {
		return nil, errors.Join(err, writer.Abort())
	}
	return &encryptedStreamWriter{payload: wrapped, underlying: writer}, nil
}

func (w *streamLoaderWrap) Delete(name string) error {
	encoded, err := w.keyCodec.Encode(name)
	if err != nil {
		return err
	}
	return w.loader.Delete(encoded)
}

func (w *streamLoaderWrap) Close() error {
	return w.loader.Close()
}

type streamWorkspaceWrap struct {
	workspace blob.StreamWorkspace
	options
}

func (w *streamWorkspaceWrap) Open(name string, namespace ...string) (blob.StreamLoader, error) {
	if err := config.ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	loader, err := w.workspace.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	return &streamLoaderWrap{loader: loader, options: w.options}, nil
}

func (w *streamWorkspaceWrap) Close() error {
	return w.workspace.Close()
}
