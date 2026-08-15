package cryptstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/ccontavalli/enkit/lib/config"
)

// WrapLoader wraps a loader with key/value encryption.
func WrapLoader(loader config.Loader, mods ...Modifier) (config.Loader, error) {
	return NewLoader(loader, mods...)
}

// WrapLoaderWorkspace wraps a loader workspace with key/value encryption.
func WrapLoaderWorkspace(workspace config.LoaderWorkspace, mods ...Modifier) (config.LoaderWorkspace, error) {
	return NewLoaderWorkspace(workspace, mods...)
}

// NewLoader wraps a loader with key/value encryption.
//
// For structured values, compose the returned loader with config.OpenSimple or config.OpenMulti.
func NewLoader(loader config.Loader, mods ...Modifier) (config.Loader, error) {
	if loader == nil {
		return nil, fmt.Errorf("loader is required")
	}
	opts, err := newValidatedOptions(options.Validate, mods...)
	if err != nil {
		return nil, err
	}
	return &loaderWrap{loader: loader, options: opts}, nil
}

// NewLoaderWorkspace wraps a loader workspace with key/value encryption.
//
// For structured values, compose the opened loaders with config.NewSimple or config.NewMulti.
func NewLoaderWorkspace(workspace config.LoaderWorkspace, mods ...Modifier) (config.LoaderWorkspace, error) {
	if workspace == nil {
		return nil, fmt.Errorf("workspace is required")
	}
	opts, err := newValidatedOptions(options.Validate, mods...)
	if err != nil {
		return nil, err
	}
	return &loaderWorkspaceWrap{workspace: workspace, options: opts}, nil
}

type loaderWrap struct {
	loader config.Loader
	options
}

type loaderAtomicDescriptor struct {
	config.AtomicDescriptorBase
	key string
}

func (d *loaderAtomicDescriptor) Key() string { return d.key }

func (w *loaderWrap) List(mods ...config.ListModifier) ([]string, error) {
	return listDecodedKeys(w.Read, w.loader.List, w.keyCodec, mods...)
}

func (w *loaderWrap) Read(desc config.Descriptor) (config.Descriptor, []byte, error) {
	name := desc.Key()
	encoded, err := w.keyCodec.Encode(name)
	if err != nil {
		return nil, nil, err
	}
	underlying := config.ForwardAtomic(desc, config.Key(encoded))
	loaded, ciphertext, err := w.loader.Read(underlying)
	if err != nil {
		return nil, nil, err
	}
	_, plain, err := w.valueEncoder.Decode(context.Background(), ciphertext)
	if err != nil {
		return nil, nil, err
	}
	result := config.Descriptor(config.Key(name))
	if config.IsAtomic(desc) {
		result = &loaderAtomicDescriptor{
			AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: loaded},
			key:                  name,
		}
	}
	return result, plain, nil
}

func (w *loaderWrap) Write(desc config.Descriptor, data []byte) (config.Descriptor, error) {
	name := desc.Key()
	encoded, err := w.keyCodec.Encode(name)
	if err != nil {
		return nil, err
	}
	ciphertext, err := w.valueEncoder.Encode(data)
	if err != nil {
		return nil, err
	}
	written, err := w.loader.Write(config.ForwardAtomic(desc, config.Key(encoded)), ciphertext)
	if err != nil {
		return nil, loaderConflict(err, name)
	}
	if config.IsAtomic(written) {
		return &loaderAtomicDescriptor{
			AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: written},
			key:                  name,
		}, nil
	}
	return desc, nil
}

func (w *loaderWrap) Delete(desc config.Descriptor) error {
	name := desc.Key()
	encoded, err := w.keyCodec.Encode(name)
	if err != nil {
		return err
	}
	err = w.loader.Delete(config.ForwardAtomic(desc, config.Key(encoded)))
	return loaderConflict(err, name)
}

func loaderConflict(err error, key string) error {
	var conflict *config.ConflictError
	if !errors.As(err, &conflict) || conflict.Current == nil {
		return err
	}
	return &config.ConflictError{Current: &loaderAtomicDescriptor{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: conflict.Current},
		key:                  key,
	}}
}

func (w *loaderWrap) Close() error {
	return w.loader.Close()
}

type loaderWorkspaceWrap struct {
	workspace config.LoaderWorkspace
	options
}

func (w *loaderWorkspaceWrap) Open(name string, namespace ...string) (config.Loader, error) {
	if err := config.ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	loader, err := w.workspace.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	return &loaderWrap{loader: loader, options: w.options}, nil
}

func (w *loaderWorkspaceWrap) Explore(name string, namespace ...string) (config.Explorer, error) {
	if err := config.ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	return w.workspace.Explore(name, namespace...)
}

func (w *loaderWorkspaceWrap) ParsePath(path string) (config.ParsedPath, error) {
	return w.workspace.ParsePath(path)
}

func (w *loaderWorkspaceWrap) Close() error {
	return w.workspace.Close()
}
