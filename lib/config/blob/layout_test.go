package blob

import (
	"errors"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/config/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type layoutTestMetadata struct {
	Name string `json:"name,omitempty"`
	Rank int    `json:"rank,omitempty"`
}

func TestStreamLayoutListWithKey(t *testing.T) {
	loader := memory.Open()
	require.NoError(t, loader.Write("one", []byte("first")))
	require.NoError(t, loader.Write("two", []byte("second")))
	layout, err := NewStreamLayout(loader)
	require.NoError(t, err)
	var keys []string

	listed, err := layout.List(WithKey(func(desc Descriptor, _ []byte) error {
		keys = append(keys, desc.Key())
		return nil
	}))

	require.NoError(t, err)
	assert.NotNil(t, listed)
	assert.Empty(t, listed)
	assert.ElementsMatch(t, []string{"one", "two"}, keys)
}

func ExampleNewStreamLayout() {
	raw := memory.Open()
	layout, err := NewStreamLayout(raw)
	if err != nil {
		panic(err)
	}

	writer, err := layout.Writer("item")
	if err != nil {
		panic(err)
	}
	payload := writer.Payload()
	if _, err := io.WriteString(payload, "payload only"); err != nil {
		panic(err)
	}
	if err := writer.Commit(); err != nil {
		panic(err)
	}

	reader, err := layout.Reader("item")
	if err != nil {
		panic(err)
	}
	payloadReader := reader.Payload()
	data, err := io.ReadAll(payloadReader)
	if err != nil {
		panic(err)
	}
	if err := reader.Close(); err != nil {
		panic(err)
	}
	_, err = layout.Stat("item")

	fmt.Println("payload:", string(data))
	fmt.Println("metadata unsupported:", errors.Is(err, ErrMetadataUnsupported))

	// Output:
	// payload: payload only
	// metadata unsupported: true
}

func ExampleNewHeaderLayout() {
	raw := memory.Open()
	layout, err := NewHeaderLayout(raw, nil)
	if err != nil {
		panic(err)
	}

	writer, err := layout.Writer("item")
	if err != nil {
		panic(err)
	}
	payload := writer.Payload()
	if _, err := io.WriteString(payload, "inline metadata"); err != nil {
		panic(err)
	}
	if err := writer.Metadata(&Metadata{
		Filename:    "item.txt",
		ContentType: "text/plain",
	}); err != nil {
		panic(err)
	}
	if err := writer.Commit(); err != nil {
		panic(err)
	}

	reader, err := layout.Reader("item")
	if err != nil {
		panic(err)
	}
	var metadata Metadata
	if err := reader.Metadata(&metadata); err != nil {
		panic(err)
	}
	payloadReader := reader.Payload()
	data, err := io.ReadAll(payloadReader)
	if err != nil {
		panic(err)
	}
	if err := reader.Close(); err != nil {
		panic(err)
	}

	fmt.Println("payload:", string(data))
	fmt.Println("filename:", metadata.Filename)
	fmt.Println("content type:", metadata.ContentType)

	// Output:
	// payload: inline metadata
	// filename: item.txt
	// content type: text/plain
}

func ExampleNewSidecarLayout() {
	payloadStore := memory.Open()
	metadataStore := config.OpenSimple(memory.Open(), marshal.Json)
	layout, err := NewSidecarLayout(payloadStore, metadataStore)
	if err != nil {
		panic(err)
	}

	writer, err := layout.Writer("item")
	if err != nil {
		panic(err)
	}
	payload := writer.Payload()
	if _, err := io.WriteString(payload, "separate metadata"); err != nil {
		panic(err)
	}
	if err := writer.Metadata(&Metadata{
		Filename:    "item.txt",
		ContentType: "text/plain",
	}); err != nil {
		panic(err)
	}
	if err := writer.Commit(); err != nil {
		panic(err)
	}

	reader, err := layout.Reader("item")
	if err != nil {
		panic(err)
	}
	var metadata Metadata
	if err := reader.Metadata(&metadata); err != nil {
		panic(err)
	}
	payloadReader := reader.Payload()
	data, err := io.ReadAll(payloadReader)
	if err != nil {
		panic(err)
	}
	if err := reader.Close(); err != nil {
		panic(err)
	}

	fmt.Println("payload:", string(data))
	fmt.Println("filename:", metadata.Filename)
	fmt.Println("content type:", metadata.ContentType)

	// Output:
	// payload: separate metadata
	// filename: item.txt
	// content type: text/plain
}

func TestStreamLayoutPayloadOnly(t *testing.T) {
	raw := memory.Open()
	layout, err := NewStreamLayout(raw)
	require.NoError(t, err)

	writer, err := layout.Writer("item")
	require.NoError(t, err)
	payload := writer.Payload()
	_, err = payload.Write([]byte("hello"))
	require.NoError(t, err)
	require.ErrorIs(t, writer.Metadata(&layoutTestMetadata{}), ErrMetadataUnsupported)
	require.NoError(t, writer.Commit())

	_, err = layout.Stat("item")
	require.ErrorIs(t, err, ErrMetadataUnsupported)

	reader, err := layout.Reader("item")
	require.NoError(t, err)
	require.ErrorIs(t, reader.Metadata(&layoutTestMetadata{}), ErrMetadataUnsupported)
	payloadReader := reader.Payload()
	data, err := io.ReadAll(payloadReader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, "hello", string(data))
}

func TestHeaderLayoutRoundTripsArbitraryMetadata(t *testing.T) {
	raw := memory.Open()
	layout, err := NewHeaderLayout(raw, nil)
	require.NoError(t, err)

	writer, err := layout.Writer("item")
	require.NoError(t, err)
	payload := writer.Payload()
	_, err = payload.Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Metadata(&layoutTestMetadata{Name: "example", Rank: 7}))
	require.NoError(t, writer.Commit())

	stored, err := raw.Read("item")
	require.NoError(t, err)
	assert.NotEqual(t, "payload", string(stored[:len("payload")]))

	reader, err := layout.Reader("item")
	require.NoError(t, err)
	var metadata layoutTestMetadata
	require.NoError(t, reader.Metadata(&metadata))
	payloadReader := reader.Payload()
	data, err := io.ReadAll(payloadReader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, layoutTestMetadata{Name: "example", Rank: 7}, metadata)
	assert.Equal(t, "payload", string(data))
}

