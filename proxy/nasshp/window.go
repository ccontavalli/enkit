package nasshp

import (
	"fmt"
	"github.com/ccontavalli/enkit/proxy/utils"
	"sync"
)

const (
	// WireCounterBits is the number of counter bits carried by the legacy
	// corp-relay protocol. The high byte of the uint32 wire value is reserved
	// for errors.
	WireCounterBits  = 24
	WireCounterSpace = uint64(1) << WireCounterBits
	WireCounterMask  = uint32(WireCounterSpace - 1)

	// noWindowLimit is used by the legacy non-blocking relay data plane, which
	// cannot wait for capacity without also preventing ACK processing. It can be
	// removed when that path migrates to the blocking data plane.
	noWindowLimit = ^uint64(0)
)

// blist implements a bi-directional linked list of buffer nodes.
//
// The list is conveniently represented as a node, where next points
// to the first element of the list, and prev points to the last.
//
// The end of the list is not represented by nil, but by a pointer
// to the sentinel node. The sentinel node happens to be the list
// itself.
//
// data is left empty. When this is used with buffers of fixed length,
// a 0-byte data can also be used to identify the end of the list, which
// is very convenient as code can be written to just check how much data
// is left in the next buffer, without ever worrying if it's the end
// node or not.
type blist buffer

// buffer represents a node in a bidirectional linked list and actually
// holds a pointer to an array of bytes containing the data.
//
// data is store in the array contiguously, starting from offset up to
// the len() of the data array. The size of the buffer can be determine
// using cap() of data.
type buffer struct {
	// We use the slice to:
	// - maintain a pointer to the start of the data.
	// - know the amount of memory allocated - cap(data).
	// - know the amount of memory actually used - len(data).
	data []byte
	// Offset indicates how many bytes at the beginning of data to skip.
	// This way, we don't have to update the data pointer, which we have
	// no way to recover from the data slice.
	offset int
	// Acknowledged indicates how many bytes have been acknowledged.
	acknowledged int

	// Used to maintain a chain of buffers.
	prev, next *buffer
}

// Iterate invokes the supplied function for each buffer in the list.
func (bl *blist) Iterate(callback func(*buffer)) {
	for cursor := bl.First(); cursor != nil && cursor != bl.End(); cursor = cursor.next {
		callback(cursor)
	}
}

// Init initializes a bidirectional linked list in place.
//
// If not invoked on a blist, your code will crash in horrible horrible ways.
// Won't make your buffers great again.
func (bl *blist) Init() *blist {
	bl.next = (*buffer)(bl)
	bl.prev = (*buffer)(bl)
	return bl
}

// NewBList returns a newly initalized blist.
func NewBList() *blist {
	b := &blist{}
	b.Init()
	return b
}

// First returns the first node in the list.
func (bl *blist) First() *buffer {
	return bl.next
}

// Last returns the last node in the list.
func (bl *blist) Last() *buffer {
	return bl.prev
}

// InsertListBefore prepends a whole list before the specified node.
//
// The old list is left empty, ready to be used again.
func (bl *blist) InsertListBefore(where *buffer, list *blist) {
	first := list.First()
	where.prev.next = first
	first.prev = where.prev

	last := list.Last()
	where.prev = last
	last.next = where

	// Make sure there are no lingering pointers in the original list.
	list.Init()
}

// InsertAfter inserts the specified node after the one specified.
func (bl *blist) InsertAfter(where, what *buffer) *buffer {
	what.prev = where
	what.next = where.next

	where.next.prev = what
	where.next = what
	return what
}

// Append adds a node at the end of a linked list.
func (bl *blist) Append(toadd *buffer) *buffer {
	res := bl.InsertAfter(bl.Last(), toadd)
	return res
}

// Drop removes a node from the linked list.
func (bl *blist) Drop(todrop *buffer) *buffer {
	todrop.prev.next, todrop.next.prev = todrop.next, todrop.prev
	return todrop
}

// End returns the sentinel node used to identify the end of the list.
func (bl *blist) End() *buffer {
	return (*buffer)(bl)
}

// BufferPool is a sync.Pool of buffers, used to allocate (and free)
// nodes used by the window implementation below.
type BufferPool struct {
	pool sync.Pool

	// Count the number of get and put operations.
	// Update using atomic.Add/Load operations.
	gets, puts, news utils.Counter
}

func NewBufferPool(size int) *BufferPool {
	bp := &BufferPool{}
	bp.pool = sync.Pool{
		New: func() interface{} {
			bp.news.Increment()
			return &buffer{
				data: make([]byte, 0, size),
			}
		},
	}
	return bp
}

func (bp *BufferPool) Get() *buffer {
	bp.gets.Increment()
	return bp.pool.Get().(*buffer)
}

func (bp *BufferPool) Put(b *buffer) {
	// Ensure that when the buffer is recycled, it is empty.
	b.data = b.data[:0]
	b.offset = 0
	b.acknowledged = 0
	// This is pretty much only for defense in depth.
	b.prev, b.next = nil, nil

	bp.puts.Increment()
	bp.pool.Put(b)
}

