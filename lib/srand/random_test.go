package srand

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	mrand "math/rand"
	"slices"
	"sync"
	"testing"
)

var (
	_ Rand = (*Generator)(nil)
	_ Rand = (*PoolGenerator)(nil)
	_ Rand = (*mrand.Rand)(nil)
)

func TestRead(t *testing.T) {
	for _, size := range []int{0, 1, 7, 8, 4095, 4096, 4097, 8193} {
		t.Run(fmt.Sprintf("size=%d", size), func(t *testing.T) {
			want := make([]byte, size)
			for index := range want {
				want[index] = byte(index)
			}
			got := make([]byte, size)
			generator := NewReaderGenerator(bytes.NewReader(want))

			n, err := generator.Read(got)
			if err != nil {
				t.Fatalf("Read() returned an error: %v", err)
			}
			if n != size {
				t.Fatalf("Read() returned %d bytes, want %d", n, size)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("Read() returned different bytes")
			}
		})
	}
}

func TestNewReaderGeneratorRejectsNilReader(t *testing.T) {
	assertPanics(t, func() { NewReaderGenerator(nil) })
}

func TestNewPoolGeneratorSelectsPool(t *testing.T) {
	if got := NewPoolGenerator(nil).pool; got != defaultPool {
		t.Fatalf("NewPoolGenerator(nil) selected pool %p, want default pool %p", got, defaultPool)
	}
	custom := &sync.Pool{}
	if got := NewPoolGenerator(custom).pool; got != custom {
		t.Fatalf("NewPoolGenerator(custom) selected pool %p, want %p", got, custom)
	}
}

func TestDefaultReadLargerThanBuffer(t *testing.T) {
	buffer := make([]byte, 8193)
	n, err := Default.Read(buffer)
	if err != nil {
		t.Fatalf("Read() returned an error: %v", err)
	}
	if n != len(buffer) {
		t.Fatalf("Read() returned %d bytes, want %d", n, len(buffer))
	}
}

func TestReadReturnsErrors(t *testing.T) {
	generator := NewReaderGenerator(bytes.NewReader([]byte{1, 2, 3}))
	buffer := make([]byte, 4)
	n, err := generator.Read(buffer)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Read() error = %v, want %v", err, io.ErrUnexpectedEOF)
	}
	if n != 3 {
		t.Fatalf("Read() returned %d bytes, want 3", n)
	}
}

func TestUint64UsesBigEndian(t *testing.T) {
	generator := NewReaderGenerator(bytes.NewReader([]byte{1, 2, 3, 4, 5, 6, 7, 8}))
	if got, want := generator.Uint64(), uint64(0x0102030405060708); got != want {
		t.Fatalf("Uint64() = %#x, want %#x", got, want)
	}
}

func TestUint64PanicsOnReadError(t *testing.T) {
	generator := NewReaderGenerator(bytes.NewReader(nil))
	assertPanics(t, func() { generator.Uint64() })
}

func TestInt63ClearsHighBit(t *testing.T) {
	generator := NewReaderGenerator(bytes.NewReader(bytes.Repeat([]byte{0xff}, 8)))
	if got, want := generator.Int63(), int64(^uint64(0)>>1); got != want {
		t.Fatalf("Int63() = %d, want %d", got, want)
	}
}

func TestInt63nRejectsIncompleteInterval(t *testing.T) {
	var input bytes.Buffer
	if err := binary.Write(&input, binary.BigEndian, (uint64(1)<<63)-1); err != nil {
		t.Fatal(err)
	}
	if err := binary.Write(&input, binary.BigEndian, uint64(5)); err != nil {
		t.Fatal(err)
	}
	generator := NewReaderGenerator(&input)

	// For n=3, MaxInt64 is outside the largest complete interval and must be
	// rejected. The next value, 5, produces 2.
	if got, want := generator.Int63n(3), int64(2); got != want {
		t.Fatalf("Int63n(3) = %d, want %d", got, want)
	}
	if input.Len() != 0 {
		t.Fatalf("Int63n(3) left %d input bytes; the rejected draw was not consumed", input.Len())
	}
}

