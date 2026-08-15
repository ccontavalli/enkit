// Simple abstractions to read and write configuration parameters by name.
//
// At the heart of the config module there is the `Store` interface, which allows to
// load (Unmarshal) or store (Marshal) a configuration through a unique name.
//
// For example, once you have a Store object, you can store or load a configuration
// with:
//
//	config := Config{
//	    Server: "127.0.0.1",
//	    Port: 53,
//	}
//
//	if _, err := store.Marshal(Key("server-config"), config); err != nil {
//	   ...
//	}
//
//	... load it later ...
//
//	if _, err := store.Unmarshal(Key("server-config"), &config); err != nil {
//	   ...
//	}
//
// Naming convention:
// - New* returns a Workspace (StoreWorkspace or LoaderWorkspace).
// - Open* returns a Store or Loader.
// - Workspace.Open returns Store or Loader based on the interface.
//
// Workspace.Open selects application and namespace hierarchy. Application and
// explicit namespace components must be non-empty; '/' within one component is
// data, not another hierarchy boundary. Store and Loader keys are likewise flat
// logical strings, so '/' inside a key does not select another namespace.
//
// Every workspace boundary validates logical scope components with
// ValidateScope. Concrete storage backends then encode components independently
// and join their physical representations when their storage model requires it.
// Logical wrappers delegate that physical work to the wrapped backend and must
// not encode components or flat keys again.
//
// The "server-config" string is ... just a string. A key by which the configuration
// is known by. Different Store implementations will use it differently: they may
// turn it into a file name, into the key of a database, ...
//
// Internally, a `Store` does two things:
//  1. It converts your config object into some binary blob (marshal, unmarshal).
//  2. It reads and writes this blob somewhere.
//
// Some databases and config stores use their own marshalling mechanism, while
// others have no built in marshalling, and rely on a standard mechanism like
// a json, yaml, or gob encoder.
//
// If you need to store configs on a file system or database that does not have
// a native marshalling/unmarshalling scheme, you can implement the `Loader`
// interface, and then use OpenSimple() or OpenMulti() to turn a Loader into a Store.
// If you have a LoaderWorkspace, use NewSimple() or NewMulti() to turn it into a StoreWorkspace.
//
// OpenSimple and OpenMulti wrap a store around an object capable of using one
// of the standard encoders/decoders provided by go.
package config

import (
	"errors"
	"fmt"
	"io"
)

var (
	// ErrConflict indicates that an atomic create, update, or delete condition
	// no longer matches the stored object.
	ErrConflict error = &ConflictError{}
	// ErrAtomicUnsupported indicates that the selected backend cannot perform
	// the requested atomic operation.
	ErrAtomicUnsupported = errors.New("config: atomic operations are unsupported")
	// ErrAtomicWriteUnobserved indicates that the backend committed an atomic
	// write but could not return a strong observation for its result.
	ErrAtomicWriteUnobserved = fmt.Errorf("config: atomic write committed without an observation: %w", ErrAtomicUnsupported)
	// ErrInvalidAtomicDescriptor indicates that an atomic operation requires a
	// backend observation but was passed only a request descriptor.
	ErrInvalidAtomicDescriptor = errors.New("config: invalid atomic descriptor")
)

// ConflictError indicates that an atomic mutation condition failed. Current is
// set when the backend already observed a descriptor for the current object;
// callers must not assume that it is always available.
type ConflictError struct {
	Current Descriptor
}

func (e *ConflictError) Error() string {
	return "config: atomic condition failed"
}

// Is makes every ConflictError match ErrConflict.
func (e *ConflictError) Is(target error) bool {
	_, ok := target.(*ConflictError)
	return ok
}

// Represents an entry in a store.
//
// The Key() method returns the original string that was used to Marshal
// or Unamrshal the entry. Some config stores allow the same key to be
// stored in multiple entries, typically under error conditions or When
// some undesired/unexpcted condition happen (for example, if multiple
// files are allowed, and a key/value was saved first as json and then
// as toml, or a database is not configured correctly for unique keys).
//
// Descriptors allow to handle this cleanly: a descriptor always
// refers to a precise entry in the Database, so operations like
// Marshal or Delete on the Descriptor are guaranteed to work on the
// correct entry.
//
// Additionally, and more importantly, some database engines or use
// cases require transforming the key to be suitably indexed in the
// database. For example, by encrypting it, by escaping invalid
// characters, or similar. The Descriptor interface abstracts those
// mechanics.
type Descriptor interface {
	Key() string
}

