package config

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/multierror"
)

const (
	multiLockSuffix  = ".__lock"
	multiLockVersion = byte(1)
	multiLockSize    = 9
)

type MultiFormat struct {
	loader      Loader
	marshaller  []marshal.FileMarshaller
	keyCodec    KeyCodec
	lockRetry   time.Duration
	lockTimeout time.Duration
	now         TimeSource
}

// OpenMulti returns a Store backed by the provided Loader.
func OpenMulti(loader Loader, marshaller ...marshal.FileMarshaller) *MultiFormat {
	return OpenMultiWithOptions(loader, marshaller)
}

// OpenMultiWithOptions returns a Store backed by the provided Loader and options.
func OpenMultiWithOptions(loader Loader, marshaller []marshal.FileMarshaller, opts ...StoreOption) *MultiFormat {
	if len(marshaller) <= 0 {
		marshaller = marshal.Known
	}
	options := defaultStoreOptions()
	StoreOptions(opts).Apply(&options)
	lockRetry := options.multiLockRetry
	if lockRetry == 0 {
		lockRetry = DefaultMultiLockRetry
	}
	lockTimeout := options.multiLockTimeout
	if lockTimeout == 0 {
		lockTimeout = DefaultMultiLockTimeout
	}
	return &MultiFormat{
		loader:      loader,
		marshaller:  marshaller,
		keyCodec:    options.keyCodec,
		lockRetry:   lockRetry,
		lockTimeout: lockTimeout,
		now:         options.now,
	}
}

type multiWorkspace struct {
	workspace  LoaderWorkspace
	marshaller []marshal.FileMarshaller
	options    []StoreOption
}

func (m *multiWorkspace) Open(name string, namespace ...string) (Store, error) {
	if err := ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	loader, err := m.workspace.Open(name, namespace...)
	if err != nil {
		return nil, err
	}
	return OpenMultiWithOptions(loader, m.marshaller, m.options...), nil
}

func (m *multiWorkspace) Explore(name string, namespace ...string) (Explorer, error) {
	if err := ValidateScope(name, namespace...); err != nil {
		return nil, err
	}
	return m.workspace.Explore(name, namespace...)
}

func (m *multiWorkspace) ParsePath(path string) (ParsedPath, error) {
	parsed, err := m.workspace.ParsePath(path)
	if err != nil {
		return ParsedPath{}, err
	}
	return resolveMultiParsedPath(parsed, m.marshaller)
}

func (m *multiWorkspace) Close() error {
	return m.workspace.Close()
}

// NewMulti returns a StoreWorkspace that wraps a LoaderWorkspace with a Multi store.
func NewMulti(workspace LoaderWorkspace, marshaller ...marshal.FileMarshaller) StoreWorkspace {
	return NewMultiWithOptions(workspace, marshaller)
}

// NewMultiWithOptions returns a Multi store workspace configured with options.
func NewMultiWithOptions(workspace LoaderWorkspace, marshaller []marshal.FileMarshaller, opts ...StoreOption) StoreWorkspace {
	return &multiWorkspace{
		workspace:  workspace,
		marshaller: marshaller,
		options:    opts,
	}
}

// List returns the list of configs the loader knows about.
//
// If a config exists in multiple formats, list will return all known formats.
// The names returned are usable to be passed directly to Unmarshal, but may
// contain an extension that was not added to begin with.
//
// For example:
//
//	mf.Marshal(Key("config"), Config{})
//	mf.Marshal(FormatKey("config", marshal.Json), Config{})
//
// will results in a "config.toml" file (default preferred format) and
// "config.json" file being created.
//
// List() will return "config.toml" and "config.json" both.
//
// Unmarshal() can be called with Unmarshal(Key("config")), which will result in
// the "config.toml" file being parsed (the preferred format). To target a
// specific format, use Unmarshal(FormatKey("config", marshal.Json)).
//
// In general, the value returned by List is guaranteed to be usable with
// Unmarshal, but may not match the value that was passed to Marshal before.
func (ss *MultiFormat) List(mods ...ListModifier) ([]Descriptor, error) {
	opts := &ListOptions{}
	if err := ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	list, err := ss.loader.List()
	if err != nil {
		return nil, err
	}
	descs := make([]Descriptor, 0, len(list))
	for _, name := range list {
		if strings.HasSuffix(name, multiLockSuffix) {
			continue
		}
		desc, err := newMultiDescriptorFromPath(name, ss.marshaller, ss.keyCodec)
		if err != nil {
			return nil, err
		}
		descs = append(descs, desc)
	}
	sort.SliceStable(descs, func(i, j int) bool { return descs[i].Key() < descs[j].Key() })
	if opts.Data != nil {
		for _, desc := range opts.Apply(descs, 0) {
			multi := desc.(*multiDescriptor)
			path, err := ss.pathForKey(multi.k, multi.m)
			if err != nil {
				return nil, err
			}
			loaded, data, err := readListData(ss.loader.Read, Key(path))
			if err != nil {
				return nil, err
			}
			callbackDesc := desc
			if IsAtomic(loaded) {
				callbackDesc = &multiAtomicDescriptor{
					AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: loaded},
					m:                    multi.m,
					k:                    multi.k,
				}
			}
			if err := opts.Data(callbackDesc, data); err != nil {
				return nil, err
			}
		}
		return []Descriptor{}, nil
	}
	return opts.Finalize(ss, descs, 0)
}

