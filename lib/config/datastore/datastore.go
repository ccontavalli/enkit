// Package datastore provides a Store capable of storing configs on datastore.
//
// The entry point is the New function, that allows you to create a Datastore
// object.
//
// The Datastore object can then be used to open as many config stores as
// necessary via the Open function, that can be used anywhere a store.Opener
// is accepted.
//
// The Open function returns a proper Store, implementing the Marshal, Unmarshal,
// and Delete methods.
//
// For example:
//
//	ds, err := datastore.New(WithRng(rng))
//	if err != nil {
//	  ...
//	}
//
//	ids, err := ds.Open("myapp1", "identities")
//	if err != nil { ...
//
//	_, err := ids.Marshal("carlo@enfabrica.net", credentials)
//	if err != nil { ...
//
//	_, err := ids.Marshal("default", credentials)
//	if err != nil { ...
//
//	epts, err := ds.Open("myapp1", "endpoints")
//	if err != nil { ...
//
//	_, err := epts.Marshal("server1", parameters)
//	_, err = epts.Marshal("server2", parameters)
//
// Atomic operations are enabled by default and require an RNG for initializing
// per-record revisions. Applications should normally pass srand.Default; tests
// can pass a deterministic math/rand.Rand. No RNG is required
// when atomic operations are disabled with WithAtomic(false).
//
// Other optional parameters include a ContextGenerator and a KeyInitializer.
//
// A ContextGenerator returns a new context.Context every time it is invoked.
// It can be used to set timeouts for operations, implement cancellations, or simply
// change the context used at run time.
//
// A KeyInitializer generates a datastore.Key based on the parameters passed
// to Open and Marshal. It can be used to map Marshal and Unmarshal operations
// to arbitrary objects in the datastore tree.
//
// To pass google options, a KeyInitializer, or ContextGenerator, you can use
// one of the functional setters with datastore.New(). For example:
//
//	ds, err := datastore.New(WithRng(rng), WithGoogleOptions(opts), WithKeyInitializer(myfunc), WithContextGenerator(mybar))
package datastore

import (
	"context"
	"fmt"
	"os"
	"reflect"

	"github.com/ccontavalli/enkit/lib/srand"

	"cloud.google.com/go/datastore"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/revision"
	"github.com/ccontavalli/enkit/lib/kflags"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

// ContextGenerator is a function capable of initializing or generating a context.
type ContextGenerator func() context.Context

// KeyGenerator is a function capable of generating a datastore key from a Marshal key.
type KeyGenerator func(key string) (*datastore.Key, error)

// KeyInitializer is a function capable of creating a KeyGenerator from Opener parameters.
type KeyInitializer func(app string, namespaces ...string) (KeyGenerator, error)

type Datastore struct {
	Client          *datastore.Client
	InitializeKey   KeyInitializer
	GenerateContext ContextGenerator
	revisions       *revision.Generator
}

// Close releases any resources owned by the datastore client.
func (ds *Datastore) Close() error {
	if ds.Client == nil {
		return nil
	}
	return ds.Client.Close()
}

var KindApp = "app"
var KindNs = "ns"
var KindEl = "el"

// DefaultKeyGenerator generates a key by appending "el=key" to the specified root.
var DefaultKeyGenerator = func(root *datastore.Key) KeyGenerator {
	return func(element string) (*datastore.Key, error) {
		return datastore.NameKey(KindEl, element, root), nil
	}
}

// DefaultKeyInitializer returns a KeyGenerator using "app=myapp,ns=namespace,ns=namespace,..."
// as root based on Open() parameters.
var DefaultKeyInitializer KeyInitializer = func(app string, namespaces ...string) (KeyGenerator, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	root := datastore.NameKey(KindApp, app, nil)
	for _, ns := range namespaces {
		root = datastore.NameKey(KindNs, ns, root)
	}
	return DefaultKeyGenerator(root), nil
}

type options struct {
	project   string
	dsoptions []option.ClientOption

	initializer KeyInitializer
	cgenerator  ContextGenerator
	atomic      bool
	rng         srand.Rand
}

type Modifier func(opt *options) error
type Modifiers []Modifier

// Flags holds configuration options for datastore stores.
type Flags struct {
	// Project specifies the Google Cloud Project ID.
	Project string
}

// DefaultFlags returns a new Flags struct with default values.
func DefaultFlags() *Flags {
	return &Flags{}
}

// Register registers the datastore flags with the provided FlagSet.
func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringVar(&f.Project, prefix+"config-store-datastore-project", f.Project, "Project ID for Datastore config backend (optional, defaults to auto-detect)")
	return f
}