// AtomicDescriptor requests or carries atomic state for one object.
//
// Atomic descriptor support is EXPERIMENTAL. Its API, guarantees, and backend
// availability may change.
//
// Implementations returned by reads keep their version state private. Unwrap
// returns the descriptor one layer down; for requests and leaf backends that
// is the logical descriptor, while wrapper observations return their exact
// underlying observation.
type AtomicDescriptor interface {
	Descriptor
	Unwrap() Descriptor
}

// AtomicDescriptorBase supplies the common AtomicDescriptor implementation.
// Descriptor is the descriptor one layer inward. For requests and leaf backend
// observations, that is also the logical descriptor. Layered descriptors embed
// the base and override Key with their own concrete logical fields.
type AtomicDescriptorBase struct {
	Descriptor
}

func (d AtomicDescriptorBase) Unwrap() Descriptor { return d.Descriptor }

// IsAtomic reports whether desc requests or carries atomic state.
func IsAtomic(desc Descriptor) bool {
	_, ok := desc.(AtomicDescriptor)
	return ok
}

type atomicRequest struct {
	AtomicDescriptorBase
}

// ForwardAtomic returns the descriptor a wrapper should pass to its next
// layer. Atomic requests are applied to target, while observations retain the
// exact descriptor returned by that layer.
func ForwardAtomic(desc, target Descriptor) Descriptor {
	switch atomic := desc.(type) {
	case *atomicRequest:
		return Atomic(target)
	case AtomicDescriptor:
		return atomic.Unwrap()
	default:
		return target
	}
}

func atomicLogicalDescriptor(desc Descriptor) Descriptor {
	if request, ok := desc.(*atomicRequest); ok {
		return request.Unwrap()
	}
	return desc
}

func isAtomicRequest(desc Descriptor) bool {
	_, ok := desc.(*atomicRequest)
	return ok
}

// Atomic requests an atomic read or a create-if-absent write. A successful
// atomic read returns a backend-produced descriptor that can be passed to Marshal
// for an update-if-unchanged or Delete for a delete-if-unchanged. Deleting a
// request descriptor without first reading it returns ErrInvalidAtomicDescriptor.
// Atomic is idempotent when desc already carries atomic state.
func Atomic(desc Descriptor) AtomicDescriptor {
	if atomic, ok := desc.(AtomicDescriptor); ok {
		return atomic
	}
	return &atomicRequest{AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: desc}}
}

// Key is a simple Descriptor implementation for flat logical identifiers.
// Slashes are key data; workspace hierarchy is selected through Open.
type Key string

func (k Key) Key() string {
	return string(k)
}

// Opener is any function that is capable of opening a store.
type Opener func(name string, namespace ...string) (Store, error)

// Explorer lists and deletes child namespaces.
type Explorer interface {
	// List returns child namespaces available under the current path.
	List(mods ...ListModifier) ([]Descriptor, error)
	// Delete removes the namespace represented by the descriptor.
	Delete(descriptor Descriptor) error
	// Close releases any resources owned by the namespace store.
	Close() error
}

// LoaderWorkspace opens namespace loaders and provides namespace exploration.
type LoaderWorkspace interface {
	Open(name string, namespace ...string) (Loader, error)
	Explore(name string, namespace ...string) (Explorer, error)
	// ParsePath resolves a user-supplied path using the workspace's native path
	// syntax and returns the namespace root plus descriptor it refers to.
	//
	// Backends may interpret the path differently. Directory-backed workspaces
	// accept filesystem paths rooted under the configured directory, while
	// database-like or in-memory backends typically accept logical app/ns/key
	// paths. The returned descriptor may carry backend-specific metadata such as
	// an explicit requested format; callers should generally pass the ParsedPath
	// back to OpenStore/Bind rather than reconstructing it manually.
	ParsePath(path string) (ParsedPath, error)
	Close() error
}

