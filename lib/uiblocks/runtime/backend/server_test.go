package runtimebackend

import "testing"

func TestNewServerRequiresCollector(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatalf("NewServer(nil) did not panic")
		}
	}()
	_ = NewServer(nil)
}

func TestNewServerUsesCollector(t *testing.T) {
	collector := NewCollector(WithProcessEnabled(false))
	server := NewServer(collector)
	if server.collector != collector {
		t.Fatalf("server collector = %p, want %p", server.collector, collector)
	}
}
