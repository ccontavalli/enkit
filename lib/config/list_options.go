package config

import (
	"errors"
	"fmt"
	"sort"
)

// ListCallback receives each listed descriptor and, when requested, its raw
// stored data. Data-bearing callbacks receive an AtomicDescriptor when the
// backend supports atomic operations, and an ordinary descriptor otherwise.
// Key-only callbacks receive an ordinary descriptor and nil data.
//
// Backends may invoke callbacks while holding a transaction or lock. Data is
// valid for the duration of the callback; callers that retain it must copy it.
// Re-entering the same store from a callback is not guaranteed to be safe.
type ListCallback func(Descriptor, []byte) error

type ListOptions struct {
	Limit     int
	Offset    int
	StartFrom string
	Unmarshal UnmarshalSpec
	Data      ListCallback
	Key       ListCallback
}

type UnmarshalSpec interface {
	Target() interface{}
	ClearTarget()
	UnmarshalAndCall(desc Descriptor, data []byte, unmarshal func([]byte, interface{}) error) error
	Call(desc Descriptor, value interface{}) error
	NewSlice() interface{}
	SliceItem(slice interface{}, i int) interface{}
}

type UnmarshalSpecT[T any] struct {
	target *T
	fn     func(Descriptor, *T) error
}

func NewUnmarshalSpec[T any](target *T, fn func(Descriptor, *T) error) *UnmarshalSpecT[T] {
	return &UnmarshalSpecT[T]{target: target, fn: fn}
}

func (u *UnmarshalSpecT[T]) Target() interface{} {
	return u.target
}

func (u *UnmarshalSpecT[T]) ClearTarget() {
	var zero T
	*u.target = zero
}

func (u *UnmarshalSpecT[T]) UnmarshalAndCall(desc Descriptor, data []byte, unmarshal func([]byte, interface{}) error) error {
	// Always clear before decoding so missing fields in the next record do not
	// inherit values from the previous one.
	u.ClearTarget()
	if len(data) > 0 {
		if err := unmarshal(data, u.target); err != nil {
			return err
		}
	}
	return u.fn(desc, u.target)
}

func (u *UnmarshalSpecT[T]) Call(desc Descriptor, value interface{}) error {
	return u.fn(desc, value.(*T))
}

func (u *UnmarshalSpecT[T]) NewSlice() interface{} {
	var s []T
	return &s
}

func (u *UnmarshalSpecT[T]) SliceItem(slice interface{}, i int) interface{} {
	return &(*slice.(*[]T))[i]
}

type ListOptimized uint32

const (
	OptimizedStartFrom ListOptimized = 1 << iota
	OptimizedOffsetLimit
	OptimizedUnmarshal
	OptimizedData
)

type ListModifier func(*ListOptions) error

type ListModifiers []ListModifier

func (mods ListModifiers) Apply(opts *ListOptions) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return opts.validateCallbacks()
}

func (opts *ListOptions) validateCallbacks() error {
	count := 0
	if opts.Key != nil {
		count++
	}
	if opts.Data != nil {
		count++
	}
	if opts.Unmarshal != nil {
		count++
	}
	if count > 1 {
		return fmt.Errorf("list result callbacks are mutually exclusive: choose one of WithKey, WithData, or Unmarshal")
	}
	return nil
}

// SelectedCallback returns the configured raw listing callback and whether it
// requires object data.
func (opts *ListOptions) SelectedCallback() (ListCallback, bool) {
	if opts.Key != nil {
		return opts.Key, false
	}
	if opts.Data != nil {
		return opts.Data, true
	}
	return nil, false
}

func WithListOptions(opts ListOptions) ListModifier {
	return func(target *ListOptions) error {
		target.Limit = opts.Limit
		target.Offset = opts.Offset
		target.StartFrom = opts.StartFrom
		if opts.Unmarshal != nil {
			target.Unmarshal = opts.Unmarshal
		}
		if opts.Data != nil {
			target.Data = opts.Data
		}
		if opts.Key != nil {
			target.Key = opts.Key
		}
		return nil
	}
}

func WithLimit(limit int) ListModifier {
	return func(opts *ListOptions) error {
		opts.Limit = limit
		return nil
	}
}

func WithOffset(offset int) ListModifier {
	return func(opts *ListOptions) error {
		opts.Offset = offset
		return nil
	}
}

func WithStartFrom(desc Descriptor) ListModifier {
	return func(opts *ListOptions) error {
		if desc == nil {
			return nil
		}
		opts.StartFrom = desc.Key()
		return nil
	}
}

// Unmarshal configures a callback to receive each decoded value. When the
// backend supports atomic operations, the descriptor identifies the exact
// value passed to the callback.
func Unmarshal[T any](target *T, fn func(Descriptor, *T) error) ListModifier {
	return func(opts *ListOptions) error {
		opts.Unmarshal = NewUnmarshalSpec(target, fn)
		return nil
	}
}

