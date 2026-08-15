package config

import (
	"strconv"
	"testing"
)

type listTestStore struct{}

func (s listTestStore) List(mods ...ListModifier) ([]Descriptor, error) { return nil, nil }
func (s listTestStore) Marshal(desc Descriptor, _ interface{}) (Descriptor, error) {
	return desc, nil
}
func (s listTestStore) Unmarshal(desc Descriptor, value interface{}) (Descriptor, error) {
	return desc, nil
}
func (s listTestStore) Delete(Descriptor) error { return nil }
func (s listTestStore) Close() error            { return nil }

func makeDescs(n int) []Descriptor {
	out := make([]Descriptor, n)
	for i := 0; i < n; i++ {
		out[i] = Key("k" + strconv.Itoa(i))
	}
	return out
}

func TestFinalizeListOffsetLimit(t *testing.T) {
	opts := &ListOptions{}
	if err := ListModifiers([]ListModifier{
		WithOffset(2),
		WithLimit(3),
	}).Apply(opts); err != nil {
		t.Fatalf("apply options: %v", err)
	}

	descs := makeDescs(10)
	got, err := opts.Finalize(listTestStore{}, descs, 0)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	want := []Descriptor{Key("k2"), Key("k3"), Key("k4")}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i].Key() != want[i].Key() {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestFinalizeListStartFrom(t *testing.T) {
	opts := &ListOptions{}
	if err := ListModifiers([]ListModifier{
		WithStartFrom(Key("k3")),
		WithOffset(1),
		WithLimit(2),
	}).Apply(opts); err != nil {
		t.Fatalf("apply options: %v", err)
	}

	descs := makeDescs(8)
	got, err := opts.Finalize(listTestStore{}, descs, 0)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	want := []Descriptor{Key("k4"), Key("k5")}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i].Key() != want[i].Key() {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestFinalizeListUnmarshalFallback(t *testing.T) {
	var seen []string
	target := &struct{}{}
	opts := &ListOptions{}
	if err := ListModifiers([]ListModifier{
		WithLimit(2),
		Unmarshal(target, func(desc Descriptor, _ *struct{}) error {
			seen = append(seen, desc.Key())
			return nil
		}),
	}).Apply(opts); err != nil {
		t.Fatalf("apply options: %v", err)
	}
	descs := makeDescs(4)
	got, err := opts.Finalize(listTestStore{}, descs, 0)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty descs, got %v", got)
	}
	if len(seen) != 2 || seen[0] != "k0" || seen[1] != "k1" {
		t.Fatalf("unexpected callbacks %v", seen)
	}
}

func TestFinalizeListKeyCallbackReturnsNoAccumulatedDescriptors(t *testing.T) {
	var seen []string
	opts := &ListOptions{}
	if err := ListModifiers([]ListModifier{
		WithKey(func(desc Descriptor, data []byte) error {
			if data != nil {
				t.Fatalf("key callback received data %q", data)
			}
			seen = append(seen, desc.Key())
			return nil
		}),
	}).Apply(opts); err != nil {
		t.Fatalf("apply options: %v", err)
	}

	got, err := opts.Finalize(listTestStore{}, makeDescs(3), 0)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty descriptors, got %v", got)
	}
	if len(seen) != 3 || seen[0] != "k0" || seen[2] != "k2" {
		t.Fatalf("unexpected callbacks %v", seen)
	}
}

func TestSelectedCallbackReportsOnlyDataRequirement(t *testing.T) {
	t.Run("key", func(t *testing.T) {
		var seen string
		opts := &ListOptions{}
		if err := (ListModifiers{
			WithKey(func(desc Descriptor, data []byte) error {
				if data != nil {
					t.Fatalf("key callback received data %q", data)
				}
				seen = desc.Key()
				return nil
			}),
		}).Apply(opts); err != nil {
			t.Fatalf("apply options: %v", err)
		}
		callback, needsData := opts.SelectedCallback()
		if callback == nil {
			t.Fatal("expected callback")
		}
		if needsData {
			t.Fatal("key callback should not require data")
		}
		if err := callback(Key("key"), nil); err != nil {
			t.Fatalf("callback: %v", err)
		}
		if seen != "key" {
			t.Fatalf("callback saw %q, want key", seen)
		}
	})

	t.Run("data", func(t *testing.T) {
		var seen string
		opts := &ListOptions{}
		if err := (ListModifiers{
			WithData(func(desc Descriptor, data []byte) error {
				seen = desc.Key() + "=" + string(data)
				return nil
			}),
		}).Apply(opts); err != nil {
			t.Fatalf("apply options: %v", err)
		}
		callback, needsData := opts.SelectedCallback()
		if callback == nil {
			t.Fatal("expected callback")
		}
		if !needsData {
			t.Fatal("data callback should require data")
		}
		if err := callback(Key("key"), []byte("value")); err != nil {
			t.Fatalf("callback: %v", err)
		}
		if seen != "key=value" {
			t.Fatalf("callback saw %q, want key=value", seen)
		}
	})
}

func TestListResultCallbacksAreMutuallyExclusive(t *testing.T) {
	target := &struct{}{}
	callbacks := []struct {
		name string
		mod  ListModifier
	}{
		{
			name: "key",
			mod:  WithKey(func(Descriptor, []byte) error { return nil }),
		},
		{
			name: "data",
			mod:  WithData(func(Descriptor, []byte) error { return nil }),
		},
		{
			name: "unmarshal",
			mod:  Unmarshal(target, func(Descriptor, *struct{}) error { return nil }),
		},
	}

	for i, left := range callbacks {
		for j, right := range callbacks {
			if i == j {
				continue
			}
			t.Run(left.name+"-then-"+right.name, func(t *testing.T) {
				err := ListModifiers{left.mod, right.mod}.Apply(&ListOptions{})
				if err == nil {
					t.Fatal("expected mutually exclusive callback error")
				}
			})
		}
	}
}

func TestWithListOptionsRejectsMultipleResultCallbacks(t *testing.T) {
	err := ListModifiers{
		WithListOptions(ListOptions{
			Key:  func(Descriptor, []byte) error { return nil },
			Data: func(Descriptor, []byte) error { return nil },
		}),
	}.Apply(&ListOptions{})
	if err == nil {
		t.Fatal("expected mutually exclusive callback error")
	}
}
