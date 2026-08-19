// Config store backed by bbolt.
//
// bbolt uses JSON encoding for values and is optimized for local, embedded use.
package bbolt

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/revision"
	"github.com/ccontavalli/enkit/lib/kflags"
	bolt "go.etcd.io/bbolt"
)

var (
	metadataBucket = []byte("\x00enkit-config-metadata")
	formatKey      = []byte("format")
	atomicFormat   = []byte("revision-prefixed-v1")

	// ErrAtomicFormatMismatch indicates that a database written in atomic mode
	// was opened with atomic support disabled, or has an unknown format marker.
	ErrAtomicFormatMismatch = errors.New("bbolt config atomic format mismatch")
)

type Bolt struct {
	db        *bolt.DB
	revisions *revision.Generator
}

type Loader struct {
	db        *bolt.DB
	scope     []byte
	revisions *revision.Generator
}

type options struct {
	path    string
	timeout time.Duration
	atomic  bool
	rng     *rand.Rand
}

type Modifier func(*options) error
type Modifiers []Modifier

// Flags holds configuration options for bbolt stores.
type Flags struct {
	// Path specifies a filesystem path to the bbolt database.
	Path string
	// Timeout sets the bbolt file lock timeout.
	Timeout time.Duration
}

// DefaultFlags returns a new Flags struct with default values.
func DefaultFlags() *Flags {
	return &Flags{}
}

// Register registers the bbolt flags with the provided FlagSet.
func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringVar(&f.Path, prefix+"config-store-bbolt-path", f.Path, "Path to bbolt database (required when using bbolt)")
	set.DurationVar(&f.Timeout, prefix+"config-store-bbolt-timeout", f.Timeout, "bbolt file lock timeout (optional)")
	return f
}

// FromFlags returns a Modifier that applies bbolt flags.
func FromFlags(flags *Flags) Modifier {
	return func(o *options) error {
		if flags == nil {
			return nil
		}
		if flags.Path != "" {
			o.path = flags.Path
		}
		if flags.Timeout != 0 {
			o.timeout = flags.Timeout
		}
		return nil
	}
}

// WithPath specifies the filesystem path for the bbolt database.
func WithPath(path string) Modifier {
	return func(o *options) error {
		o.path = path
		return nil
	}
}

// WithTimeout sets the bbolt file lock timeout.
func WithTimeout(timeout time.Duration) Modifier {
	return func(o *options) error {
		o.timeout = timeout
		return nil
	}
}

// WithAtomic enables or disables atomic descriptor operations. It is enabled
// by default. Every client of one database must use the same setting.
func WithAtomic(enabled bool) Modifier {
	return func(o *options) error {
		o.atomic = enabled
		return nil
	}
}

// WithRng sets the RNG used to initialize per-record revisions.
func WithRng(rng *rand.Rand) Modifier {
	return func(o *options) error {
		o.rng = rng
		return nil
	}
}

// DefaultPath returns the default bbolt database path for an app/namespace.
func DefaultPath(app string, namespaces ...string) (string, error) {
	dir, err := directory.GetConfigDir(app, namespaces...)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.bbolt"), nil
}

// New opens a bbolt database.
func New(mods ...Modifier) (*Bolt, error) {
	opts := options{atomic: true}
	if err := Modifiers(mods).Apply(&opts); err != nil {
		return nil, err
	}
	var revisions *revision.Generator
	if opts.atomic {
		var err error
		revisions, err = revision.NewGenerator(opts.rng)
		if err != nil {
			return nil, err
		}
	}
	db, err := openDB(opts)
	if err != nil {
		return nil, err
	}
	if err := ensureFormat(db, revisions); err != nil {
		db.Close()
		return nil, err
	}
	return &Bolt{db: db, revisions: revisions}, nil
}

// Close releases the underlying database resources.
func (b *Bolt) Close() error {
	return b.db.Close()
}

// Open returns a Loader scoped to the provided app and namespaces.
func (b *Bolt) Open(app string, namespaces ...string) (config.Loader, error) {
	scope, err := storeScope(app, namespaces...)
	if err != nil {
		return nil, err
	}
	loader, err := newLoader(b.db, scope, b.revisions)
	if err != nil {
		return nil, err
	}
	return loader, nil
}

// Explore returns a store that lists child namespaces under the provided path.
func (b *Bolt) Explore(app string, namespaces ...string) (config.Explorer, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	return &explorator{db: b.db, app: app, base: append([]string(nil), namespaces...)}, nil
}

func (b *Bolt) ParsePath(path string) (config.ParsedPath, error) {
	return config.DefaultParsePath(path)
}