func TestHeaderLayoutPayloadCodecPreservesPayloadRelativeSeeks(t *testing.T) {
	raw := memory.Open()
	layout, err := NewHeaderLayout(raw, passThroughPayloadCodec{})
	require.NoError(t, err)

	writer, err := layout.Writer("item")
	require.NoError(t, err)
	_, err = writer.Payload().Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Commit())

	reader, err := layout.Reader("item")
	require.NoError(t, err)
	payloadReader := reader.Payload()
	seeker, ok := payloadReader.(io.ReadSeeker)
	require.True(t, ok, "payload should preserve seekability")

	pos, err := seeker.Seek(0, io.SeekStart)
	require.NoError(t, err)
	assert.Equal(t, int64(0), pos)
	data := make([]byte, len("payload"))
	_, err = io.ReadFull(payloadReader, data)
	require.NoError(t, err)
	assert.Equal(t, "payload", string(data))

	pos, err = seeker.Seek(3, io.SeekStart)
	require.NoError(t, err)
	assert.Equal(t, int64(3), pos)
	data = make([]byte, len("load"))
	_, err = io.ReadFull(payloadReader, data)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, "load", string(data))
}

func TestHeaderLayoutRejectsNonSeekableWriter(t *testing.T) {
	loader := &nonSeekableStreamLoader{}
	layout, err := NewHeaderLayout(loader, nil)
	require.NoError(t, err)
	writer, err := layout.Writer("item")
	assert.Nil(t, writer)
	assert.EqualError(t, err, "header layout requires a seekable writer")
	assert.False(t, loader.writer.closed)
}

func TestHeaderLayoutDoesNotCloseWriterWhenSeekFails(t *testing.T) {
	seekErr := errors.New("seek failed")
	loader := &seekFailingStreamLoader{err: seekErr}
	layout, err := NewHeaderLayout(loader, nil)
	require.NoError(t, err)
	writer, err := layout.Writer("item")
	assert.Nil(t, writer)
	assert.ErrorIs(t, err, seekErr)
	assert.False(t, loader.writer.closed)
}

func TestSidecarLayoutRoundTripsArbitraryMetadata(t *testing.T) {
	payload := memory.Open()
	metadata := config.OpenSimple(memory.Open(), marshal.Json)
	layout, err := NewSidecarLayout(payload, metadata)
	require.NoError(t, err)

	writer, err := layout.Writer("item")
	require.NoError(t, err)
	payloadWriter := writer.Payload()
	_, err = payloadWriter.Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Metadata(&layoutTestMetadata{Name: "sidecar", Rank: 3}))
	require.NoError(t, writer.Commit())

	reader, err := layout.Reader("item")
	require.NoError(t, err)
	var got layoutTestMetadata
	require.NoError(t, reader.Metadata(&got))
	payloadReader := reader.Payload()
	data, err := io.ReadAll(payloadReader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, layoutTestMetadata{Name: "sidecar", Rank: 3}, got)
	assert.Equal(t, "payload", string(data))

	require.NoError(t, layout.Delete("item"))
	_, err = payload.Read("item")
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestSidecarLayoutMissingMetadataReturnsNotExist(t *testing.T) {
	payload := memory.Open()
	metadata := config.OpenSimple(memory.Open(), marshal.Json)
	layout, err := NewSidecarLayout(payload, metadata)
	require.NoError(t, err)

	writer, err := layout.Writer("item")
	require.NoError(t, err)
	_, err = writer.Payload().Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Commit())

	reader, err := layout.Reader("item")
	require.NoError(t, err)
	var got layoutTestMetadata
	err = reader.Metadata(&got)
	require.NoError(t, reader.Close())
	require.ErrorIs(t, err, os.ErrNotExist)

	_, err = layout.Stat("item")
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestSidecarLayoutCommitRollsBackPayloadWhenMetadataFails(t *testing.T) {
	payload := memory.Open()
	metadata := &failingMarshalStore{
		Store: config.OpenSimple(memory.Open(), marshal.Json),
		err:   errors.New("metadata failed"),
	}
	layout, err := NewSidecarLayout(payload, metadata)
	require.NoError(t, err)

	writer, err := layout.Writer("item")
	require.NoError(t, err)
	_, err = writer.Payload().Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Metadata(&layoutTestMetadata{Name: "sidecar"}))

	err = writer.Commit()
	require.ErrorIs(t, err, metadata.err)
	_, err = payload.Read("item")
	require.ErrorIs(t, err, os.ErrNotExist)
	keys, err := payload.List()
	require.NoError(t, err)
	assert.Empty(t, keys)
}