func TestInt63nBalancedOverCompleteIntervals(t *testing.T) {
	const repetitions = 32
	for _, n := range []int64{2, 3, 5, 7, 16, 17, 257} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			var input bytes.Buffer
			for value := int64(0); value < n*repetitions; value++ {
				if err := binary.Write(&input, binary.BigEndian, uint64(value)); err != nil {
					t.Fatal(err)
				}
			}

			generator := NewReaderGenerator(&input)
			counts := make([]int, int(n))
			for draw := int64(0); draw < n*repetitions; draw++ {
				counts[generator.Int63n(n)]++
			}
			for value, count := range counts {
				if count != repetitions {
					t.Fatalf("Int63n(%d) produced %d instances of %d, want %d", n, count, value, repetitions)
				}
			}
		})
	}
}

func TestInt63nRejectionBoundaries(t *testing.T) {
	const cardinality = uint64(1) << 63
	for _, n := range []int64{3, 5, 7, 17, 257, 1_000_003, (1 << 62) + 1} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			max := cardinality - 1 - cardinality%uint64(n)
			if got, ok := reduceInt63n(max, n); !ok || got != int64(max%uint64(n)) {
				t.Fatalf("reduceInt63n(max, %d) = (%d, %v), want (%d, true)", n, got, ok, max%uint64(n))
			}
			if got, ok := reduceInt63n(max+1, n); ok {
				t.Fatalf("reduceInt63n(max+1, %d) = (%d, true), want rejection", n, got)
			}
		})
	}
}

func TestBoundedIntegers(t *testing.T) {
	for _, n := range []int64{1, 2, 3, 16, 17, 1<<31 - 1, 1 << 40, (1 << 62) + 1} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			for iteration := 0; iteration < 100; iteration++ {
				if got := Default.Int63n(n); got < 0 || got >= n {
					t.Fatalf("Int63n(%d) = %d, outside [0, %d)", n, got, n)
				}
			}
		})
	}

	for _, n := range []int{1, 2, 3, 16, 17, 1<<31 - 1} {
		t.Run(fmt.Sprintf("Intn=%d", n), func(t *testing.T) {
			for iteration := 0; iteration < 100; iteration++ {
				if got := Default.Intn(n); got < 0 || got >= n {
					t.Fatalf("Intn(%d) = %d, outside [0, %d)", n, got, n)
				}
			}
		})
	}
}

func TestInvalidArgumentsPanic(t *testing.T) {
	tests := []struct {
		name string
		call func()
	}{
		{name: "Int63n zero", call: func() { Default.Int63n(0) }},
		{name: "Int63n negative", call: func() { Default.Int63n(-1) }},
		{name: "Intn zero", call: func() { Default.Intn(0) }},
		{name: "Intn negative", call: func() { Default.Intn(-1) }},
		{name: "Shuffle negative", call: func() { Default.Shuffle(-1, func(int, int) {}) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertPanics(t, test.call)
		})
	}
}

func TestShuffleProducesPermutation(t *testing.T) {
	values := make([]int, 128)
	for index := range values {
		values[index] = index
	}
	Default.Shuffle(len(values), func(i, j int) {
		values[i], values[j] = values[j], values[i]
	})

	seen := make([]bool, len(values))
	for _, value := range values {
		if value < 0 || value >= len(values) {
			t.Fatalf("Shuffle produced out-of-range value %d", value)
		}
		if seen[value] {
			t.Fatalf("Shuffle produced duplicate value %d", value)
		}
		seen[value] = true
	}
}