// FromFlags returns a Modifier that applies datastore flags.
func FromFlags(flags *Flags) Modifier {
	return func(opt *options) error {
		if flags == nil {
			return nil
		}
		if flags.Project != "" {
			opt.project = flags.Project
		}
		return nil
	}
}

// WithProject specifies the datastore project name.
func WithProject(project string) Modifier {
	return func(opt *options) error {
		opt.project = project
		return nil
	}
}

func WithKeyInitializer(ki KeyInitializer) Modifier {
	return func(opt *options) error {
		opt.initializer = ki
		return nil
	}
}

func WithGoogleOptions(option ...option.ClientOption) Modifier {
	return func(opt *options) error {
		opt.dsoptions = append(opt.dsoptions, option...)
		return nil
	}
}

func WithContextGenerator(cgenerator ContextGenerator) Modifier {
	return func(opt *options) error {
		opt.cgenerator = cgenerator
		return nil
	}
}

// WithAtomic enables or disables atomic descriptor operations. It is enabled
// by default.
func WithAtomic(enabled bool) Modifier {
	return func(opt *options) error {
		opt.atomic = enabled
		return nil
	}
}

// WithRng sets the RNG used to initialize per-record revisions.
func WithRng(rng srand.Rand) Modifier {
	return func(opt *options) error {
		opt.rng = rng
		return nil
	}
}

func (mods Modifiers) Apply(opt *options) error {
	for _, m := range mods {
		if err := m(opt); err != nil {
			return err
		}
	}
	return nil
}

// DefaultContextGenerator returns a context with no deadline and no cancellation.
var DefaultContextGenerator ContextGenerator = func() context.Context {
	return context.Background()
}

func New(mods ...Modifier) (*Datastore, error) {
	opts := options{initializer: DefaultKeyInitializer, cgenerator: DefaultContextGenerator, project: datastore.DetectProjectID, atomic: true}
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

	client, err := datastore.NewClient(opts.cgenerator(), opts.project, opts.dsoptions...)
	if err != nil {
		return nil, err
	}

	return &Datastore{
		Client:          client,
		InitializeKey:   opts.initializer,
		GenerateContext: opts.cgenerator,
		revisions:       revisions,
	}, nil
}

func (ds *Datastore) Open(app string, namespaces ...string) (config.Store, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	generator, err := ds.InitializeKey(app, namespaces...)
	if err != nil {
		return nil, err
	}

	return &Storer{Parent: ds, GenerateKey: generator, GenerateContext: ds.GenerateContext, revisions: ds.revisions}, nil
}

// Explore returns a store that lists child namespaces under the provided path.
func (ds *Datastore) Explore(app string, namespaces ...string) (config.Explorer, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	generator, err := ds.InitializeKey(app, namespaces...)
	if err != nil {
		return nil, err
	}
	return &explorator{
		parent:          ds,
		app:             app,
		base:            append([]string(nil), namespaces...),
		GenerateKey:     generator,
		GenerateContext: ds.GenerateContext,
	}, nil
}

func (ds *Datastore) ParsePath(path string) (config.ParsedPath, error) {
	return config.DefaultParsePath(path)
}