func (ss *MultiFormat) Marshal(desc Descriptor, value interface{}) (Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("API Usage Error - MultiFormat.Marshal must be passed a non-nil descriptor")
	}
	logical := atomicLogicalDescriptor(desc)
	name, marshaller, err := ss.parseDesc(logical)
	if err != nil {
		return nil, err
	}
	exactFormat := marshaller != nil
	logicalCreate := isAtomicRequest(desc) && marshaller == nil
	if marshaller == nil {
		marshaller = ss.marshaller[0]
		name, err = ss.pathForKey(name, marshaller)
		if err != nil {
			return nil, err
		}
	}

	data, err := marshaller.Marshal(value)
	if err != nil {
		return nil, err
	}
	loaderDesc := ForwardAtomic(desc, Key(name))
	var written Descriptor

	err = ss.withMutationLock(desc.Key(), IsAtomic(desc), func() error {
		if logicalCreate {
			if err := ss.checkLogicalAbsent(desc.Key()); err != nil {
				return err
			}
		}
		var err error
		written, err = ss.loader.Write(loaderDesc, data)

		return multiConflict(err, desc.Key(), marshaller)
	})
	if err != nil {
		return nil, err
	}
	if IsAtomic(written) {
		return &multiAtomicDescriptor{
			AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: written},
			m:                    marshaller,
			k:                    desc.Key(),
		}, nil
	}
	if exactFormat {
		return desc, nil
	}
	return &multiDescriptor{m: marshaller, k: desc.Key()}, nil
}

func (ss *MultiFormat) parseDesc(desc Descriptor) (string, marshal.FileMarshaller, error) {
	var name string
	var marshaller marshal.FileMarshaller
	var err error
	switch t := desc.(type) {
	case Key:
		name = string(t)
	case RequestedFormatDescriptor:
		name = t.Key()
		marshaller = marshal.FileMarshallers(ss.marshaller).ByFormat(t.Format())
		if marshaller == nil {
			return "", nil, fmt.Errorf("unknown descriptor format .%s", t.Format())
		}
		name, err = ss.pathForKey(name, marshaller)
		if err != nil {
			return "", nil, err
		}
	case *multiDescriptor:
		name, err = ss.pathForKey(t.k, t.m)
		if err != nil {
			return "", nil, err
		}
		marshaller = t.m
	case *multiAtomicDescriptor:
		name, err = ss.pathForKey(t.k, t.m)
		if err != nil {
			return "", nil, err
		}
		marshaller = t.m
	default:
		return "", nil, fmt.Errorf("API Usage Error - MultiFormat.Marshal passed an unknown descriptor type - %#v", desc)
	}

	return name, marshaller, nil
}

func (ss *MultiFormat) Delete(desc Descriptor) error {
	if desc == nil {
		return fmt.Errorf("API Usage Error - MultiFormat.Delete must be passed a non-nil descriptor")
	}
	logical := atomicLogicalDescriptor(desc)
	name, marshaller, err := ss.parseDesc(logical)
	if err != nil {
		return err
	}

	if isAtomicRequest(desc) {
		return ErrInvalidAtomicDescriptor
	}
	if marshaller != nil {
		return ss.withMutationLock(desc.Key(), IsAtomic(desc), func() error {
			return multiConflict(ss.loader.Delete(ForwardAtomic(desc, Key(name))), desc.Key(), marshaller)
		})
	}

	return ss.withMutationLock(desc.Key(), false, func() error {
		nonexisting := 0
		var failures []error
		for _, marshaller := range ss.marshaller {
			fullname, err := ss.pathForKey(name, marshaller)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			err = ss.loader.Delete(Key(fullname))
			if err == nil {
				continue
			}

			if os.IsNotExist(err) {
				nonexisting++
				continue
			}

			failures = append(failures, fmt.Errorf("could not delete %s: %w", fullname, err))
		}

		if nonexisting == len(ss.marshaller) {
			return os.ErrNotExist
		}
		return multierror.New(failures)
	})
}

