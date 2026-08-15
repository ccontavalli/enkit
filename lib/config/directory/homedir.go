// Config loaders to read/write files in directories.
package directory

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"sync"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/kirsle/configdir"
)

type DirectoryStore struct {
	path     string
	keyCodec config.KeyCodec
	atomic   bool
	mu       sync.Mutex
	closed   bool
	root     *os.Root
}

// Returns the absolute path to a specific folder within the
// system default configuration directory for the current user.
//
// On Linux systems, this generally means ~/.config/<app>/<namespace>
func GetConfigDir(app string, namespaces ...string) (string, error) {
	components, err := config.EncodeScope(config.DefaultKeyCodec(), app, namespaces...)
	if err != nil {
		return "", err
	}
	return configDirForEncodedScope(components)
}

func configDirForEncodedScope(components []string) (string, error) {
	dir := configdir.LocalConfig(components...)
	if !filepath.IsAbs(dir) {
		user, err := user.Current()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(user.HomeDir, dir)
	}

	return dir, nil
}

// OpenHomeDir returns a Loader capable of loading and creating config
// files in the system default configuration directory for the current
// user.
//
// On Linux systems, this generally means ~/.config/<app>/<namespace>/.
func OpenHomeDir(app string, namespaces ...string) (*DirectoryStore, error) {
	dir, err := GetConfigDir(app, namespaces...)
	if err != nil {
		return nil, err
	}

	return &DirectoryStore{path: dir, keyCodec: config.DefaultKeyCodec(), atomic: atomicPlatformSupported}, nil
}

// Refresh values cached by OpenHomeDir.
//
// Internally, OpenHomeDir caches some of the computed paths. Refresh() will cause
// those paths to be re-computed.
//
// Don't bother calling Refresh() unless your project mingles with the HOME
// environment variable, or variables like XDG_CONFIG_HOME.
func Refresh() {
	configdir.Refresh()
}

// OpenDir returns a Loader capable of loading and creating config
// files in the specified directory.
func OpenDir(base string, sub ...string) (*DirectoryStore, error) {
	path := filepath.Join(append([]string{base}, sub...)...)
	return &DirectoryStore{path: path, keyCodec: config.DefaultKeyCodec(), atomic: atomicPlatformSupported}, nil
}

type atomicDescriptor struct {
	config.AtomicDescriptorBase
	info fs.FileInfo
}

