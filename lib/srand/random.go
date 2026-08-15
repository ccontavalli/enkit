// Package srand provides a concurrency-safe cryptographically secure default
// random number generator and adapters for alternative random readers.
//
// It is a small wrapper around crypto/rand which:
//   - performs buffering - rather than read from /dev/urandom for each
//     random number request, it buffers entropy.
//   - uses a thread safe pool - rather than locking one global buffer, it
//     maintains a pool of entropy buffers.
//
// If you run the included benchmark, you can see this is order of magnitudes
// faster than just using crypto/rand.
//
// Default can be shared by any number of goroutines:
//
//	v := srand.Default.Intn(10)
//	_, err := srand.Default.Read(buffer)
package srand

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"io"
	"sync"
)

var defaultPool = &sync.Pool{
	New: func() interface{} {
		return bufio.NewReaderSize(rand.Reader, 4096)
	},
}

// Rand is the random API implemented by Default and accepted by code that
// wants to inject another generator. Default is safe for concurrent use;
// generators created with NewReaderGenerator or NewPoolGenerator inherit the
// guarantees of their reader or pool.
//
// *math/rand.Rand also implements this interface, which makes seeded random
// generators convenient to inject in deterministic tests. A math/rand.Rand is
// not itself safe for concurrent use. Callers that share an injected Rand
// between goroutines are responsible for ensuring that implementation is safe
// for concurrent use.
type Rand interface {
	io.Reader
	Uint64() uint64
	Int63() int64
	Int63n(n int64) int64
	Intn(n int) int
	Shuffle(n int, swap func(i, j int))
}

// Generator implements Rand using random bytes supplied by one io.Reader. This
// is useful for deterministic tests and benchmarks, hardware random-number
// generators, and alternative entropy sources. Its security and concurrency
// guarantees are those of the supplied reader.
type Generator struct {
	reader io.Reader
}

// NewReaderGenerator returns a Generator backed by reader. It panics if reader
// is nil.
//
// The returned Generator is cryptographically secure only if reader is
// cryptographically secure, and safe for concurrent use only if reader is safe
// for concurrent use.
func NewReaderGenerator(reader io.Reader) *Generator {
	if reader == nil {
		panic("nil random reader")
	}
	return &Generator{reader: reader}
}

func (s Generator) Seed(seed int64) {}

// Read fills p with random bytes from the configured reader.
func (s Generator) Read(p []byte) (int, error) {
	return io.ReadFull(s.reader, p)
}

// Int63 returns a non-negative random 63-bit integer as an int64.
func (s Generator) Int63() int64 {
	return int64(s.Uint64() & ^(uint64(1) << 63))
}