func (ss *MultiFormat) Close() error {
	return ss.loader.Close()
}

func (ss *MultiFormat) encodeKey(name string) (string, error) {
	return ss.keyCodec.Encode(name)
}

func (ss *MultiFormat) decodeKey(name string) (string, error) {
	return ss.keyCodec.Decode(name)
}

func (ss *MultiFormat) pathForKey(key string, m marshal.FileMarshaller) (string, error) {
	encoded, err := ss.encodeKey(key)
	if err != nil {
		return "", err
	}
	if m == nil {
		return encoded, nil
	}
	return encoded + "." + m.Extension(), nil
}

func encodeMultiLock(expires time.Time) []byte {
	data := make([]byte, multiLockSize)
	data[0] = multiLockVersion
	binary.BigEndian.PutUint64(data[1:], uint64(expires.UnixNano()))
	return data
}

func multiLockExpired(data []byte, now time.Time) bool {
	if len(data) != multiLockSize || data[0] != multiLockVersion {
		// Locks created before leases were introduced had no data. Unknown lock
		// encodings are also safe to recover through an atomic takeover.
		return true
	}
	expires := int64(binary.BigEndian.Uint64(data[1:]))
	return !now.Before(time.Unix(0, expires))
}

var errMutationLockUnsupported = fmt.Errorf("config: coordination locks require atomic writes: %w", ErrAtomicUnsupported)