// StoreWorkspace opens namespace stores and provides namespace exploration.
type StoreWorkspace interface {
	Open(name string, namespace ...string) (Store, error)
	Explore(name string, namespace ...string) (Explorer, error)
	// ParsePath resolves a user-supplied path using the workspace's native path
	// syntax and returns the namespace root plus descriptor it refers to.
	//
	// Backends may interpret the path differently. Directory-backed workspaces
	// accept filesystem paths rooted under the configured directory, while
	// database-like or in-memory backends typically accept logical app/ns/key
	// paths. The returned descriptor may carry backend-specific metadata such as
	// an explicit requested format; callers should generally pass the ParsedPath
	// back to OpenStore/Bind rather than reconstructing it manually.
	ParsePath(path string) (ParsedPath, error)
	Close() error
}

// Store is the interface normally used from this library.
//
// It allows to load config files and store them, by using the Marshal and Unmarshal interface.
type Store interface {
	// List the object names available for unmarshalling.
	List(mods ...ListModifier) ([]Descriptor, error)

	// Marshal saves an object, specified by value, under the name specified in descriptor.
	//
	// descriptor is either a Key, indicating the desired unique name to store the
	// object as, or an object returned by Unmarshal.
	//
	// Using a descriptor returned by Unmarshal guarantees that the object is written
	// in exactly the same location where it was retrieved. This is useful for object
	// stores that allow writing in multiple locations at once.
	//
	// Marshal returns the most precise descriptor the backend has for the written
	// object. The input controls the write precondition; the result describes the
	// post-write state, so an unconditional write may return an atomic observation.
	// If Marshal returns an error, the descriptor is nil.
	Marshal(descriptor Descriptor, value interface{}) (Descriptor, error)

	// Unmarshal will read an object from the config store, and parse it into the value supplied,
	// which should generally be a pointer.
	//
	// Unmarshal returns a descriptor that can be passed back to Marshal to store data into this object.
	//
	// In case the config file cannot be found, os.IsNotExist(error) will return true.
	// If Unmarshal returns an error, the returned descriptor is nil.
	Unmarshal(descriptor Descriptor, value interface{}) (Descriptor, error)

	// Deletes an object.
	//
	// descriptor is either a Key, indicating the desired unique name of the object
	// to delete, or an object returned by Unmarshal.
	//
	// When specifying a Key, Delete guarantees that all copies of the object known
	// by that string are deleted.
	//
	// When specifying a Descriptor, Delete will only delete that one instance of the object.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Delete(descriptor Descriptor) error

	// Close releases any resources owned by the store.
	Close() error
}

// StreamWriter holds a pending raw write.
//
// Written data must remain invisible until Commit succeeds. Commit publishes
// the complete value atomically; if it returns an error, the previous value
// must remain unchanged. Abort discards the pending value without changing any
// previously committed value.
//
// After Commit or Abort is called, the writer must not be used again.
type StreamWriter interface {
	io.Writer
	Commit() error
	Abort() error
}

// Implement the Loader interface to prvoide mechanisms to read and write configuration files.
//
// If you have an object implementing the Loader interface, you can then use
// OpenSimple() or OpenMulti() to turn it into a Store.
type Loader interface {
	// Loader names are flat logical keys. Concrete backends encode names when
	// their physical representation reserves characters such as '/'.
	List(mods ...ListModifier) ([]string, error)

	// Read returns the exact descriptor and raw stored bytes for an object.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	// If Read returns an error, both the descriptor and data are nil.
	Read(descriptor Descriptor) (Descriptor, []byte, error)

	// Write stores raw bytes and returns the most precise resulting descriptor.
	// The input controls the write precondition; the result describes the
	// post-write state, so an unconditional write may return an atomic observation.
	// If Write returns an error, the descriptor is nil.
	Write(descriptor Descriptor, data []byte) (Descriptor, error)

	// Delete removes a stored object.
	//
	// If the object does not exist, os.IsNotExist(error) will return true.
	Delete(descriptor Descriptor) error

	// Close releases any resources owned by the loader.
	Close() error
}

// StreamingLoader is a Loader that can stream descriptor-addressed values.
// Atomic descriptors are not supported by Reader or Writer; config atomic
// operations use Loader.Read and Loader.Write.
type StreamingLoader interface {
	Loader
	Reader(descriptor Descriptor) (io.ReadCloser, error)
	Writer(descriptor Descriptor) (StreamWriter, error)
}
