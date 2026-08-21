package nasshp

import (
	"fmt"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/proxy/utils"
	"github.com/gorilla/websocket"
	"sync"
	"sync/atomic"
	"time"
)

type waiter chan error

func (w waiter) Wait() error {
	return <-w
}

func (w waiter) Channel() chan error {
	return w
}

type ReplaceableBrowser struct {
	log logger.Logger

	notifier chan error
	counters *BrowserWindowCounters

	started utils.AtomicTime // epoch when connection was started.
	paused  utils.AtomicTime // epoch when connection was last paused.

	wc   *websocket.Conn // Protected by lock.
	err  error           // Protected by lock.
	lock sync.RWMutex
	cond *sync.Cond

	// Progress counters combine a connection generation in the high 40 bits
	// with a legacy 24-bit wire counter. This lets workers reject results from
	// an invalidated transport with a single compare-and-swap.
	readUntil, writtenUntil atomicProgress

	// The getters consume these atomically while holding shared locks; Set writes
	// them while holding the exclusive lock. pendingWriterRack is the writer's
	// copy of pendingRack, so each direction can consume it exactly once.
	pendingWack, pendingRack, pendingWriterRack uint32
}

// pendingCounterUnset is the first value outside the legacy 24-bit counter
// range. It lets each pending counter atomically carry both value and presence.
const pendingCounterUnset = uint32(WireCounterSpace)

const progressGenerationMask = (uint64(1) << (64 - WireCounterBits)) - 1

type atomicProgress struct {
	value atomic.Uint64
}

func (p *atomicProgress) Generation() uint64 {
	return p.value.Load() >> WireCounterBits
}

func (p *atomicProgress) Counter() uint32 {
	return uint32(p.value.Load()) & WireCounterMask
}

func (p *atomicProgress) SetCounter(counter uint32) {
	old := p.value.Load()
	p.value.Store((old & ^uint64(WireCounterMask)) | uint64(counter))
}

func (p *atomicProgress) AdvanceGeneration() {
	p.value.Add(uint64(1) << WireCounterBits)
}

func (p *atomicProgress) PushFor(generation uint64, counter uint32) bool {
	if counter > WireCounterMask {
		return false
	}
	old := p.value.Load()
	if old>>WireCounterBits != generation {
		return false
	}
	packed := ((generation & progressGenerationMask) << WireCounterBits) | uint64(counter&WireCounterMask)
	return p.value.CompareAndSwap(old, packed)
}

func NewReplaceableBrowser(log logger.Logger, counters *BrowserWindowCounters) *ReplaceableBrowser {
	if counters == nil {
		counters = &BrowserWindowCounters{}
	}
	rb := &ReplaceableBrowser{
		log:               log,
		counters:          counters,
		pendingWack:       pendingCounterUnset,
		pendingRack:       pendingCounterUnset,
		pendingWriterRack: pendingCounterUnset,
	}
	rb.cond = sync.NewCond(rb.lock.RLocker())
	return rb
}

func (gb *ReplaceableBrowser) GetWack() (*websocket.Conn, uint32, uint32, error) {
	gb.cond.L.Lock() // This is a read only lock, see how cond is created.
	defer gb.cond.L.Unlock()
	for gb.wc == nil && gb.err == nil {
		gb.cond.Wait()
	}

	wack := atomic.SwapUint32(&gb.pendingWack, pendingCounterUnset)
	rack := atomic.SwapUint32(&gb.pendingWriterRack, pendingCounterUnset)
	return gb.wc, rack, wack, gb.err
}

func (gb *ReplaceableBrowser) GetRack() (*websocket.Conn, uint32, uint32, error) {
	gb.cond.L.Lock() // This is a read only lock, see how cond is created.
	defer gb.cond.L.Unlock()
	for gb.wc == nil && gb.err == nil {
		gb.cond.Wait()
	}

	rack := atomic.SwapUint32(&gb.pendingRack, pendingCounterUnset)
	wack := atomic.LoadUint32(&gb.pendingWack)
	return gb.wc, rack, wack, gb.err
}

// SetNew replaces the browser without resume counters.
func (gb *ReplaceableBrowser) SetNew(wc *websocket.Conn) waiter {
	return gb.Set(wc, pendingCounterUnset, pendingCounterUnset)
}

