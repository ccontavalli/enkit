// Package revision implements revisions for config backends that generate
// and persist their own optimistic-concurrency tokens.
package revision

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"sync"

	"github.com/ccontavalli/enkit/lib/config"
)

const (
	// Size is the canonical encoded revision size in bytes.
	Size = 8
	// MaxInt64 and MinInt64 are the points where SQLite's signed INTEGER
	// representation must wrap to preserve uint64 increment semantics.
	MaxInt64 int64 = 1<<63 - 1
	MinInt64 int64 = -1 << 63
)

var (
	// ErrGeneratorRequired indicates that an atomic backend was constructed
	// without an RNG for initial revisions.
	ErrGeneratorRequired = errors.New("config revision generator requires an RNG")
)

// Revision is an opaque, per-record revision.
type Revision struct {
	value uint64
}

// Generator creates random initial revisions from an injected RNG.
// It serializes access because math/rand.Rand is not safe for concurrent use.
type Generator struct {
	mu  sync.Mutex
	rng *rand.Rand
}

// NewGenerator returns a revision generator backed by rng.
func NewGenerator(rng *rand.Rand) (*Generator, error) {
	if rng == nil {
		return nil, ErrGeneratorRequired
	}
	return &Generator{rng: rng}, nil
}

// New returns a random initial revision.
func (g *Generator) New() Revision {
	g.mu.Lock()
	value := g.rng.Uint64()
	g.mu.Unlock()
	return Revision{value: value}
}

// Next returns the following revision, wrapping naturally at uint64 overflow.
func (r Revision) Next() Revision { return Revision{value: r.value + 1} }

// Equal reports whether two revisions are identical.
func (r Revision) Equal(other Revision) bool { return r == other }

// Int64 returns the revision using the same bits in a signed representation.
func (r Revision) Int64() int64 { return int64(r.value) }

// FromInt64 returns a revision from its native signed-bit representation.
func FromInt64(value int64) Revision { return Revision{value: uint64(value)} }

// Encode returns the canonical 8-byte little-endian representation.
func (r Revision) Encode() []byte {
	data := make([]byte, Size)
	r.encode(data)
	return data
}

func (r Revision) encode(data []byte) {
	binary.LittleEndian.PutUint64(data, r.value)
}

// Decode parses a canonical revision.
func Decode(data []byte) (Revision, error) {
	if len(data) != Size {
		return Revision{}, fmt.Errorf("invalid config revision size %d, expected %d", len(data), Size)
	}
	value := binary.LittleEndian.Uint64(data)
	return Revision{value: value}, nil
}

// EncodeData prefixes data with revision's canonical representation.
func EncodeData(revision Revision, data []byte) []byte {
	result := make([]byte, Size+len(data))
	revision.encode(result)
	copy(result[Size:], data)
	return result
}

// DecodeData parses a revision prefix and returns the remaining data.
// The returned data aliases value.
func DecodeData(value []byte) (Revision, []byte, error) {
	if len(value) < Size {
		return Revision{}, nil, fmt.Errorf("invalid config revision data size %d", len(value))
	}
	revision, err := Decode(value[:Size])
	if err != nil {
		return Revision{}, nil, err
	}
	return revision, value[Size:], nil
}

// Descriptor is the atomic descriptor shared by revision-based backends.
type Descriptor struct {
	config.AtomicDescriptorBase
	revision Revision
}

// NewDescriptor returns an atomic descriptor for desc at revision.
func NewDescriptor(desc config.Descriptor, revision Revision) *Descriptor {
	return &Descriptor{
		AtomicDescriptorBase: config.AtomicDescriptorBase{Descriptor: desc},
		revision:             revision,
	}
}

// Revision returns the observed revision.
func (d *Descriptor) Revision() Revision { return d.revision }
