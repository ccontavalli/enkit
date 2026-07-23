package config

import (
	"fmt"
	"strings"

	"github.com/ccontavalli/enkit/lib/config/marshal"
)

type SimpleStore struct {
	loader     Loader
	marshaller marshal.FileMarshaller
	keyCodec   KeyCodec
}

// OpenSimple returns a Store backed by the provided Loader.
func OpenSimple(loader Loader, marshaller marshal.FileMarshaller) *SimpleStore {
	return OpenSimpleWithOptions(loader, marshaller)
}

// OpenSimpleWithOptions returns a Store backed by the provided Loader and options.
func OpenSimpleWithOptions(loader Loader, marshaller marshal.FileMarshaller, opts ...StoreOption) *SimpleStore {
	options := applyStoreOptions(opts...)
	return &SimpleStore{
		loader:     loader,
		marshaller: marshaller,
		keyCodec:   options.keyCodec,
	}
}

type simpleWorkspace struct {
	workspace  LoaderWorkspace
	marshaller marshal.FileMarshaller
	options    []StoreOption
}

func (s *simpleWorkspace) Open(name string, namespace ...string) (Store, error) {
	if err := ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	loader, err := s.workspace.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	return OpenSimpleWithOptions(loader, s.marshaller, s.options...), nil
}

func (s *simpleWorkspace) Explore(name string, namespace ...string) (Explorer, error) {
	if err := ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	return s.workspace.Explore(name, namespace...)
}

func (s *simpleWorkspace) ParsePath(path string) (ParsedPath, error) {
	parsed, err := s.workspace.ParsePath(path)
	if err != nil {
		return ParsedPath{}, err
	}
	return resolveSimpleParsedPath(parsed, s.marshaller)
}

func (s *simpleWorkspace) Close() error {
	return s.workspace.Close()
}

// NewSimple returns a StoreWorkspace that wraps a LoaderWorkspace with a Simple store.
func NewSimple(workspace LoaderWorkspace, marshaller marshal.FileMarshaller, opts ...StoreOption) StoreWorkspace {
	return &simpleWorkspace{
		workspace:  workspace,
		marshaller: marshaller,
		options:    opts,
	}
}

func (ss *SimpleStore) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	loaderOpts := *opts
	loaderOpts.Unmarshal = nil
	loaderOpts.Data = nil
	loaderOpts.Key = nil
	if opts.StartFrom != "" {
		encoded, err := ss.encodeKey(opts.StartFrom)
		if err != nil {
			return nil, err
		}
		loaderOpts.StartFrom = encoded
	}
	if opts.Unmarshal != nil {
		loaderOpts.Data = func(desc Descriptor, data []byte) error {
			name := desc.Key()
			key := strings.TrimSuffix(name, "."+ss.marshaller.Extension())
			key, err := ss.decodeKey(key)
			if err != nil {
				return err
			}
			return opts.Unmarshal.UnmarshalAndCall(Key(key), data, ss.marshaller.Unmarshal)
		}
	} else if opts.Data != nil {
		loaderOpts.Data = func(desc Descriptor, data []byte) error {
			name := desc.Key()
			key := strings.TrimSuffix(name, "."+ss.marshaller.Extension())
			key, err := ss.decodeKey(key)
			if err != nil {
				return err
			}
			return opts.Data(Key(key), data)
		}
	} else if opts.Key != nil {
		loaderOpts.Key = func(desc Descriptor, _ []byte) error {
			name := desc.Key()
			key := strings.TrimSuffix(name, "."+ss.marshaller.Extension())
			key, err := ss.decodeKey(key)
			if err != nil {
				return err
			}
			return opts.Key(Key(key), nil)
		}
	}
	list, err := ss.loader.List(WithListOptions(loaderOpts))
	if err != nil {
		return nil, err
	}
	if (loaderOpts.Data != nil || loaderOpts.Key != nil) && len(list) == 0 {
		return []Descriptor{}, nil
	}
	descs := make([]Descriptor, len(list))
	for i, name := range list {
		key := strings.TrimSuffix(name, "."+ss.marshaller.Extension())
		key, err = ss.decodeKey(key)
		if err != nil {
			return nil, err
		}
		descs[i] = Key(key)
	}
	return opts.Finalize(ss, descs, OptimizedStartFrom|OptimizedOffsetLimit|OptimizedUnmarshal)
}

func (ss *SimpleStore) Marshal(desc Descriptor, value interface{}) error {
	if desc == nil {
		return fmt.Errorf("API Usage Error - SimpleStore.Marshal must be passed a non-nil descriptor")
	}
	key, err := ss.parseDesc(desc)
	if err != nil {
		return err
	}
	name, err := ss.pathForKey(key)
	if err != nil {
		return err
	}
	data, err := ss.marshaller.Marshal(value)
	if err != nil {
		return err
	}
	return ss.loader.Write(name, data)
}

func (ss *SimpleStore) Unmarshal(desc Descriptor, value interface{}) (Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("API Usage Error - SimpleStore.Unmarshal must be passed a non-nil descriptor")
	}
	key, err := ss.parseDesc(desc)
	if err != nil {
		return Key(desc.Key()), err
	}
	path, err := ss.pathForKey(key)
	if err != nil {
		return Key(key), err
	}
	data, err := ss.loader.Read(path)
	if err != nil {
		return Key(key), err
	}
	if len(data) <= 0 {
		return Key(key), nil
	}
	return Key(key), ss.marshaller.Unmarshal(data, value)
}

func (ss *SimpleStore) Delete(desc Descriptor) error {
	if desc == nil {
		return fmt.Errorf("API Usage Error - SimpleStore.Delete must be passed a non-nil descriptor")
	}
	key, err := ss.parseDesc(desc)
	if err != nil {
		return err
	}
	name, err := ss.pathForKey(key)
	if err != nil {
		return err
	}
	return ss.loader.Delete(name)
}

func (ss *SimpleStore) Close() error {
	return ss.loader.Close()
}

func (ss *SimpleStore) pathForKey(key string) (string, error) {
	encoded, err := ss.encodeKey(key)
	if err != nil {
		return "", err
	}
	return encoded + "." + ss.marshaller.Extension(), nil
}

func (ss *SimpleStore) parseDesc(desc Descriptor) (string, error) {
	if hinted, ok := desc.(RequestedFormatDescriptor); ok {
		if hinted.Format() != ss.marshaller.Extension() {
			return "", fmt.Errorf("descriptor format .%s does not match store format .%s", hinted.Format(), ss.marshaller.Extension())
		}
	}
	return desc.Key(), nil
}

func (ss *SimpleStore) encodeKey(name string) (string, error) {
	return ss.keyCodec.Encode(name)
}

func (ss *SimpleStore) decodeKey(name string) (string, error) {
	return ss.keyCodec.Decode(name)
}