func readUint64(reader io.Reader) (uint64, error) {
	if buffered, ok := reader.(*bufio.Reader); ok {
		value, err := buffered.Peek(8)
		if err != nil {
			return 0, err
		}
		result := binary.BigEndian.Uint64(value)
		if _, err := buffered.Discard(8); err != nil {
			return 0, err
		}
		return result, nil
	}

	var value [8]byte
	if _, err := io.ReadFull(reader, value[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(value[:]), nil
}

// Uint64 returns a random 64-bit integer.
func (s Generator) Uint64() uint64 {
	value, err := readUint64(s.reader)
	if err != nil {
		panic(err)
	}
	return value
}

func readInt63n(reader io.Reader, n int64) (int64, error) {
	for {
		value, err := readUint64(reader)
		if err != nil {
			return 0, err
		}
		if result, ok := reduceInt63n(value, n); ok {
			return result, nil
		}
	}
}

func reduceInt63n(value uint64, n int64) (int64, bool) {
	value &= ^(uint64(1) << 63)
	if n&(n-1) == 0 {
		return int64(value) & (n - 1), true
	}

	const cardinality = uint64(1) << 63
	max := cardinality - 1 - cardinality%uint64(n)
	if value > max {
		return 0, false
	}
	return int64(value % uint64(n)), true
}

func shuffleBuffered(reader *bufio.Reader, n int, swap func(i, j int)) error {
	for i := n - 1; i > 0; {
		draws := i
		if maximum := reader.Size() / 8; draws > maximum {
			draws = maximum
		}
		values, err := reader.Peek(draws * 8)
		if err != nil {
			return err
		}

		for offset := 0; offset < len(values) && i > 0; offset += 8 {
			value := binary.BigEndian.Uint64(values[offset : offset+8])
			j, ok := reduceInt63n(value, int64(i+1))
			if !ok {
				continue
			}
			swap(i, int(j))
			i--
		}
		if _, err := reader.Discard(len(values)); err != nil {
			return err
		}
	}
	return nil
}

// Int63n returns a non-negative random integer in the half-open interval
// [0, n). It panics if n <= 0.
func (s Generator) Int63n(n int64) int64 {
	if n <= 0 {
		panic("invalid argument to Int63n")
	}
	value, err := readInt63n(s.reader, n)
	if err != nil {
		panic(err)
	}
	return value
}

// Intn returns a non-negative random integer in the half-open interval [0, n).
// It panics if n <= 0.
func (s Generator) Intn(n int) int {
	if n <= 0 {
		panic("invalid argument to Intn")
	}
	return int(s.Int63n(int64(n)))
}

// Shuffle pseudo-randomizes the order of n elements using swap. It panics if
// n is negative.
func (s Generator) Shuffle(n int, swap func(i, j int)) {
	if n < 0 {
		panic("invalid argument to Shuffle")
	}
	if n < 2 {
		return
	}

	for i := n - 1; i > 0; i-- {
		j, err := readInt63n(s.reader, int64(i+1))
		if err != nil {
			panic(err)
		}
		swap(i, int(j))
	}
}

// PoolGenerator implements Rand by leasing a buffered reader for each
// operation. It is safe for concurrent use when its pool is safe and each
// leased reader is used exclusively until returned. The package-provided
// instance uses sync.Pool and crypto/rand.Reader.
type PoolGenerator struct {
	pool *sync.Pool
}

// NewPoolGenerator returns a generator backed by pool. If pool is nil, it uses
// the package-global pool of buffered crypto/rand readers.
//
// A non-nil pool must return *bufio.Reader values from Get. The returned
// generator inherits the security and concurrency guarantees of that pool and
// the readers it contains.
func NewPoolGenerator(pool *sync.Pool) *PoolGenerator {
	if pool == nil {
		pool = defaultPool
	}
	return &PoolGenerator{pool: pool}
}

func (s PoolGenerator) Seed(seed int64) {}

// Read fills p with cryptographically secure random bytes.
func (s PoolGenerator) Read(p []byte) (n int, err error) {
	if len(p) == 0 {
		return 0, nil
	}
	reader := s.pool.Get().(*bufio.Reader)
	n, err = io.ReadFull(reader, p)
	if err == nil {
		s.pool.Put(reader)
	}
	return n, err
}

// Uint64 returns a random 64-bit integer.
func (s PoolGenerator) Uint64() uint64 {
	reader := s.pool.Get().(*bufio.Reader)
	value, err := readUint64(reader)
	if err != nil {
		panic(err)
	}
	s.pool.Put(reader)
	return value
}

// Int63 returns a non-negative random 63-bit integer as an int64.
func (s PoolGenerator) Int63() int64 {
	return int64(s.Uint64() & ^(uint64(1) << 63))
}

// Int63n returns a non-negative random integer in the half-open interval
// [0, n). It panics if n <= 0.
func (s PoolGenerator) Int63n(n int64) int64 {
	if n <= 0 {
		panic("invalid argument to Int63n")
	}
	reader := s.pool.Get().(*bufio.Reader)
	value, err := readInt63n(reader, n)
	if err != nil {
		panic(err)
	}
	s.pool.Put(reader)
	return value
}

// Intn returns a non-negative random integer in the half-open interval [0, n).
// It panics if n <= 0.
func (s PoolGenerator) Intn(n int) int {
	if n <= 0 {
		panic("invalid argument to Intn")
	}
	return int(s.Int63n(int64(n)))
}

// Shuffle pseudo-randomizes the order of n elements using swap. It panics if
// n is negative.
func (s PoolGenerator) Shuffle(n int, swap func(i, j int)) {
	if n < 0 {
		panic("invalid argument to Shuffle")
	}
	if n < 2 {
		return
	}

	reader := s.pool.Get().(*bufio.Reader)
	if err := shuffleBuffered(reader, n, swap); err != nil {
		panic(err)
	}
	s.pool.Put(reader)
}

// Source is a concurrency-safe math/rand.Source64 retained for compatibility.
//
// Source itself is safe to share. A *math/rand.Rand created with
// rand.New(Source) is not safe to share because math/rand.Rand adds its own
// unsynchronized state, notably in its Read method. Use Default when the
// resulting random generator will be shared between goroutines.
var Source = NewPoolGenerator(nil)

// Default is the shared, cryptographically secure, concurrency-safe random
// generator.
var Default Rand = Source

// Reader exposes Default to APIs that need only an io.Reader.
var Reader io.Reader = Default
