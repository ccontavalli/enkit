package config

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type multiLockTestDescriptor struct {
	AtomicDescriptorBase
	revision uint64
}

type multiLockTestEntry struct {
	data     []byte
	revision uint64
}

type multiLockTestLoader struct {
	mu      sync.Mutex
	entries map[string]multiLockTestEntry
}

func newMultiLockTestLoader() *multiLockTestLoader {
	return &multiLockTestLoader{entries: map[string]multiLockTestEntry{}}
}

func (l *multiLockTestLoader) List(...ListModifier) ([]string, error) { return nil, nil }

func (l *multiLockTestLoader) Read(desc Descriptor) (Descriptor, []byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[desc.Key()]
	if !ok {
		return nil, nil, os.ErrNotExist
	}
	result := Descriptor(Key(desc.Key()))
	if atomic, ok := desc.(AtomicDescriptor); ok {
		result = &multiLockTestDescriptor{
			AtomicDescriptorBase: AtomicDescriptorBase{Descriptor: atomic.Unwrap()},
			revision:             entry.revision,
		}
	}
	return result, append([]byte(nil), entry.data...), nil
}

func (l *multiLockTestLoader) Write(desc Descriptor, data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	current, found := l.entries[desc.Key()]
	observed, hasObservation := desc.(*multiLockTestDescriptor)
	if hasObservation {
		if !found || observed.revision != current.revision {
			return ErrConflict
		}
	} else if IsAtomic(desc) && found {
		return ErrConflict
	}
	current.revision++
	current.data = append([]byte(nil), data...)
	l.entries[desc.Key()] = current
	return nil
}

func (l *multiLockTestLoader) Delete(desc Descriptor) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	current, found := l.entries[desc.Key()]
	if !found {
		return os.ErrNotExist
	}
	if observed, ok := desc.(*multiLockTestDescriptor); ok && observed.revision != current.revision {
		return ErrConflict
	}
	delete(l.entries, desc.Key())
	return nil
}

func (*multiLockTestLoader) Close() error { return nil }

func TestMultiMutationLockOptions(t *testing.T) {
	loader := newMultiLockTestLoader()
	defaults := OpenMulti(loader, marshal.Json)
	assert.Equal(t, DefaultMultiLockRetry, defaults.lockRetry)
	assert.Equal(t, DefaultMultiLockTimeout, defaults.lockTimeout)

	retry := 23 * time.Millisecond
	timeout := 37 * time.Second
	now := time.Date(2026, time.August, 14, 12, 0, 0, 0, time.UTC)
	store := OpenMultiWithOptions(
		loader,
		[]marshal.FileMarshaller{marshal.Json},
		WithMultiLockRetry(retry),
		WithMultiLockTimeout(timeout),
		WithTimeSource(func() time.Time { return now }),
	)
	assert.Equal(t, retry, store.lockRetry)
	assert.Equal(t, timeout, store.lockTimeout)

	key := Key("item" + multiLockSuffix)
	desc, err := store.acquireMutationLock(key, now.Add(timeout))
	require.NoError(t, err)
	_, data, err := loader.Read(Atomic(key))
	require.NoError(t, err)
	assert.False(t, multiLockExpired(data, now.Add(timeout-time.Nanosecond)))
	assert.True(t, multiLockExpired(data, now.Add(timeout)))
	require.NoError(t, loader.Delete(desc))
}

func TestMultiMutationLockCannotReleaseSuccessor(t *testing.T) {
	loader := newMultiLockTestLoader()
	now := time.Date(2026, time.August, 14, 12, 0, 0, 0, time.UTC)
	store := OpenMultiWithOptions(
		loader,
		[]marshal.FileMarshaller{marshal.Json},
		WithTimeSource(func() time.Time { return now }),
	)
	key := Key("item" + multiLockSuffix)

	desc, err := store.acquireMutationLock(key, now.Add(store.lockTimeout))
	require.NoError(t, err)

	require.NoError(t, loader.Write(desc, encodeMultiLock(now.Add(-time.Second))))
	successor, err := store.acquireMutationLock(key, now.Add(store.lockTimeout))
	require.NoError(t, err)

	assert.ErrorIs(t, loader.Delete(desc), ErrConflict)
	current, _, err := loader.Read(Atomic(key))
	require.NoError(t, err)
	assert.Equal(t, successor.(*multiLockTestDescriptor).revision, current.(*multiLockTestDescriptor).revision)
	require.NoError(t, loader.Delete(successor))
}

func TestMultiMutationLockUsesTimeSourceForDeadline(t *testing.T) {
	loader := newMultiLockTestLoader()
	now := time.Date(2026, time.August, 14, 12, 0, 0, 0, time.UTC)
	store := OpenMultiWithOptions(
		loader,
		[]marshal.FileMarshaller{marshal.Json},
		WithTimeSource(func() time.Time { return now }),
	)
	key := Key("item" + multiLockSuffix)
	require.NoError(t, loader.Write(Atomic(key), encodeMultiLock(now.Add(time.Hour))))

	_, err := store.acquireMutationLock(key, now)
	assert.ErrorContains(t, err, "is still held")
}