func (ss *MultiFormat) cleanupUnobservedMutationLock(lockKey Key) error {
	current, _, err := ss.loader.Read(Atomic(lockKey))
	switch {
	case err == nil:
		err = ss.loader.Delete(current)
	case errors.Is(err, ErrAtomicUnsupported):
		// The write-specific error guarantees that this process created or
		// replaced the lock. If the backend cannot observe it atomically, a
		// plain delete is the only way to roll back the committed lock.
		err = ss.loader.Delete(lockKey)
	case errors.Is(err, os.ErrNotExist):
		return nil
	default:
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (ss *MultiFormat) acquireMutationLock(lockKey Key, deadline time.Time) (Descriptor, error) {
	for {
		now := ss.now()
		lease := encodeMultiLock(now.Add(ss.lockTimeout))
		written, err := ss.loader.Write(Atomic(lockKey), lease)
		if errors.Is(err, ErrConflict) {
			current, data, readErr := ss.loader.Read(Atomic(lockKey))
			switch {
			case errors.Is(readErr, os.ErrNotExist):
				continue
			case readErr != nil:
				return nil, readErr
			case multiLockExpired(data, now):
				written, err = ss.loader.Write(current, lease)
			}
		}
		if err == nil {
			return written, nil
		}
		if errors.Is(err, ErrAtomicWriteUnobserved) {
			if cleanupErr := ss.cleanupUnobservedMutationLock(lockKey); cleanupErr != nil {
				return nil, fmt.Errorf("config: could not remove unobserved coordination lock %q: %w", lockKey.Key(), cleanupErr)
			}
			return nil, errMutationLockUnsupported
		}
		if errors.Is(err, ErrAtomicUnsupported) {
			return nil, errMutationLockUnsupported
		}
		if !errors.Is(err, ErrConflict) {
			return nil, err
		}
		if !ss.now().Before(deadline) {
			return nil, fmt.Errorf("config: coordination lock %q is still held", lockKey.Key())
		}
		time.Sleep(ss.lockRetry)
	}
}

func (ss *MultiFormat) withMutationLock(key string, required bool, mutate func() error) (err error) {
	base, err := ss.pathForKey(key, nil)
	if err != nil {
		return err
	}
	lockKey := Key(base + multiLockSuffix)
	lock, err := ss.acquireMutationLock(lockKey, ss.now().Add(ss.lockTimeout))
	if err != nil {
		if errors.Is(err, errMutationLockUnsupported) {
			if !required {
				return mutate()
			}
			return ErrAtomicUnsupported
		}
		return err
	}
	defer func() {
		err = combineMutationErrors(err, ss.loader.Delete(lock))
	}()
	return mutate()
}

func combineMutationErrors(operation, cleanup error) error {
	if operation == nil {
		return cleanup
	}
	if cleanup == nil {
		return operation
	}
	return multierror.New([]error{operation, cleanup})
}

func (ss *MultiFormat) checkLogicalAbsent(key string) error {
	for _, marshaller := range ss.marshaller {
		path, err := ss.pathForKey(key, marshaller)
		if err != nil {
			return err
		}
		if current, _, err := ss.loader.Read(Atomic(Key(path))); err == nil {
			return &ConflictError{Current: &multiAtomicDescriptor{
				AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: current},
				m:                    marshaller,
				k:                    key,
			}}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func multiConflict(err error, key string, marshaller marshal.FileMarshaller) error {
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Current == nil {
		return err
	}
	return &ConflictError{Current: &multiAtomicDescriptor{
		AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: conflict.Current},
		m:                    marshaller,
		k:                    key,
	}}
}

// FormatKey returns a descriptor that targets a specific format for a key.
func FormatKey(key string, m marshal.FileMarshaller) Descriptor {
	return &multiDescriptor{m: m, k: key}
}

type multiDescriptor struct {
	m marshal.FileMarshaller
	k string
}

func (d *multiDescriptor) Key() string {
	return d.k
}

type multiAtomicDescriptor struct {
	AtomicDescriptorBase
	m marshal.FileMarshaller
	k string
}

func (d *multiAtomicDescriptor) Key() string { return d.k }

func (ss *MultiFormat) Unmarshal(desc Descriptor, value interface{}) (Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("API Usage Error - MultiFormat.Unmarshal must be passed a non-nil descriptor")
	}
	load := func(m marshal.FileMarshaller, path string, request Descriptor, atomic bool) (Descriptor, error) {
		loadedDesc, data, err := ss.loader.Read(request)
		if err != nil {
			return nil, err
		}
		key, err := ss.decodeKey(strings.TrimSuffix(path, "."+m.Extension()))
		if err != nil {
			return nil, err
		}
		descriptor := &multiDescriptor{m: m, k: key}
		result := Descriptor(descriptor)
		if atomic {
			result = &multiAtomicDescriptor{
				AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: loadedDesc},
				m:                    m,
				k:                    key,
			}
		}
		if len(data) <= 0 {
			return result, nil
		}
		if err := m.Unmarshal(data, value); err != nil {
			return nil, err
		}
		return result, nil
	}

	requestFor := func(path string) Descriptor {
		return ForwardAtomic(desc, Key(path))
	}

	switch t := atomicLogicalDescriptor(desc).(type) {
	case Key:
		key := string(t)
		var err error
		var result Descriptor
		var path string
		for _, m := range ss.marshaller {
			path, err = ss.pathForKey(key, m)
			if err != nil {
				return nil, err
			}
			result, err = load(m, path, requestFor(path), IsAtomic(desc))
			if err == nil {
				return result, nil
			}
		}
		return nil, err
	case *multiDescriptor:
		path, err := ss.pathForKey(t.k, t.m)
		if err != nil {
			return nil, err
		}
		return load(t.m, path, requestFor(path), IsAtomic(desc))
	case *multiAtomicDescriptor:
		path, err := ss.pathForKey(t.k, t.m)
		if err != nil {
			return nil, err
		}
		return load(t.m, path, requestFor(path), true)
	case RequestedFormatDescriptor:
		m := marshal.FileMarshallers(ss.marshaller).ByFormat(t.Format())
		if m == nil {
			return nil, fmt.Errorf("unknown descriptor format .%s", t.Format())
		}
		path, err := ss.pathForKey(t.Key(), m)
		if err != nil {
			return nil, err
		}
		return load(m, path, requestFor(path), IsAtomic(desc))
	default:
		return nil, fmt.Errorf("API Usage Error - MultiFormat.Unmarshal passed an unknown descriptor type - %#v", desc)
	}
}

func newMultiDescriptorFromPath(path string, marshaller []marshal.FileMarshaller, codec KeyCodec) (*multiDescriptor, error) {
	m := marshal.FileMarshallers(marshaller).ByFilePathExtension(path)
	key := path
	if m != nil {
		key = strings.TrimSuffix(path, "."+m.Extension())
	}
	key, err := codec.Decode(key)
	if err != nil {
		return nil, err
	}
	return &multiDescriptor{m: m, k: key}, nil
}