type explorator struct {
	parent          *Datastore
	app             string
	base            []string
	GenerateKey     KeyGenerator
	GenerateContext ContextGenerator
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

	baseKey, err := s.GenerateKey("")
	if err != nil {
		return nil, err
	}
	if baseKey.Parent == nil {
		return nil, fmt.Errorf("namespace base key missing parent")
	}

	q := datastore.NewQuery(baseKey.Kind).Ancestor(baseKey.Parent).KeysOnly()
	keys, err := s.parent.Client.GetAll(s.GenerateContext(), q, nil)
	if err != nil {
		return nil, err
	}

	childSet := map[string]struct{}{}
	for _, key := range keys {
		if child := namespaceChild(baseKey.Parent, key); child != "" {
			childSet[child] = struct{}{}
		}
	}

	descs := config.SortedNamespaceDescriptors(s.base, config.KeysFromSet(childSet))
	return opts.Finalize(nil, descs, 0)
}

func (s *explorator) Delete(desc config.Descriptor) error {
	path := config.NamespacePathFromDescriptor(s.base, desc)
	generator, err := s.parent.InitializeKey(s.app, path...)
	if err != nil {
		return err
	}
	targetKey, err := generator("")
	if err != nil {
		return err
	}
	if targetKey.Parent == nil {
		return fmt.Errorf("namespace key missing parent")
	}

	q := datastore.NewQuery(targetKey.Kind).Ancestor(targetKey.Parent).KeysOnly()
	keys, err := s.parent.Client.GetAll(s.GenerateContext(), q, nil)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return os.ErrNotExist
	}
	return s.parent.Client.DeleteMulti(s.GenerateContext(), keys)
}

func (s *explorator) Close() error { return nil }

func namespaceChild(base *datastore.Key, key *datastore.Key) string {
	parent := key.Parent
	if parent == nil {
		return ""
	}
	path := make([]*datastore.Key, 0, 4)
	for k := parent; k != nil; k = k.Parent {
		path = append(path, k)
		if datastoreKeyEqual(k, base) {
			break
		}
	}
	if len(path) == 0 || !datastoreKeyEqual(path[len(path)-1], base) {
		return ""
	}
	if len(path) < 2 {
		return ""
	}
	return datastoreKeyString(path[len(path)-2])
}

func datastoreKeyString(key *datastore.Key) string {
	if key.Name != "" {
		return key.Name
	}
	return fmt.Sprintf("%d", key.ID)
}

func datastoreKeyEqual(a, b *datastore.Key) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Kind != b.Kind || a.Name != b.Name || a.ID != b.ID || a.Namespace != b.Namespace {
		return false
	}
	return datastoreKeyEqual(a.Parent, b.Parent)
}

type Storer struct {
	Parent          *Datastore
	GenerateKey     KeyGenerator
	GenerateContext ContextGenerator
	revisions       *revision.Generator
}

const revisionProperty = "__enkit_revision"

func conflict(key string, current revision.Revision) error {
	return &config.ConflictError{Current: revision.NewDescriptor(config.Key(key), current)}
}

func saveProperties(value interface{}) (datastore.PropertyList, error) {
	var properties []datastore.Property
	var err error
	if saver, ok := value.(datastore.PropertyLoadSaver); ok {
		properties, err = saver.Save()
	} else {
		properties, err = datastore.SaveStruct(value)
	}
	if err != nil {
		return nil, err
	}
	result := make(datastore.PropertyList, 0, len(properties))
	for _, property := range properties {
		if property.Name != revisionProperty {
			result = append(result, property)
		}
	}
	return result, nil
}

func withRevision(properties datastore.PropertyList, value revision.Revision) datastore.PropertyList {
	result := append(datastore.PropertyList(nil), properties...)
	return append(result, datastore.Property{Name: revisionProperty, Value: value.Encode(), NoIndex: true})
}