// Stats returns statistics about the pool.
//
// Specifically, it returns the number of times Get() was
// called, the number of times Put() was called, and the number
// of times a new object had to be greated.
//
// The delta between Get()s and Put()s indicates how many buffers
// have been allocated but not returned to the pool.
// This does not necessarily mean a memory leak: the garbage collector
// is still able to free those objects if unreferenced - they just won't
// be reused through the pool.
//
// Together with the number of new called, though, it can provide
// a good signal toward the efficacy of the pool.
func (bp *BufferPool) Stats() (uint64, uint64, uint64) {
	return bp.gets.Get(), bp.puts.Get(), bp.news.Get()
}

type SendWindow struct {
	Filled  uint64 // Absolute counter of bytes Filled.
	Emptied uint64 // Absolute counter of bytes consumed from this window.

	acknowledged uint64 // Absolute counter of bytes acknowledged from this window.
	max          uint64 // Maximum number of unacknowledged bytes.

	pool    *BufferPool
	buffer  blist
	pending blist
}

func (sw *SendWindow) Drop() {
	sw.buffer.Iterate(func(buffer *buffer) {
		sw.pool.Put(buffer)
	})
	sw.pending.Iterate(func(buffer *buffer) {
		sw.pool.Put(buffer)
	})
}

func NewSendWindow(pool *BufferPool, max uint64) *SendWindow {
	w := &SendWindow{pool: pool, max: max}

	w.buffer.Init()
	w.pending.Init()
	return w
}

func (w *SendWindow) ToFill() []byte {
	used := w.Filled - w.acknowledged
	if used >= w.max {
		return nil
	}

	last := w.buffer.Last()
	if len(last.data) == cap(last.data) {
		last = w.buffer.Append(w.pool.Get())
	}
	available := min(uint64(cap(last.data)-len(last.data)), w.max-used)
	return last.data[len(last.data) : len(last.data)+int(available)]
}

func (w *SendWindow) Full() bool {
	return w.Filled-w.acknowledged >= w.max
}

func (w *SendWindow) Fill(size int) uint64 {
	last := w.buffer.Last()

	w.Filled += uint64(size)
	last.data = last.data[0 : len(last.data)+size]
	return w.Filled
}

func (w *SendWindow) ToEmpty() []byte {
	first := w.buffer.First()
	data := first.data[first.offset:]
	if len(data) == 0 && first.next != w.buffer.End() {
		first.offset = 0
		w.pending.Append(w.buffer.Drop(first))
		first = w.buffer.First()
		data = first.data[first.offset:]
	}
	return data
}

func (w *SendWindow) Empty(size int) {
	w.Emptied += uint64(size)
	for {
		first := w.buffer.First()
		occupancy := len(first.data) - first.offset

		if size < occupancy {
			first.offset += size
			break
		}

		if first == w.buffer.Last() {
			first.offset += occupancy
			break
		}

		// Offset = 0 is important if the ack # is reset, and we have to go back in time.
		first.offset = 0
		w.pending.Append(w.buffer.Drop(first))

		size -= occupancy
	}
}

func (w *SendWindow) Acknowledge(size int) {
	w.acknowledged += uint64(size)

	// For anything in pending, we can ignore offset, as the buffer has already been processed.
	for {
		if size <= 0 {
			return
		}

		first := w.pending.First()
		if first == w.pending.End() {
			break
		}

		occupancy := len(first.data) - first.acknowledged
		if size < occupancy {
			first.acknowledged += size
			return
		}

		size -= occupancy
		w.pool.Put(w.pending.Drop(first))
	}

	// If we are here, we reached the end of pending buffers, and still have data to acknowledge.

	first := w.buffer.First()
	if first.acknowledged+size < first.offset {
		first.acknowledged += size
		return
	}

	first.acknowledged = first.offset
}

func (w *SendWindow) AcknowledgeUntil(trunc uint32) (uint64, error) {
	value, err := ToAbsoluteWithin(w.acknowledged, w.Emptied, trunc)
	if err != nil {
		return w.acknowledged, err
	}
	w.Acknowledge(int(value - w.acknowledged))
	return w.acknowledged, nil
}

func (w *SendWindow) Reset(trunc uint32) error {
	value, err := ToAbsoluteWithin(w.acknowledged, w.Emptied, trunc)
	if err != nil {
		return err
	}
	w.Acknowledge(int(value - w.acknowledged))

	w.buffer.First().offset = 0
	w.buffer.InsertListBefore(w.buffer.First(), &w.pending)
	w.buffer.First().offset = w.buffer.First().acknowledged

	w.Emptied = w.acknowledged
	return nil
}

func ToAbsolute(reference uint64, trunc uint32) uint64 {
	base := uint32(reference & 0xffffff)
	diff := uint32(0)
	if trunc >= base {
		diff = trunc - base
	} else {
		diff = 0x1000000 - (base - trunc + 1)
	}

	topbits := reference & ^uint64(0xffffff)
	switch {
	case diff > 0x7fffff && trunc > base && topbits > 0x1000000:
		return (topbits - 0x1000000) | uint64(trunc)
	case diff <= 0x7fffff && trunc < base:
		return (topbits + 0x1000000) | uint64(trunc)
	}
	return topbits | uint64(trunc)
}