type explorator struct {
	db   *bolt.DB
	app  string
	base []string
}

func (s *explorator) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if opts.Unmarshal != nil {
		return nil, fmt.Errorf("namespace list does not support unmarshal")
	}
	if opts.Data != nil {
		return nil, fmt.Errorf("namespace list does not support data callbacks")
	}

	prefix, err := storeScope(s.app, s.base...)
	if err != nil {
		return nil, err
	}
	if prefix != "" {
		prefix += "/"
	}
	childSet := map[string]struct{}{}
	err = s.db.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(name []byte, _ *bolt.Bucket) error {
			bucket := string(name)
			if !strings.HasPrefix(bucket, prefix) {
				return nil
			}
			rest := strings.TrimPrefix(bucket, prefix)
			if rest == "" {
				return nil
			}
			parts := strings.Split(rest, "/")
			if len(parts) == 0 || parts[0] == "" {
				return nil
			}
			childSet[config.DecodeKey(parts[0])] = struct{}{}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}

	descs := config.SortedNamespaceDescriptors(s.base, config.KeysFromSet(childSet))
	return opts.Finalize(nil, descs, 0)
}

func (s *explorator) Delete(desc config.Descriptor) error {
	path := config.NamespacePathFromDescriptor(s.base, desc)
	target, err := storeScope(s.app, path...)
	if err != nil {
		return err
	}
	prefix := target + "/"
	var buckets [][]byte

	err = s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.ForEach(func(name []byte, _ *bolt.Bucket) error {
			bucket := string(name)
			if bucket == target || strings.HasPrefix(bucket, prefix) {
				buckets = append(buckets, append([]byte(nil), name...))
			}
			return nil
		}); err != nil {
			return err
		}
		if len(buckets) == 0 {
			return os.ErrNotExist
		}
		for _, bucket := range buckets {
			if err := tx.DeleteBucket(bucket); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

func (s *explorator) Close() error { return nil }

func (l *Loader) List(mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	callback, needsData := opts.SelectedCallback()
	var names []string
	index := 0
	seen := 0
	err := l.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(l.scope)
		if bucket == nil {
			return nil
		}
		cursor := bucket.Cursor()
		var key, value []byte
		if opts.StartFrom != "" {
			key, value = cursor.Seek([]byte(opts.StartFrom))
		} else {
			key, value = cursor.First()
		}
		for ; key != nil; key, value = cursor.Next() {
			if value == nil {
				continue
			}
			if index < opts.Offset {
				index++
				continue
			}
			if opts.Limit > 0 && seen >= opts.Limit {
				break
			}
			name := string(key)
			if callback != nil {
				desc := config.Descriptor(config.Key(name))
				var data []byte
				if needsData {
					if l.revisions != nil {
						version, parsedData, err := revision.DecodeData(value)
						if err != nil {
							return err
						}
						desc = revision.NewDescriptor(config.Key(name), version)
						data = parsedData
					} else {
						data = value
					}
				}
				if err := callback(desc, data); err != nil {
					return err
				}
			} else {
				names = append(names, name)
			}
			index++
			seen++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return opts.FinalizeKeys(
		l.Read,
		names,
		config.OptimizedStartFrom|config.OptimizedOffsetLimit|config.OptimizedData,
	)
}

func (l *Loader) Read(desc config.Descriptor) (config.Descriptor, []byte, error) {
	name := desc.Key()
	atomic := config.IsAtomic(desc)
	if atomic && l.revisions == nil {
		return nil, nil, config.ErrAtomicUnsupported
	}
	var result []byte
	var version revision.Revision
	err := l.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(l.scope)
		if bucket == nil {
			return os.ErrNotExist
		}
		value := bucket.Get([]byte(name))
		if value == nil {
			return os.ErrNotExist
		}
		if l.revisions != nil {
			parsedVersion, data, err := revision.DecodeData(value)
			if err != nil {
				return err
			}
			version = parsedVersion
			result = append([]byte(nil), data...)
			return nil
		}
		result = append([]byte(nil), value...)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	resultDesc := config.Descriptor(config.Key(name))
	if atomic {
		resultDesc = revision.NewDescriptor(config.Key(name), version)
	}
	return resultDesc, result, nil
}

func (l *Loader) Write(desc config.Descriptor, data []byte) (config.Descriptor, error) {
	observed, hasObservation := desc.(*revision.Descriptor)
	name := desc.Key()
	atomicDesc, atomic := desc.(config.AtomicDescriptor)
	if atomic && l.revisions == nil {
		return nil, config.ErrAtomicUnsupported
	}
	var version revision.Revision
	err := l.db.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucketIfNotExists(l.scope)
		if err != nil {
			return err
		}
		key := []byte(name)
		if l.revisions == nil {
			return bucket.Put(key, data)
		}
		current := bucket.Get(key)
		if current == nil {
			if hasObservation {
				return config.ErrConflict
			}
			version = l.revisions.New()
		} else {
			currentVersion, _, err := revision.DecodeData(current)
			if err != nil {
				return err
			}
			if atomic && !hasObservation {
				return conflict(name, currentVersion)
			}
			if hasObservation {
				if !currentVersion.Equal(observed.Revision()) {
					return conflict(name, currentVersion)
				}
			}
			version = currentVersion.Next()
		}
		return bucket.Put(key, revision.EncodeData(version, data))
	})
	if err != nil {
		return nil, err
	}
	if l.revisions != nil {
		base := desc
		if atomic {
			base = atomicDesc.Unwrap()
		}
		return revision.NewDescriptor(base, version), nil
	}
	return desc, nil
}

func (l *Loader) Delete(desc config.Descriptor) error {
	observed, hasObservation := desc.(*revision.Descriptor)
	name := desc.Key()
	atomic := config.IsAtomic(desc)
	if atomic && l.revisions == nil {
		return config.ErrAtomicUnsupported
	}
	return l.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(l.scope)
		if bucket == nil {
			return os.ErrNotExist
		}
		key := []byte(name)
		cursor := bucket.Cursor()
		found, value := cursor.Seek(key)
		if !bytes.Equal(found, key) || value == nil {
			if hasObservation {
				return config.ErrConflict
			}
			return os.ErrNotExist
		}
		if l.revisions != nil {
			if hasObservation {
				currentVersion, _, err := revision.DecodeData(value)
				if err != nil {
					return err
				}
				if !currentVersion.Equal(observed.Revision()) {
					return conflict(name, currentVersion)
				}
			} else if atomic {
				return config.ErrInvalidAtomicDescriptor
			}
		}
		return cursor.Delete()
	})
}