func (hd *DirectoryStore) List(mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	callback, needsData := opts.SelectedCallback()
	root, err := hd.currentRoot(false)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if callback != nil && !needsData && opts.StartFrom == "" && opts.Offset == 0 && opts.Limit == 0 {
		dir, err := root.Open(".")
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		for {
			files, readErr := dir.ReadDir(256)
			for _, file := range files {
				if !file.Type().IsRegular() {
					continue
				}
				name, err := hd.keyCodec.Decode(file.Name())
				if err != nil {
					return nil, err
				}
				if err := callback(config.Key(name), nil); err != nil {
					return nil, err
				}
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			if readErr != nil {
				return nil, readErr
			}
		}
		return opts.FinalizeKeys(hd.Read, nil, 0)
	}
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	paths := []string{}
	for _, file := range files {
		if !file.Type().IsRegular() {
			continue
		}
		name, err := hd.keyCodec.Decode(file.Name())
		if err != nil {
			return nil, err
		}
		paths = append(paths, name)
	}
	sort.Strings(paths)
	return opts.FinalizeKeys(hd.Read, paths, 0)
}

func (hd *DirectoryStore) Delete(desc config.Descriptor) error {
	observed, hasObservation := desc.(*atomicDescriptor)
	atomic := config.IsAtomic(desc)
	if atomic && !hd.atomic {
		return config.ErrAtomicUnsupported
	}
	name, err := hd.keyCodec.Encode(desc.Key())
	if err != nil {
		return err
	}
	root, err := hd.currentRoot(false)
	if err != nil {
		return err
	}
	if hasObservation {
		return deleteLocked(root, name, observed)
	}
	if atomic {
		return config.ErrInvalidAtomicDescriptor
	}
	if !hd.atomic {
		return root.Remove(name)
	}
	return deleteLocked(root, name, nil)
}

func (hd *DirectoryStore) Read(desc config.Descriptor) (config.Descriptor, []byte, error) {
	atomic := config.IsAtomic(desc)
	if atomic && !hd.atomic {
		return nil, nil, config.ErrAtomicUnsupported
	}
	name, err := hd.keyCodec.Encode(desc.Key())
	if err != nil {
		return nil, nil, err
	}
	root, err := hd.currentRoot(false)
	if err != nil {
		return nil, nil, err
	}
	if !atomic {
		data, err := root.ReadFile(name)
		if err != nil {
			return nil, nil, err
		}
		return config.Key(desc.Key()), data, nil
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	logical := config.Descriptor(config.Key(desc.Key()))
	return &atomicDescriptor{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: logical},
		info:                 info,
	}, data, nil
}

func (hd *DirectoryStore) Write(desc config.Descriptor, data []byte) (result config.Descriptor, resultErr error) {
	expected, hasObservation := desc.(*atomicDescriptor)
	atomicDesc, atomic := desc.(config.AtomicDescriptor)
	if atomic && !hd.atomic {
		return nil, config.ErrAtomicUnsupported
	}
	name, err := hd.keyCodec.Encode(desc.Key())
	if err != nil {
		return nil, err
	}
	root, err := hd.currentRoot(true)
	if err != nil {
		return nil, err
	}

	atomicCreate := atomic && !hasObservation

	// Stage the complete contents before publishing them with link or rename.
	tmpName, tmp, err := createTempFile(hd.path, name)
	if err != nil {
		return nil, err
	}
	defer func() {
		removeErr := root.Remove(tmpName)
		if resultErr == nil && removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			result = nil
			resultErr = removeErr
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	writtenInfo, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}

	switch {
	case atomicCreate:
		err = createExclusive(root, tmpName, name)
	case hd.atomic:
		err = publishLocked(root, tmpName, name, expected)
	default:
		err = root.Rename(tmpName, name)
	}
	if err != nil {
		return nil, err
	}
	if hd.atomic {
		base := desc
		if atomic {
			base = atomicDesc.Unwrap()
		}
		return &atomicDescriptor{
			AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: base},
			info:                 writtenInfo,
		}, nil
	}
	return desc, nil
}

func (hd *DirectoryStore) Close() error {
	hd.mu.Lock()
	root := hd.root
	hd.closed = true
	hd.mu.Unlock()

	if root == nil {
		return nil
	}
	return root.Close()
}

func (hd *DirectoryStore) Reader(desc config.Descriptor) (io.ReadCloser, error) {
	if config.IsAtomic(desc) {
		return nil, config.ErrInvalidAtomicDescriptor
	}
	name, err := hd.keyCodec.Encode(desc.Key())
	if err != nil {
		return nil, err
	}
	root, err := hd.currentRoot(false)
	if err != nil {
		return nil, err
	}
	return root.Open(name)
}

type atomicFileWriter struct {
	root      *os.Root
	file      *os.File
	tmpName   string
	finalName string
	store     *DirectoryStore
}

func (w *atomicFileWriter) Write(p []byte) (int, error) {
	return w.file.Write(p)
}

func (w *atomicFileWriter) Seek(offset int64, whence int) (int64, error) {
	return w.file.Seek(offset, whence)
}

func (w *atomicFileWriter) Commit() error {
	if err := w.file.Close(); err != nil {
		w.root.Remove(w.tmpName)
		return err
	}
	var err error
	if w.store.atomic {
		err = publishLocked(w.root, w.tmpName, w.finalName, nil)
	} else {
		err = w.root.Rename(w.tmpName, w.finalName)
	}
	if err != nil {
		w.root.Remove(w.tmpName)
		return err
	}
	return nil
}

func (w *atomicFileWriter) Abort() error {
	closeErr := w.file.Close()
	removeErr := w.root.Remove(w.tmpName)
	if os.IsNotExist(removeErr) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}

