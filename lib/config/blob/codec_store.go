package blob

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/ccontavalli/enkit/lib/config"
)

// CodecStore adapts a standalone physical Store to the logical Store contract
// by encoding and decoding descriptor keys. First-party backend Store
// implementations already perform this conversion and should not be wrapped
// in CodecStore.
type CodecStore struct {
	store Store
	codec config.KeyCodec
}

type codecStoreOptions struct {
	codec config.KeyCodec
}

type CodecStoreOption func(*codecStoreOptions) error

type CodecStoreOptions []CodecStoreOption

func (opts CodecStoreOptions) Apply(target *codecStoreOptions) error {
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(target); err != nil {
			return err
		}
	}
	return nil
}

// WithKeyCodec specifies the codec to apply to descriptor keys.
func WithKeyCodec(codec config.KeyCodec) CodecStoreOption {
	return func(o *codecStoreOptions) error {
		o.codec = codec
		return nil
	}
}

// NewCodecStore adapts a standalone physical Store with a key codec.
func NewCodecStore(store Store, mods ...CodecStoreOption) (Store, error) {
	if store == nil {
		return nil, fmt.Errorf("store is required")
	}
	opts := codecStoreOptions{}
	if err := CodecStoreOptions(mods).Apply(&opts); err != nil {
		return nil, err
	}
	if opts.codec == nil {
		return nil, fmt.Errorf("codec is required")
	}
	return &CodecStore{store: store, codec: opts.codec}, nil
}

// WrapCodecStore adapts a standalone physical Store with the provided key codec.
func WrapCodecStore(store Store, codec config.KeyCodec) Store {
	return &CodecStore{store: store, codec: codec}
}

func (s *CodecStore) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	innerMods := []ListModifier{}
	if opts.Key != nil {
		innerMods = append(innerMods, WithKey(func(desc Descriptor, _ []byte) error {
			key, err := s.codec.Decode(desc.Key())
			if err != nil {
				return err
			}
			return opts.Key(Key(key), nil)
		}))
	}
	descs, err := s.store.List(innerMods...)
	if err != nil {
		return nil, err
	}
	out := make([]Descriptor, len(descs))
	for i, desc := range descs {
		key, err := s.codec.Decode(desc.Key())
		if err != nil {
			return nil, err
		}
		out[i] = Key(key)
	}
	return opts.Finalize(out)
}

func (s *CodecStore) Stat(desc Descriptor) (Stat, error) {
	key, err := s.codec.Encode(desc.Key())
	if err != nil {
		return Stat{}, err
	}
	return s.store.Stat(Key(key))
}

func (s *CodecStore) DownloadURL(desc Descriptor, mods ...DownloadModifier) (*url.URL, error) {
	key, err := s.codec.Encode(desc.Key())
	if err != nil {
		return nil, err
	}
	return s.store.DownloadURL(Key(key), mods...)
}

func (s *CodecStore) UploadURL(desc Descriptor, mods ...UploadModifier) (*url.URL, http.Header, error) {
	key, err := s.codec.Encode(desc.Key())
	if err != nil {
		return nil, nil, err
	}
	return s.store.UploadURL(Key(key), mods...)
}

func (s *CodecStore) Delete(desc Descriptor) error {
	key, err := s.codec.Encode(desc.Key())
	if err != nil {
		return err
	}
	return s.store.Delete(Key(key))
}

func (s *CodecStore) Close() error {
	return s.store.Close()
}

var _ Store = (*CodecStore)(nil)
