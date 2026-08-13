package srand

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	mrand "math/rand"
	"runtime"
	"sync"
	"testing"
)

func BenchmarkBuffered(b *testing.B) {
	for n := 0; n < b.N; n++ {
		Source.Uint64()
	}
}

func BenchmarkUnbuffered(b *testing.B) {
	value := uint64(0)
	for n := 0; n < b.N; n++ {
		if err := binary.Read(rand.Reader, binary.BigEndian, &value); err != nil {
			b.Errorf("read error: %s", err)
		}
	}
}

func BenchmarkJustRead(b *testing.B) {
	buffer := make([]byte, 8)
	for n := 0; n < b.N; n++ {
		if n, err := rand.Read(buffer); err != nil || n != 8 {
			b.Errorf("read error: %s", err)
		}
	}
}

func BenchmarkWeakRand(b *testing.B) {
	for n := 0; n < b.N; n++ {
		_ = mrand.Uint64()
	}
}

// lockedSecureRand is the concurrency-safe version of the pattern this package
// historically recommended: one shared math/rand.Rand backed by Source. Its
// mutex also protects math/rand.Rand's private Read cache.
type lockedSecureRand struct {
	mutex sync.Mutex
	rand  *mrand.Rand
}

func newLockedSecureRand() *lockedSecureRand {
	return &lockedSecureRand{rand: mrand.New(Source)}
}

func (r *lockedSecureRand) Read(p []byte) (int, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.rand.Read(p)
}

func (r *lockedSecureRand) Uint64() uint64 {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.rand.Uint64()
}

func (r *lockedSecureRand) Int63() int64 {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.rand.Int63()
}

func (r *lockedSecureRand) Int63n(n int64) int64 {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.rand.Int63n(n)
}

func (r *lockedSecureRand) Intn(n int) int {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.rand.Intn(n)
}

func (r *lockedSecureRand) Shuffle(n int, swap func(i, j int)) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.rand.Shuffle(n, swap)
}

// packageRand exposes math/rand's concurrency-safe package functions through
// Rand. It is a useful performance reference, but is not cryptographically
// secure and is therefore not an alternative to Default.
type packageRand struct{}

func (packageRand) Read(p []byte) (int, error)         { return mrand.Read(p) }
func (packageRand) Uint64() uint64                     { return mrand.Uint64() }
func (packageRand) Int63() int64                       { return mrand.Int63() }
func (packageRand) Int63n(n int64) int64               { return mrand.Int63n(n) }
func (packageRand) Intn(n int) int                     { return mrand.Intn(n) }
func (packageRand) Shuffle(n int, swap func(i, j int)) { mrand.Shuffle(n, swap) }

type benchmarkImplementation struct {
	name string
	new  func() Rand
}

func benchmarkImplementations() []benchmarkImplementation {
	return []benchmarkImplementation{
		{name: "srand_default_secure", new: func() Rand { return Default }},
		{name: "srand_locked_math_rand_secure", new: func() Rand { return newLockedSecureRand() }},
		{name: "math_rand_package_noncrypto", new: func() Rand { return packageRand{} }},
	}
}

type benchmarkWorkload struct {
	name string
	run  func(*testing.B, Rand)
}

func benchmarkRead(size int) benchmarkWorkload {
	return benchmarkWorkload{
		name: fmt.Sprintf("Read/%d_bytes", size),
		run: func(b *testing.B, random Rand) {
			b.SetBytes(int64(size))
			b.RunParallel(func(pb *testing.PB) {
				buffer := make([]byte, size)
				for pb.Next() {
					if n, err := random.Read(buffer); err != nil || n != len(buffer) {
						panic(fmt.Sprintf("Read() = (%d, %v), want (%d, nil)", n, err, len(buffer)))
					}
				}
				runtime.KeepAlive(buffer)
			})
		},
	}
}

func benchmarkWorkloads() []benchmarkWorkload {
	return []benchmarkWorkload{
		benchmarkRead(8),
		benchmarkRead(32),
		benchmarkRead(256),
		{
			name: "Uint64",
			run: func(b *testing.B, random Rand) {
				b.RunParallel(func(pb *testing.PB) {
					var value uint64
					for pb.Next() {
						value = random.Uint64()
					}
					runtime.KeepAlive(value)
				})
			},
		},
		{
			name: "Int63",
			run: func(b *testing.B, random Rand) {
				b.RunParallel(func(pb *testing.PB) {
					var value int64
					for pb.Next() {
						value = random.Int63()
					}
					runtime.KeepAlive(value)
				})
			},
		},
		{
			name: "Int63n",
			run: func(b *testing.B, random Rand) {
				b.RunParallel(func(pb *testing.PB) {
					var value int64
					for pb.Next() {
						value = random.Int63n(1_000_003)
					}
					runtime.KeepAlive(value)
				})
			},
		},
		{
			name: "Intn",
			run: func(b *testing.B, random Rand) {
				b.RunParallel(func(pb *testing.PB) {
					var value int
					for pb.Next() {
						value = random.Intn(1_000_003)
					}
					runtime.KeepAlive(value)
				})
			},
		},
		{
			name: "Shuffle/16_elements",
			run: func(b *testing.B, random Rand) {
				b.RunParallel(func(pb *testing.PB) {
					var values [16]int
					for index := range values {
						values[index] = index
					}
					for pb.Next() {
						random.Shuffle(len(values), func(i, j int) {
							values[i], values[j] = values[j], values[i]
						})
					}
					runtime.KeepAlive(values)
				})
			},
		},
	}
}

// BenchmarkParallel compares the safe facade with both the mutex-protected
// secure math/rand pattern and Go's non-cryptographic package RNG. Run
// with -cpu=1,2,4,8 to observe scaling as contention increases.
func BenchmarkParallel(b *testing.B) {
	for _, workload := range benchmarkWorkloads() {
		b.Run(workload.name, func(b *testing.B) {
			for _, implementation := range benchmarkImplementations() {
				b.Run(implementation.name, func(b *testing.B) {
					random := implementation.new()
					b.ReportAllocs()
					b.ResetTimer()
					workload.run(b, random)
				})
			}
		})
	}
}