func loadProperties(properties datastore.PropertyList, value interface{}) error {
	data := make([]datastore.Property, 0, len(properties))
	for _, property := range properties {
		if property.Name == revisionProperty {
			continue
		}
		data = append(data, property)
	}
	var err error
	if loader, ok := value.(datastore.PropertyLoadSaver); ok {
		err = loader.Load(data)
	} else {
		err = datastore.LoadStruct(value, data)
	}
	return err
}

func propertyRevision(properties datastore.PropertyList) (revision.Revision, error) {
	for _, property := range properties {
		if property.Name == revisionProperty {
			encoded, ok := property.Value.([]byte)
			if !ok {
				return revision.Revision{}, fmt.Errorf("invalid datastore config revision type %T", property.Value)
			}
			return revision.Decode(encoded)
		}
	}
	return revision.Revision{}, fmt.Errorf("datastore config revision is missing")
}

func (s *Storer) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	key, err := s.GenerateKey("")
	if err != nil {
		return nil, err
	}

	q := datastore.NewQuery(key.Kind).Ancestor(key.Parent)
	if opts.StartFrom != "" {
		startKey, err := s.GenerateKey(opts.StartFrom)
		if err != nil {
			return nil, err
		}
		q = q.Filter("__key__ >=", startKey)
	}
	if opts.Offset > 0 {
		q = q.Offset(opts.Offset)
	}
	if opts.Limit > 0 {
		q = q.Limit(opts.Limit)
	}

	callback, needsData := opts.SelectedCallback()
	if callback != nil && !needsData {
		iter := s.Parent.Client.Run(s.GenerateContext(), q.KeysOnly())
		for {
			key, err := iter.Next(nil)
			if err == iterator.Done {
				break
			}
			if err != nil {
				return nil, err
			}
			if err := callback(config.Key(key.Name), nil); err != nil {
				return nil, err
			}
		}
		return opts.Finalize(s, nil, config.OptimizedStartFrom|config.OptimizedOffsetLimit)
	}

	keys, err := s.Parent.Client.GetAll(s.GenerateContext(), q.KeysOnly(), nil)
	if err != nil {
		return nil, err
	}

	result := []config.Descriptor{}
	for _, key := range keys {
		result = append(result, config.Key(key.Name))
	}
	return opts.Finalize(s, result, config.OptimizedStartFrom|config.OptimizedOffsetLimit)
}
func (s *Storer) Marshal(descriptor config.Descriptor, value interface{}) (config.Descriptor, error) {
	if reflect.ValueOf(value).Kind() != reflect.Ptr {
		vp := reflect.New(reflect.TypeOf(value))
		vp.Elem().Set(reflect.ValueOf(value))
		value = vp.Interface()
	}

	if descriptor == nil {
		return nil, fmt.Errorf("invalid key: <nil>")
	}
	observed, hasObservation := descriptor.(*revision.Descriptor)
	name := descriptor.Key()
	atomicDesc, atomic := descriptor.(config.AtomicDescriptor)
	key, err := s.GenerateKey(name)
	if err != nil {
		return nil, err
	}

	if atomic && s.revisions == nil {
		return nil, config.ErrAtomicUnsupported
	}
	if s.revisions == nil {
		_, err := s.Parent.Client.Put(s.GenerateContext(), key, value)
		if err != nil {
			return nil, err
		}
		return descriptor, nil
	}
	properties, err := saveProperties(value)
	if err != nil {
		return nil, err
	}

	var writtenRevision revision.Revision
	_, err = s.Parent.Client.RunInTransaction(s.GenerateContext(), func(tx *datastore.Transaction) error {
		var current datastore.PropertyList
		dataErr := tx.Get(key, &current)
		if dataErr != nil && dataErr != datastore.ErrNoSuchEntity {
			return dataErr
		}
		var next revision.Revision
		if dataErr == datastore.ErrNoSuchEntity {
			if hasObservation {
				return config.ErrConflict
			}
			next = s.revisions.New()
		} else {
			currentRevision, err := propertyRevision(current)
			if err != nil {
				return err
			}
			if atomic && !hasObservation {
				return conflict(name, currentRevision)
			}
			if hasObservation && !currentRevision.Equal(observed.Revision()) {
				return conflict(name, currentRevision)
			}
			next = currentRevision.Next()
		}
		versioned := withRevision(properties, next)
		_, err := tx.Put(key, &versioned)
		if err == nil {
			writtenRevision = next
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	base := descriptor
	if atomic {
		base = atomicDesc.Unwrap()
	}
	return revision.NewDescriptor(base, writtenRevision), nil
}

func (s *Storer) Unmarshal(desc config.Descriptor, value interface{}) (config.Descriptor, error) {
	if desc == nil {
		return nil, fmt.Errorf("invalid key: <nil>")
	}
	name := desc.Key()
	atomic := config.IsAtomic(desc)
	key, err := s.GenerateKey(name)
	if err != nil {
		return nil, err
	}

	if atomic && s.revisions == nil {
		return nil, config.ErrAtomicUnsupported
	}
	if s.revisions == nil {
		if err := s.Parent.Client.Get(s.GenerateContext(), key, value); err != nil {
			if err == datastore.ErrNoSuchEntity {
				return nil, os.ErrNotExist
			}
			return nil, err
		}
		return config.Key(name), nil
	}

	var properties datastore.PropertyList
	if !atomic {
		if err := s.Parent.Client.Get(s.GenerateContext(), key, &properties); err != nil {
			if err == datastore.ErrNoSuchEntity {
				return nil, os.ErrNotExist
			}
			return nil, err
		}
		if err := loadProperties(properties, value); err != nil {
			return nil, err
		}
		return config.Key(name), nil
	}

	if err := s.Parent.Client.Get(s.GenerateContext(), key, &properties); err != nil {
		if err == datastore.ErrNoSuchEntity {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	if err := loadProperties(properties, value); err != nil {
		return nil, err
	}
	current, err := propertyRevision(properties)
	if err != nil {
		return nil, err
	}
	return revision.NewDescriptor(config.Key(name), current), nil
}

func (s *Storer) Delete(descriptor config.Descriptor) error {
	if descriptor == nil {
		return fmt.Errorf("invalid key: <nil>")
	}
	observed, hasObservation := descriptor.(*revision.Descriptor)
	name := descriptor.Key()
	atomic := config.IsAtomic(descriptor)
	key, err := s.GenerateKey(name)
	if err != nil {
		return err
	}

	if atomic && s.revisions == nil {
		return config.ErrAtomicUnsupported
	}
	if s.revisions == nil {
		return s.Parent.Client.Delete(s.GenerateContext(), key)
	}
	if atomic {
		if !hasObservation {
			return config.ErrInvalidAtomicDescriptor
		}
		_, err = s.Parent.Client.RunInTransaction(s.GenerateContext(), func(tx *datastore.Transaction) error {
			var current datastore.PropertyList
			if err := tx.Get(key, &current); err != nil {
				if err == datastore.ErrNoSuchEntity {
					return config.ErrConflict
				}
				return err
			}
			currentRevision, err := propertyRevision(current)
			if err != nil {
				return err
			}
			if !currentRevision.Equal(observed.Revision()) {
				return conflict(name, currentRevision)
			}
			return tx.Delete(key)
		})
		return err
	}
	_, err = s.Parent.Client.RunInTransaction(s.GenerateContext(), func(tx *datastore.Transaction) error {
		var current datastore.PropertyList
		if err := tx.Get(key, &current); err != nil {
			if err == datastore.ErrNoSuchEntity {
				return os.ErrNotExist
			}
			return err
		}
		return tx.Delete(key)
	})
	return err
}

func (s *Storer) Close() error {
	return nil
}