func TestSidecarLayoutCommitDoesNotPublishMetadataWhenPayloadFails(t *testing.T) {
	payloadErr := errors.New("payload failed")
	payload := &closeFailingStreamLoader{err: payloadErr}
	metadata := &recordingMarshalStore{Store: config.OpenSimple(memory.Open(), marshal.Json)}
	layout, err := NewSidecarLayout(payload, metadata)
	require.NoError(t, err)

	writer, err := layout.Writer("item")
	require.NoError(t, err)
	_, err = writer.Payload().Write([]byte("payload"))
	require.NoError(t, err)
	require.NoError(t, writer.Metadata(&layoutTestMetadata{Name: "sidecar"}))

	err = writer.Commit()
	require.ErrorIs(t, err, payloadErr)
	var got layoutTestMetadata
	_, err = metadata.Unmarshal(Key("item"), &got)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Equal(t, []string{"item"}, payload.deleted)
	assert.Equal(t, 0, metadata.marshalCalls)
}

type passThroughPayloadCodec struct{}

func (passThroughPayloadCodec) WrapWriter(_ string, w io.WriteCloser) (io.WriteCloser, error) {
	return w, nil
}

func (passThroughPayloadCodec) WrapReader(_ string, r io.ReadCloser) (io.ReadCloser, error) {
	return r, nil
}

type nonSeekableStreamLoader struct {
	writer *discardWriteCloser
}

func (*nonSeekableStreamLoader) List(...config.ListModifier) ([]string, error) { return nil, nil }
func (*nonSeekableStreamLoader) Reader(string) (io.ReadCloser, error) {
	return io.NopCloser(nil), os.ErrNotExist
}
func (l *nonSeekableStreamLoader) Writer(string) (io.WriteCloser, error) {
	l.writer = &discardWriteCloser{}
	return l.writer, nil
}
func (*nonSeekableStreamLoader) Delete(string) error { return nil }
func (*nonSeekableStreamLoader) Close() error        { return nil }

type seekFailingStreamLoader struct {
	err    error
	writer *failingSeekWriteCloser
}

func (*seekFailingStreamLoader) List(...config.ListModifier) ([]string, error) { return nil, nil }
func (*seekFailingStreamLoader) Reader(string) (io.ReadCloser, error) {
	return io.NopCloser(nil), os.ErrNotExist
}
func (l *seekFailingStreamLoader) Writer(string) (io.WriteCloser, error) {
	l.writer = &failingSeekWriteCloser{err: l.err}
	return l.writer, nil
}
func (*seekFailingStreamLoader) Delete(string) error { return nil }
func (*seekFailingStreamLoader) Close() error        { return nil }

type discardWriteCloser struct {
	closed bool
}

func (*discardWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardWriteCloser) Close() error {
	w.closed = true
	return nil
}

type failingSeekWriteCloser struct {
	discardWriteCloser
	err error
}

func (w *failingSeekWriteCloser) Seek(int64, int) (int64, error) {
	return 0, w.err
}

type failingMarshalStore struct {
	config.Store
	err error
}

func (s *failingMarshalStore) Marshal(config.Descriptor, interface{}) error {
	return s.err
}

type recordingMarshalStore struct {
	config.Store
	marshalCalls int
}

func (s *recordingMarshalStore) Marshal(desc config.Descriptor, value interface{}) error {
	s.marshalCalls++
	return s.Store.Marshal(desc, value)
}

type closeFailingStreamLoader struct {
	err     error
	deleted []string
}

func (*closeFailingStreamLoader) List(...config.ListModifier) ([]string, error) { return nil, nil }
func (*closeFailingStreamLoader) Reader(string) (io.ReadCloser, error) {
	return nil, os.ErrNotExist
}
func (l *closeFailingStreamLoader) Writer(string) (io.WriteCloser, error) {
	return closeFailingWriter{err: l.err}, nil
}
func (l *closeFailingStreamLoader) Delete(key string) error {
	l.deleted = append(l.deleted, key)
	return nil
}
func (*closeFailingStreamLoader) Close() error { return nil }

type closeFailingWriter struct {
	err error
}

func (w closeFailingWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w closeFailingWriter) Close() error                { return w.err }
