package config

import (
	"errors"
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
	options := defaultStoreOptions()
	StoreOptions(opts).Apply(&options)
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
			return opts.Unmarshal.UnmarshalAndCall(ss.listDescriptor(desc, key), data, ss.marshaller.Unmarshal)
		}
	} else if opts.Data != nil {
		loaderOpts.Data = func(desc Descriptor, data []byte) error {
			name := desc.Key()
			key := strings.TrimSuffix(name, "."+ss.marshaller.Extension())
			key, err := ss.decodeKey(key)
			if err != nil {
				return err
			}
			return opts.Data(ss.listDescriptor(desc, key), data)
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

func (ss *SimpleStore) listDescriptor(loaderDesc Descriptor, key string) Descriptor {
	if IsAtomic(loaderDesc) {
		return &simpleAtomicDescriptor{
			AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: loaderDesc},
			key:                  key,
		}
	}
	return Key(key)
}

type simpleAtomicDescriptor struct {
	AtomicDescriptorBase
	key string
}

func (d *simpleAtomicDescriptor) Key() string { return d.key }

func (ss *SimpleStore) Marshal(desc Descriptor, value interface{}) (Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("API Usage Error - SimpleStore.Marshal must be passed a non-nil descriptor")
	}
	key, err := ss.parseDesc(atomicLogicalDescriptor(desc))
	if err != nil {
		return nil, err
	}
	name, err := ss.pathForKey(key)
	if err != nil {
		return nil, err
	}
	data, err := ss.marshaller.Marshal(value)
	if err != nil {
		return nil, err
	}
	written, err := ss.loader.Write(ForwardAtomic(desc, Key(name)), data)
	if err != nil {
		return nil, simpleConflict(err, key)
	}
	if IsAtomic(written) {
		return &simpleAtomicDescriptor{
			AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: written},
			key:                  key,
		}, nil
	}
	return desc, nil
}

func (ss *SimpleStore) Unmarshal(desc Descriptor, value interface{}) (Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("API Usage Error - SimpleStore.Unmarshal must be passed a non-nil descriptor")
	}
	key, err := ss.parseDesc(atomicLogicalDescriptor(desc))
	if err != nil {
		return nil, err
	}
	path, err := ss.pathForKey(key)
	if err != nil {
		return nil, err
	}
	loadedDesc, data, err := ss.loader.Read(ForwardAtomic(desc, Key(path)))
	if err != nil {
		return nil, err
	}
	result := Descriptor(Key(key))
	if IsAtomic(desc) {
		result = &simpleAtomicDescriptor{
			AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: loadedDesc},
			key:                  key,
		}
	}
	if len(data) <= 0 {
		return result, nil
	}
	if err := ss.marshaller.Unmarshal(data, value); err != nil {
		return nil, err
	}
	return result, nil
}

func (ss *SimpleStore) Delete(desc Descriptor) error {
	if desc == nil {
		return fmt.Errorf("API Usage Error - SimpleStore.Delete must be passed a non-nil descriptor")
	}
	key, err := ss.parseDesc(atomicLogicalDescriptor(desc))
	if err != nil {
		return err
	}
	name, err := ss.pathForKey(key)
	if err != nil {
		return err
	}
	err = ss.loader.Delete(ForwardAtomic(desc, Key(name)))
	return simpleConflict(err, key)
}

func simpleConflict(err error, key string) error {
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Current == nil {
		return err
	}
	return &ConflictError{Current: &simpleAtomicDescriptor{
		AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: conflict.Current},
		key:                  key,
	}}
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