func (hd *DirectoryStore) Writer(desc config.Descriptor) (config.StreamWriter, error) {
	if config.IsAtomic(desc) {
		return nil, config.ErrInvalidAtomicDescriptor
	}
	name, err := hd.keyCodec.Encode(desc.Key())
	if err != nil {
		return nil, err
	}
	root, err := hd.currentRoot(true)
	if err != nil {
		return nil, err
	}
	tmpName, tmp, err := createTempFile(hd.path, name)
	if err != nil {
		return nil, err
	}
	return &atomicFileWriter{
		root:      root,
		file:      tmp,
		tmpName:   tmpName,
		finalName: name,
		store:     hd,
	}, nil
}

// createExclusive publishes tmpName at name only if name does not exist.
func createExclusive(root *os.Root, tmpName, name string) error {
	err := root.Link(tmpName, name)
	if errors.Is(err, fs.ErrExist) {
		return config.ErrConflict
	}
	return err
}

// publishLocked replaces name with tmpName after validating the expected file.
func publishLocked(root *os.Root, tmpName, name string, expected *atomicDescriptor) error {
	return mutateLocked(root, name, expected, func() error {
		return root.Rename(tmpName, name)
	})
}

// deleteLocked removes name after validating the expected file.
func deleteLocked(root *os.Root, name string, expected *atomicDescriptor) error {
	return mutateLocked(root, name, expected, func() error {
		return root.Remove(name)
	})
}

// mutateLocked locks the file currently at name, verifies that the pathname
// still identifies that file, and invokes mutate. An unconditional mutation
// retries when the pathname changed while waiting for the inode lock.
func mutateLocked(root *os.Root, name string, expected *atomicDescriptor, mutate func() error) error {
	for {
		file, err := root.Open(name)
		if err != nil {
			if os.IsNotExist(err) {
				if expected != nil {
					return config.ErrConflict
				}
				return mutate()
			}
			return err
		}
		if err := lockFile(file); err != nil {
			_ = file.Close()
			return err
		}

		lockedInfo, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return err
		}
		pathInfo, err := root.Stat(name)
		if err != nil {
			_ = file.Close()
			if !os.IsNotExist(err) {
				return err
			}
			if expected != nil {
				return config.ErrConflict
			}
			continue
		}
		if !os.SameFile(lockedInfo, pathInfo) {
			_ = file.Close()
			if expected != nil {
				return conflict(expected, pathInfo)
			}
			continue
		}
		if expected != nil && !sameVersion(expected.info, pathInfo) {
			_ = file.Close()
			return conflict(expected, pathInfo)
		}

		err = mutate()
		_ = file.Close()
		return err
	}
}

func conflict(expected *atomicDescriptor, current fs.FileInfo) error {
	return &config.ConflictError{Current: &atomicDescriptor{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: config.Key(expected.Key())},
		info:                 current,
	}}
}

func sameVersion(left, right fs.FileInfo) bool {
	// Directory revisions use filesystem identity, size, and modification time.
	// Filesystems that rapidly reuse inodes with coarse timestamps can therefore
	// admit a rare delete/recreate ABA match.
	return os.SameFile(left, right) && left.Size() == right.Size() && left.ModTime() == right.ModTime()
}

func (hd *DirectoryStore) currentRoot(create bool) (*os.Root, error) {
	hd.mu.Lock()
	defer hd.mu.Unlock()
	if hd.closed {
		return nil, fs.ErrClosed
	}
	if hd.root != nil {
		return hd.root, nil
	}
	if create {
		if err := os.MkdirAll(hd.path, 0770); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(hd.path)
	if err != nil {
		return nil, err
	}
	hd.root = root
	return root, nil
}

func createTempFile(dir string, name string) (string, *os.File, error) {
	prefix := filepath.Base(name)
	if prefix == "" || prefix == "." {
		prefix = "config"
	}
	file, err := os.CreateTemp(dir, fmt.Sprintf(".%s.tmp.*", prefix))
	if err != nil {
		return "", nil, err
	}
	return filepath.Base(file.Name()), file, nil
}