// ToAbsoluteWithin expands a 24-bit wire counter to the unique absolute value
// in the inclusive interval [minimum, maximum]. Intervals spanning a complete
// wire-counter space are ambiguous and rejected.
func ToAbsoluteWithin(minimum, maximum uint64, trunc uint32) (uint64, error) {
	if trunc > WireCounterMask {
		return 0, fmt.Errorf("counter %08x exceeds the 24-bit wire range", trunc)
	}
	if maximum < minimum {
		return 0, fmt.Errorf("invalid counter interval [%d, %d]", minimum, maximum)
	}
	if maximum-minimum >= WireCounterSpace {
		return 0, fmt.Errorf("counter interval [%d, %d] is ambiguous", minimum, maximum)
	}

	value := (minimum & ^uint64(WireCounterMask)) | uint64(trunc)
	if value < minimum {
		value += WireCounterSpace
	}
	if value > maximum {
		return 0, fmt.Errorf("counter %06x is outside valid interval [%d, %d]", trunc, minimum, maximum)
	}
	return value, nil
}

type ReceiveWindow struct {
	Filled  uint64 // Absolute counter of bytes Filled.
	reset   uint64 // Reset position, or receiveWindowResetUnset.
	Emptied uint64 // Absolute counter of bytes Emptied.
	max     uint64 // Maximum number of bytes waiting to be emptied.

	pool   *BufferPool
	buffer blist
}

// Zero is a valid absolute resume position, so the reset marker needs an
// out-of-band value. Absolute progress cannot reach this value without first
// overflowing every counter used by the process.
const receiveWindowResetUnset = ^uint64(0)

func (sw *ReceiveWindow) Drop() {
	sw.buffer.Iterate(func(buffer *buffer) {
		sw.pool.Put(buffer)
	})
}

func NewReceiveWindow(pool *BufferPool, max uint64) *ReceiveWindow {
	rw := &ReceiveWindow{
		pool:  pool,
		max:   max,
		reset: receiveWindowResetUnset,
	}
	rw.buffer.Init()
	return rw
}

func (w *ReceiveWindow) Reset(wack uint32) error {
	minimum := uint64(0)
	if w.Filled >= WireCounterSpace {
		minimum = w.Filled - (WireCounterSpace - 1)
	}
	value, err := ToAbsoluteWithin(minimum, w.Filled, wack)
	if err != nil {
		return err
	}
	if value == w.Filled {
		return nil
	}

	// We are moving back in time, preparing to fill the buffer with data that was already
	// consumed, and effectively needs to be skipped.
	//
	// If this data to be skipped lands in a middle of a buffer, the code in this file cannot
	// really skip it, as the lean data structures don't allow for gaps. They only allow for
	// data to be marked as consumed at the beginning of a buffer.
	//
	// The code here ensures that any new data lands at the beginning of the buffer, so we
	// can easily skip it in case.
	if len(w.buffer.Last().data) > 0 {
		w.buffer.Append(w.pool.Get())
	}

	w.reset = value
	return nil
}

func (w *ReceiveWindow) ToFill() []byte {
	used := w.Filled - w.Emptied
	if used >= w.max {
		return nil
	}

	last := w.buffer.Last()
	if len(last.data) == cap(last.data) {
		last = w.buffer.Append(w.pool.Get())
	}
	available := min(uint64(cap(last.data)-len(last.data)), w.max-used)
	return last.data[len(last.data) : len(last.data)+int(available)]
}

func (w *ReceiveWindow) Full() bool {
	return w.Filled-w.Emptied >= w.max
}

func (w *ReceiveWindow) Fill(size int) uint64 {
	last := w.buffer.Last()

	// If we already emptied this data, we need to discard it.
	if w.reset != receiveWindowResetUnset && w.reset < w.Filled {
		sentalready := w.Filled - w.reset
		if sentalready > uint64(size) {
			w.reset += uint64(size)
			return w.reset
		}
		last.offset = int(sentalready) // Skip the first sentalready bytes of the buffer when ToEmpty is called.
		w.reset = receiveWindowResetUnset

		w.Filled += uint64(size) - sentalready
	} else {
		w.Filled += uint64(size)
	}

	last.data = last.data[0 : len(last.data)+size]
	return w.Filled
}

func (w *ReceiveWindow) ToEmpty() []byte {
	first := w.buffer.First()
	if w.reset != receiveWindowResetUnset && first.next == w.buffer.End() {
		return nil
	}

	data := first.data[first.offset:]
	if len(data) == 0 && first.next != w.buffer.End() {
		w.pool.Put(w.buffer.Drop(first))
		first = w.buffer.First()
		data = first.data[first.offset:]
	}
	return data
}

func (w *ReceiveWindow) Empty(size int) {
	w.Emptied += uint64(size)
	for {
		first := w.buffer.First()
		occupancy := len(first.data) - first.offset

		if size < occupancy {
			first.offset += size
			break
		}

		if first == w.buffer.Last() {
			first.offset += occupancy
			break
		}

		w.pool.Put(w.buffer.Drop(first))
		size -= occupancy
	}
}