func TestShuffleThreeElementsProducesEveryPermutationOnce(t *testing.T) {
	implementations := []struct {
		name string
		new  func([]byte) Rand
	}{
		{
			name: "reader",
			new: func(input []byte) Rand {
				return NewReaderGenerator(bytes.NewReader(input))
			},
		},
		{
			name: "pool",
			new: func(input []byte) Rand {
				pool := &sync.Pool{New: func() any {
					return bufio.NewReaderSize(bytes.NewReader(input), 4096)
				}}
				return NewPoolGenerator(pool)
			},
		},
	}

	for _, implementation := range implementations {
		t.Run(implementation.name, func(t *testing.T) {
			seen := map[string]bool{}
			for first := uint64(0); first < 3; first++ {
				for second := uint64(0); second < 2; second++ {
					input := make([]byte, 16)
					binary.BigEndian.PutUint64(input[0:8], first)
					binary.BigEndian.PutUint64(input[8:16], second)
					values := []int{0, 1, 2}
					implementation.new(input).Shuffle(len(values), func(i, j int) {
						values[i], values[j] = values[j], values[i]
					})
					key := fmt.Sprint(values)
					if seen[key] {
						t.Fatalf("Shuffle produced permutation %s more than once", key)
					}
					seen[key] = true
				}
			}
			if len(seen) != 6 {
				t.Fatalf("Shuffle produced %d permutations, want 6", len(seen))
			}
		})
	}
}

func TestShuffleDoesNotPrefetchUnusedEntropy(t *testing.T) {
	const elements = 16
	wantRemaining := bytes.Repeat([]byte{0xa5}, 16)
	input := bytes.NewReader(append(make([]byte, (elements-1)*8), wantRemaining...))
	reader := bufio.NewReaderSize(input, 4096)
	values := make([]int, elements)
	if err := shuffleBuffered(reader, len(values), func(i, j int) {
		values[i], values[j] = values[j], values[i]
	}); err != nil {
		t.Fatalf("shuffleBuffered() returned an error: %v", err)
	}
	gotRemaining, err := reader.Peek(len(wantRemaining))
	if err != nil {
		t.Fatalf("Peek() returned an error: %v", err)
	}
	if !bytes.Equal(gotRemaining, wantRemaining) {
		t.Fatalf("Shuffle consumed bytes beyond its required draws")
	}
}

func TestShuffleReadsAgainAfterRejection(t *testing.T) {
	var input bytes.Buffer
	for _, value := range []uint64{(uint64(1) << 63) - 1, 1, 0} {
		if err := binary.Write(&input, binary.BigEndian, value); err != nil {
			t.Fatal(err)
		}
	}
	reader := bufio.NewReaderSize(&input, 4096)
	values := []int{0, 1, 2}
	if err := shuffleBuffered(reader, len(values), func(i, j int) {
		values[i], values[j] = values[j], values[i]
	}); err != nil {
		t.Fatalf("shuffleBuffered() returned an error: %v", err)
	}
	if want := []int{2, 0, 1}; !slices.Equal(values, want) {
		t.Fatalf("Shuffle = %v, want %v", values, want)
	}
	if reader.Buffered() != 0 || input.Len() != 0 {
		t.Fatalf("Shuffle left %d buffered and %d unread bytes", reader.Buffered(), input.Len())
	}
}

func TestDefaultConcurrent(t *testing.T) {
	const goroutines = 32
	const iterations = 100

	errors := make(chan error, goroutines)
	var wait sync.WaitGroup
	for goroutine := 0; goroutine < goroutines; goroutine++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			buffer := make([]byte, 31)
			values := make([]int, 16)
			for iteration := 0; iteration < iterations; iteration++ {
				if n, err := Default.Read(buffer); err != nil || n != len(buffer) {
					errors <- fmt.Errorf("Read() = (%d, %v), want (%d, nil)", n, err, len(buffer))
					return
				}
				_ = Default.Uint64()
				_ = Default.Int63()
				if value := Default.Int63n(1009); value < 0 || value >= 1009 {
					errors <- fmt.Errorf("Int63n(1009) = %d", value)
					return
				}
				if value := Default.Intn(1009); value < 0 || value >= 1009 {
					errors <- fmt.Errorf("Intn(1009) = %d", value)
					return
				}
				Default.Shuffle(len(values), func(i, j int) {
					values[i], values[j] = values[j], values[i]
				})
			}
		}()
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
}

func assertPanics(t *testing.T, call func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("call did not panic")
		}
	}()
	call()
}