func (gb *ReplaceableBrowser) Set(wc *websocket.Conn, rack, wack uint32) waiter {
	gb.lock.Lock() // This is an exclusive write lock.
	defer gb.lock.Unlock()
	if gb.err != nil {
		if wc != nil {
			_ = wc.Close()
		}
		notifier := make(waiter, 1)
		notifier <- &TerminatingError{error: gb.err}
		return notifier
	}
	if gb.wc == wc {
		return gb.notifier
	}
	if gb.wc != nil {
		gb.counters.BrowserWindowReplaced.Increment()

		gb.advanceGeneration()
		gb.notifier <- fmt.Errorf("replaced browser connection")
		gb.wc.Close()
	}
	gb.wc = wc
	if wc == nil {
		gb.counters.BrowserWindowReset.Increment()

		gb.notifier = nil
		gb.pendingRack = pendingCounterUnset
		gb.pendingWack = pendingCounterUnset
		gb.pendingWriterRack = pendingCounterUnset
		return nil
	}

	if rack == pendingCounterUnset && wack == pendingCounterUnset {
		gb.counters.BrowserWindowStarted.Increment()
		gb.started.Set(time.Now())
	} else {
		gb.counters.BrowserWindowResumed.Increment()
		gb.paused.Reset()
	}

	if rack <= WireCounterMask {
		gb.readUntil.SetCounter(rack)
	}
	if wack <= WireCounterMask {
		gb.writtenUntil.SetCounter(wack)
	}
	gb.pendingRack = rack
	gb.pendingWriterRack = rack
	gb.pendingWack = wack
	gb.notifier = make(chan error, 1)
	gb.cond.Broadcast()
	return gb.notifier
}

// advanceGeneration invalidates progress updates from the current
// transport while preserving every update that committed before this call.
// gb.lock must be held for writing.
func (gb *ReplaceableBrowser) advanceGeneration() {
	gb.readUntil.AdvanceGeneration()
	gb.writtenUntil.AdvanceGeneration()
}

type TerminatingError struct {
	error
}

func (te *TerminatingError) Unwrap() error {
	return te.error
}

func (gb *ReplaceableBrowser) Close(err error) {
	gb.lock.Lock() // This is an exclusive write lock.
	defer gb.lock.Unlock()
	gb.err = err
	if gb.wc != nil {
		gb.advanceGeneration()
	}
	if gb.notifier != nil {
		gb.counters.BrowserWindowStopped.Increment()
		gb.notifier <- &TerminatingError{error: err}
		gb.notifier = nil
	}
	if gb.wc != nil {
		gb.counters.BrowserWindowClosed.Increment()

		gb.wc.Close()
		gb.wc = nil
	}
	gb.cond.Broadcast()
}

func (gb *ReplaceableBrowser) Error(wc *websocket.Conn, err error) {
	gb.lock.Lock() // This is an exclusive write lock.
	defer gb.lock.Unlock()

	// The browser has already gone, nothing to do here.
	if gb.wc == nil || gb.wc != wc {
		return
	}

	gb.paused.Set(time.Now())
	gb.counters.BrowserWindowOrphaned.Increment()

	gb.advanceGeneration()
	gb.notifier <- err
	gb.wc.Close()
	gb.wc = nil
	gb.notifier = nil
}

func (gb *ReplaceableBrowser) GetWriteReadUntil() (uint32, uint32) {
	return gb.writtenUntil.Counter(), gb.readUntil.Counter()
}

func (gb *ReplaceableBrowser) GetForReceive() (*websocket.Conn, uint32, uint64, error) {
	gb.cond.L.Lock() // This is a read only lock, see how cond is created.
	defer gb.cond.L.Unlock()
	for gb.wc == nil && gb.err == nil {
		gb.cond.Wait()
	}
	generation := gb.readUntil.Generation()
	return gb.wc, gb.readUntil.Counter(), generation, gb.err
}

func (gb *ReplaceableBrowser) GetForSend() (*websocket.Conn, uint32, uint32, error) {
	gb.cond.L.Lock() // This is a read only lock, see how cond is created.
	defer gb.cond.L.Unlock()
	for gb.wc == nil && gb.err == nil {
		gb.cond.Wait()
	}
	return gb.wc, gb.writtenUntil.Counter(), gb.readUntil.Counter(), gb.err
}

// PushReadUntil commits a counter only if generation is still active.
func (gb *ReplaceableBrowser) PushReadUntil(generation uint64, ru uint32) bool {
	return gb.readUntil.PushFor(generation, ru)
}

// PushWrittenUntil commits a counter only if generation is still active.
func (gb *ReplaceableBrowser) PushWrittenUntil(generation uint64, wu uint32) bool {
	return gb.writtenUntil.PushFor(generation, wu)
}