// WithData configures a callback to receive key and raw data during listing.
// When the backend supports atomic operations, the descriptor identifies the
// exact value passed to the callback. It is mutually exclusive with WithKey
// and Unmarshal.
func WithData(fn ListCallback) ListModifier {
	return func(opts *ListOptions) error {
		opts.Data = fn
		return nil
	}
}

// WithKey configures a callback to receive descriptors during listing.
//
// Backends may invoke the callback while enumerating and return no accumulated
// descriptors. Other backends apply it after listing. Data is always nil.
// It is mutually exclusive with WithData and Unmarshal.
func WithKey(fn ListCallback) ListModifier {
	return func(opts *ListOptions) error {
		opts.Key = fn
		return nil
	}
}

func ApplyStartFrom(descs []Descriptor, start string) []Descriptor {
	if start == "" || len(descs) == 0 {
		return descs
	}
	index := sort.Search(len(descs), func(i int) bool {
		return descs[i].Key() >= start
	})
	return descs[index:]
}

func ApplyOffsetLimit(descs []Descriptor, offset int, limit int) []Descriptor {
	start := offset
	if start > len(descs) {
		start = len(descs)
	}
	end := len(descs)
	if limit > 0 && start+limit < end {
		end = start + limit
	}
	return descs[start:end]
}

// ApplyStartFromKeys applies StartFrom on sorted keys.
func ApplyStartFromKeys(keys []string, start string) []string {
	if start == "" || len(keys) == 0 {
		return keys
	}
	index := sort.Search(len(keys), func(i int) bool {
		return keys[i] >= start
	})
	return keys[index:]
}

// ApplyOffsetLimitKeys applies offset/limit on keys.
func ApplyOffsetLimitKeys(keys []string, offset int, limit int) []string {
	start := offset
	if start > len(keys) {
		start = len(keys)
	}
	end := len(keys)
	if limit > 0 && start+limit < end {
		end = start + limit
	}
	return keys[start:end]
}

// Apply applies list options, honoring the optimization bitmask.
func (opts *ListOptions) Apply(descs []Descriptor, optimized ListOptimized) []Descriptor {
	if optimized&OptimizedStartFrom == 0 {
		descs = ApplyStartFrom(descs, opts.StartFrom)
	}
	if optimized&OptimizedOffsetLimit == 0 {
		descs = ApplyOffsetLimit(descs, opts.Offset, opts.Limit)
	}
	return descs
}

// ApplyKeys applies list options to sorted keys, honoring the optimization bitmask.
func (opts *ListOptions) ApplyKeys(keys []string, optimized ListOptimized) []string {
	if optimized&OptimizedStartFrom == 0 {
		keys = ApplyStartFromKeys(keys, opts.StartFrom)
	}
	if optimized&OptimizedOffsetLimit == 0 {
		keys = ApplyOffsetLimitKeys(keys, opts.Offset, opts.Limit)
	}
	return keys
}

// FinalizeKeys applies list options and data callbacks using read.
func (opts *ListOptions) FinalizeKeys(read func(Descriptor) (Descriptor, []byte, error), keys []string, optimized ListOptimized) ([]string, error) {
	keys = opts.ApplyKeys(keys, optimized)
	callback, needsData := opts.SelectedCallback()
	if callback == nil || needsData && optimized&OptimizedData != 0 {
		return keys, nil
	}
	for _, key := range keys {
		desc := Descriptor(Key(key))
		var data []byte
		if needsData {
			var err error
			desc, data, err = readListData(read, desc)
			if err != nil {
				return nil, err
			}
		}
		if err := callback(desc, data); err != nil {
			return nil, err
		}
	}
	return []string{}, nil
}

func readListData(read func(Descriptor) (Descriptor, []byte, error), desc Descriptor) (Descriptor, []byte, error) {
	loaded, data, err := read(Atomic(desc))
	if errors.Is(err, ErrAtomicUnsupported) {
		return read(desc)
	}
	return loaded, data, err
}

// Finalize applies list options and performs unmarshal fallbacks.
func (opts *ListOptions) Finalize(store Store, descs []Descriptor, optimized ListOptimized) ([]Descriptor, error) {
	descs = opts.Apply(descs, optimized)

	if opts.Key != nil {
		for _, desc := range descs {
			if err := opts.Key(desc, nil); err != nil {
				return nil, err
			}
		}
		return []Descriptor{}, nil
	}

	if opts.Unmarshal != nil && optimized&OptimizedUnmarshal == 0 {
		for _, desc := range descs {
			opts.Unmarshal.ClearTarget()
			loaded, err := store.Unmarshal(Atomic(desc), opts.Unmarshal.Target())
			if errors.Is(err, ErrAtomicUnsupported) {
				opts.Unmarshal.ClearTarget()
				loaded, err = store.Unmarshal(desc, opts.Unmarshal.Target())
			}
			if err != nil {
				return nil, err
			}
			if err := opts.Unmarshal.Call(loaded, opts.Unmarshal.Target()); err != nil {
				return nil, err
			}
		}
		return []Descriptor{}, nil
	}

	return descs, nil
}