func (l *Loader) Close() error {
	return nil
}

func (mods Modifiers) Apply(opts *options) error {
	for _, m := range mods {
		if err := m(opts); err != nil {
			return err
		}
	}
	return nil
}

func openDB(opts options) (*bolt.DB, error) {
	if opts.path == "" {
		return nil, fmt.Errorf("bbolt path is required")
	}
	if err := os.MkdirAll(filepath.Dir(opts.path), 0770); err != nil {
		return nil, err
	}
	boltOpts := &bolt.Options{}
	if opts.timeout != 0 {
		boltOpts.Timeout = opts.timeout
	}
	return bolt.Open(opts.path, 0660, boltOpts)
}

func ensureFormat(db *bolt.DB, revisions *revision.Generator) error {
	return db.Update(func(tx *bolt.Tx) error {
		metadata := tx.Bucket(metadataBucket)
		if metadata != nil {
			format := metadata.Get(formatKey)
			if !bytes.Equal(format, atomicFormat) {
				return fmt.Errorf("%w: unsupported marker %q", ErrAtomicFormatMismatch, format)
			}
			if revisions == nil {
				return fmt.Errorf("%w: database requires atomic mode", ErrAtomicFormatMismatch)
			}
			return nil
		}
		if revisions == nil {
			return nil
		}

		// Legacy bbolt stores contain raw values. Upgrade every value and install
		// the marker in the same transaction so interrupted migrations roll back.
		if err := tx.ForEach(func(name []byte, bucket *bolt.Bucket) error {
			if bytes.Equal(name, metadataBucket) {
				return nil
			}
			cursor := bucket.Cursor()
			for key, value := cursor.First(); key != nil; key, value = cursor.Next() {
				if value == nil {
					continue
				}
				if err := bucket.Put(key, revision.EncodeData(revisions.New(), value)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		metadata, err := tx.CreateBucket(metadataBucket)
		if err != nil {
			return err
		}
		return metadata.Put(formatKey, atomicFormat)
	})
}

func newLoader(db *bolt.DB, scope string, revisions *revision.Generator) (*Loader, error) {
	scopeBytes := []byte(scope)
	err := db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(scopeBytes)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Loader{db: db, scope: scopeBytes, revisions: revisions}, nil
}

func conflict(key string, version revision.Revision) error {
	return &config.ConflictError{Current: revision.NewDescriptor(config.Key(key), version)}
}

func storeScope(app string, namespaces ...string) (string, error) {
	return config.JoinScope(config.DefaultKeyCodec(), "/", app, namespaces...)
}
