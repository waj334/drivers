//go:build esp32 || esp32c3 || esp32s2 || esp32s3

package radio

import (
	"event"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	osiTimeBlocking uint32 = 0xFFFF_FFFF

	maxThreads     = 32
	maxWaiters     = 16
	maxSemaphores  = 128
	maxMutexes     = 64
	maxQueues      = 48
	maxEventGroups = 16
	maxTimers      = 64
	maxTasks       = 12
)

// EventHandler processes esp_event_post callbacks emitted by Wi-Fi / supplicant.
type EventHandler func(eventBase unsafe.Pointer, eventID int32, eventData unsafe.Pointer, eventDataSize uintptr)

var eventHandler atomic.Pointer[EventHandler]

// SetEventHandler registers (or clears, when fn == nil) the callback invoked by
// esp_event_post.
func SetEventHandler(fn EventHandler) {
	if fn == nil {
		eventHandler.Store(nil)
		return
	}
	h := fn
	eventHandler.Store(&h)
}

// Runtime hooks exported by SiGo's runtime package.
//
//sigo:extern runtimeGetgPtr runtime.getgPtr
func runtimeGetgPtr() unsafe.Pointer

//sigo:extern runtimeCCalloc runtime.cCalloc
func runtimeCCalloc(nmemb, size uintptr) unsafe.Pointer

//sigo:extern runtimeCFree runtime.cFree
func runtimeCFree(ptr unsafe.Pointer)

// C memory primitives (picolibc, interrupt-safe via the platform libc lock).
//
//sigo:extern cMalloc malloc
func cMalloc(size uintptr) unsafe.Pointer

//sigo:extern cRealloc realloc
func cRealloc(ptr unsafe.Pointer, size uintptr) unsafe.Pointer

//sigo:extern cFree free
func cFree(ptr unsafe.Pointer)

//sigo:extern cMemcpy memcpy
func cMemcpy(dst, src unsafe.Pointer, n uintptr) unsafe.Pointer

//sigo:extern cMemset memset
func cMemset(dst unsafe.Pointer, val int32, n uintptr) unsafe.Pointer

// waiterRing is a compact, allocation-free FIFO of thread-table indices.
type waiterRing struct {
	buf   [maxWaiters]uint8
	head  uint8
	tail  uint8
	count uint8
}

func (w *waiterRing) push(tid uint8) bool {
	if w.count >= maxWaiters {
		return false
	}
	w.buf[w.tail] = tid
	w.tail = (w.tail + 1) % maxWaiters
	w.count++
	return true
}

func (w *waiterRing) pop() (uint8, bool) {
	if w.count == 0 {
		return 0, false
	}
	tid := w.buf[w.head]
	w.head = (w.head + 1) % maxWaiters
	w.count--
	return tid, true
}

func (w *waiterRing) remove(tid uint8) bool {
	if w.count == 0 {
		return false
	}
	var tmp [maxWaiters]uint8
	var n uint8
	removed := false
	for i := uint8(0); i < w.count; i++ {
		idx := (w.head + i) % maxWaiters
		v := w.buf[idx]
		if !removed && v == tid {
			removed = true
			continue
		}
		tmp[n] = v
		n++
	}
	if removed {
		w.buf = tmp
		w.head = 0
		w.tail = n
		w.count = n
	}
	return removed
}

type threadSlot struct {
	g         uintptr
	threadSem uintptr
	ev        event.Event
	itemPtr   unsafe.Pointer
	front     bool
	waiting   bool
	granted   bool
	egMask    uint32
	egClear   bool
	egWaitAll bool
	egResult  uint32
}

type semSlot struct {
	inUse   bool
	count   uint32
	max     uint32
	waiters waiterRing
}

type mutexSlot struct {
	inUse     bool
	recursive bool
	owner     uintptr
	depth     uint32
	waiters   waiterRing
}

type queueSlot struct {
	inUse     bool
	storage   unsafe.Pointer
	staticBox unsafe.Pointer
	itemSize  uint32
	cap       uint32
	head      uint32
	tail      uint32
	count     uint32
	rxWaiters waiterRing
	txWaiters waiterRing
}

type eventGroupSlot struct {
	inUse   bool
	bits    uint32
	waiters waiterRing
}

type timerSlot struct {
	inUse    bool
	armed    bool
	repeat   bool
	etsPtr   uintptr
	fn       unsafe.Pointer
	arg      unsafe.Pointer
	periodUs uint64
	deadline uint64
}

type taskSlot struct {
	inUse bool
	fn    unsafe.Pointer
	param unsafe.Pointer
	g     uintptr
}

var (
	threadTable     [maxThreads]threadSlot
	semTable        [maxSemaphores]semSlot
	mutexTable      [maxMutexes]mutexSlot
	queueTable      [maxQueues]queueSlot
	eventGroupTable [maxEventGroups]eventGroupSlot
	timerTable      [maxTimers]timerSlot
	taskTable       [maxTasks]taskSlot

	timerLoopStarted atomic.Uint32
	timerWakeEv      event.Event
)

func currentThreadSlotLocked() uint8 {
	g := uintptr(runtimeGetgPtr())
	for i := uint8(0); i < maxThreads; i++ {
		if threadTable[i].g == g && g != 0 {
			return i
		}
	}
	for i := uint8(0); i < maxThreads; i++ {
		if threadTable[i].g == 0 {
			threadTable[i].g = g
			return i
		}
	}
	for i := uint8(0); i < maxThreads; i++ {
		if !threadTable[i].waiting {
			threadTable[i].g = g
			if sid := threadTable[i].threadSem; sid != 0 && sid < maxSemaphores {
				semTable[sid].count = 0
			}
			return i
		}
	}
	panic("esp32/radio: thread table exhausted")
}

func allocSemLocked(max, init uint32) uintptr {
	if max == 0 {
		max = 1
	}
	for id := uintptr(1); id < maxSemaphores; id++ {
		if !semTable[id].inUse {
			semTable[id] = semSlot{
				inUse: true,
				count: init,
				max:   max,
			}
			return id
		}
	}
	panic("esp32/radio: semaphore table exhausted")
}

// ---------------------------------------------------------------------------
// Interrupts & Critical Sections
// ---------------------------------------------------------------------------

//sigo:section .iram1
func inAtomicContext() bool {
	return inInterrupt() || interruptState() != 0
}

//sigo:section .iram1
func OsiIsFromISR() bool {
	return inInterrupt()
}

//sigo:section .iram1
func OsiIsInISR() int32 {
	if inInterrupt() {
		return 1
	}
	return 0
}

func OsiSpinLockCreate() unsafe.Pointer {
	state := osLock()
	id := allocSemLocked(1, 1)
	osUnlock(state)
	return unsafe.Pointer(id)
}

func OsiSpinLockDelete(lock unsafe.Pointer) {
	OsiSemphrDelete(lock)
}

//sigo:section .iram1
func OsiWifiIntDisable(mux unsafe.Pointer) uint32 {
	return osLock()
}

//sigo:section .iram1
func OsiWifiIntRestore(mux unsafe.Pointer, tmp uint32) {
	osUnlock(tmp)
}

//sigo:section .iram1
func OsiTaskYield() {
	if !inAtomicContext() {
		runtime.Gosched()
	}
}

//sigo:section .iram1
func OsiTaskYieldFromISR() {
	if !inAtomicContext() {
		runtime.Gosched()
	}
}

// ---------------------------------------------------------------------------
// Semaphores & Per-Thread Semaphore
// ---------------------------------------------------------------------------

func OsiSemphrCreate(max, init uint32) unsafe.Pointer {
	state := osLock()
	id := allocSemLocked(max, init)
	osUnlock(state)
	return unsafe.Pointer(id)
}

func OsiSemphrDelete(semphr unsafe.Pointer) {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return
	}
	state := osLock()
	semTable[id] = semSlot{}
	osUnlock(state)
}

func OsiSemphrTake(semphr unsafe.Pointer, blockTimeTick uint32) int32 {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return 0
	}

	state := osLock()
	s := &semTable[id]
	if !s.inUse {
		osUnlock(state)
		return 0
	}
	if s.count > 0 {
		s.count--
		osUnlock(state)
		return 1
	}
	if blockTimeTick == 0 || state != 0 || inInterrupt() {
		osUnlock(state)
		return 0
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.granted = false
	ts.waiting = true
	s.waiters.push(tid)
	osUnlock(state)

	ts.ev.Clear()
	state = osLock()
	alreadyGranted := ts.granted
	osUnlock(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = osLock()
	ts.waiting = false
	if ts.granted {
		osUnlock(state)
		return 1
	}
	s.waiters.remove(tid)
	osUnlock(state)
	return 0
}

//sigo:section .iram1
func OsiSemphrGive(semphr unsafe.Pointer) int32 {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return 0
	}

	state := osLock()
	s := &semTable[id]
	if !s.inUse {
		osUnlock(state)
		return 0
	}
	if tid, ok := s.waiters.pop(); ok {
		threadTable[tid].granted = true
		osUnlock(state)
		threadTable[tid].ev.Signal()
		return 1
	}
	if s.count < s.max {
		s.count++
		osUnlock(state)
		return 1
	}
	osUnlock(state)
	return 0
}

//sigo:section .iram1
func OsiSemphrTakeFromISR(semphr unsafe.Pointer) int32 {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return 0
	}
	state := osLock()
	s := &semTable[id]
	ok := int32(0)
	if s.inUse && s.count > 0 {
		s.count--
		ok = 1
	}
	osUnlock(state)
	return ok
}

//sigo:section .iram1
func OsiSemphrGiveFromISR(semphr unsafe.Pointer) int32 {
	return OsiSemphrGive(semphr)
}

func OsiWifiThreadSemphrGet() unsafe.Pointer {
	state := osLock()
	tid := currentThreadSlotLocked()
	sid := threadTable[tid].threadSem
	if sid == 0 {
		sid = allocSemLocked(1, 0)
		threadTable[tid].threadSem = sid
	}
	osUnlock(state)
	return unsafe.Pointer(sid)
}

// ---------------------------------------------------------------------------
// Mutexes & Recursive Mutexes
// ---------------------------------------------------------------------------

func createMutex(recursive bool) unsafe.Pointer {
	state := osLock()
	for id := uintptr(1); id < maxMutexes; id++ {
		if !mutexTable[id].inUse {
			mutexTable[id] = mutexSlot{
				inUse:     true,
				recursive: recursive,
			}
			osUnlock(state)
			return unsafe.Pointer(id)
		}
	}
	osUnlock(state)
	panic("esp32/radio: mutex table exhausted")
}

func OsiMutexCreate() unsafe.Pointer {
	return createMutex(false)
}

func OsiRecursiveMutexCreate() unsafe.Pointer {
	return createMutex(true)
}

func OsiMutexDelete(mutex unsafe.Pointer) {
	id := uintptr(mutex)
	if id == 0 || id >= maxMutexes {
		return
	}
	state := osLock()
	mutexTable[id] = mutexSlot{}
	osUnlock(state)
}

func OsiMutexLock(mutex unsafe.Pointer) int32 {
	id := uintptr(mutex)
	if id == 0 || id >= maxMutexes {
		return 0
	}
	me := uintptr(runtimeGetgPtr())

	state := osLock()
	m := &mutexTable[id]
	if !m.inUse {
		osUnlock(state)
		return 0
	}
	if m.owner == 0 {
		m.owner = me
		m.depth = 1
		osUnlock(state)
		return 1
	}
	if m.recursive && m.owner == me {
		m.depth++
		osUnlock(state)
		return 1
	}
	if state != 0 || inInterrupt() {
		osUnlock(state)
		return 0
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.granted = false
	ts.waiting = true
	m.waiters.push(tid)
	osUnlock(state)

	for {
		ts.ev.Clear()
		state = osLock()
		done := ts.granted
		osUnlock(state)
		if done {
			break
		}
		ts.ev.Wait()
	}

	state = osLock()
	ts.waiting = false
	osUnlock(state)
	return 1
}

func OsiMutexUnlock(mutex unsafe.Pointer) int32 {
	id := uintptr(mutex)
	if id == 0 || id >= maxMutexes {
		return 0
	}

	state := osLock()
	m := &mutexTable[id]
	if !m.inUse || m.depth == 0 {
		osUnlock(state)
		return 0
	}
	m.depth--
	if m.depth > 0 {
		osUnlock(state)
		return 1
	}

	if tid, ok := m.waiters.pop(); ok {
		m.owner = threadTable[tid].g
		m.depth = 1
		threadTable[tid].granted = true
		osUnlock(state)
		threadTable[tid].ev.Signal()
		return 1
	}

	m.owner = 0
	osUnlock(state)
	return 1
}

// ---------------------------------------------------------------------------
// Message Queues
// ---------------------------------------------------------------------------

func OsiQueueCreate(queueLen, itemSize uint32) unsafe.Pointer {
	if queueLen == 0 {
		queueLen = 1
	}
	var storage unsafe.Pointer
	if itemSize > 0 {
		storage = OsiCallocInternal(uintptr(queueLen), uintptr(itemSize))
		if storage == nil {
			return nil
		}
	}

	state := osLock()
	for id := uintptr(1); id < maxQueues; id++ {
		if !queueTable[id].inUse {
			queueTable[id] = queueSlot{
				inUse:    true,
				storage:  storage,
				itemSize: itemSize,
				cap:      queueLen,
			}
			osUnlock(state)
			return unsafe.Pointer(id)
		}
	}
	osUnlock(state)
	if storage != nil {
		OsiFree(storage)
	}
	panic("esp32/radio: queue table exhausted")
}

func OsiQueueDelete(queue unsafe.Pointer) {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return
	}
	state := osLock()
	storage := queueTable[id].storage
	queueTable[id] = queueSlot{}
	osUnlock(state)
	if storage != nil {
		OsiFree(storage)
	}
}

func (q *queueSlot) slotPtr(idx uint32) unsafe.Pointer {
	return unsafe.Add(q.storage, uintptr(idx*q.itemSize))
}

//sigo:section .iram1
func queueSendCommon(queue, item unsafe.Pointer, blockTimeTick uint32, front bool) int32 {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return 0
	}

	state := osLock()
	q := &queueTable[id]
	if !q.inUse {
		osUnlock(state)
		return 0
	}

	if rxTid, ok := q.rxWaiters.pop(); ok {
		dst := threadTable[rxTid].itemPtr
		if dst != nil && item != nil && q.itemSize > 0 {
			cMemcpy(dst, item, uintptr(q.itemSize))
		}
		threadTable[rxTid].itemPtr = nil
		threadTable[rxTid].granted = true
		osUnlock(state)
		threadTable[rxTid].ev.Signal()
		return 1
	}

	if q.count < q.cap {
		var dstIdx uint32
		if front {
			if q.head == 0 {
				q.head = q.cap - 1
			} else {
				q.head--
			}
			dstIdx = q.head
		} else {
			dstIdx = q.tail
			q.tail = (q.tail + 1) % q.cap
		}
		if item != nil && q.itemSize > 0 {
			cMemcpy(q.slotPtr(dstIdx), item, uintptr(q.itemSize))
		}
		q.count++
		osUnlock(state)
		return 1
	}

	if blockTimeTick == 0 || state != 0 || inInterrupt() {
		osUnlock(state)
		return 0
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.itemPtr = item
	ts.front = front
	ts.granted = false
	ts.waiting = true
	q.txWaiters.push(tid)
	osUnlock(state)

	ts.ev.Clear()
	state = osLock()
	alreadyGranted := ts.granted
	osUnlock(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = osLock()
	ts.waiting = false
	ts.itemPtr = nil
	if ts.granted {
		osUnlock(state)
		return 1
	}
	q.txWaiters.remove(tid)
	osUnlock(state)
	return 0
}

func OsiQueueSend(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	return queueSendCommon(queue, item, blockTimeTick, false)
}

func OsiQueueSendToBack(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	return queueSendCommon(queue, item, blockTimeTick, false)
}

func OsiQueueSendToFront(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	return queueSendCommon(queue, item, blockTimeTick, true)
}

//sigo:section .iram1
func OsiQueueSendFromISR(queue, item unsafe.Pointer) int32 {
	return queueSendCommon(queue, item, 0, false)
}

//sigo:section .iram1
func OsiQueueRecv(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return 0
	}

	state := osLock()
	q := &queueTable[id]
	if !q.inUse {
		osUnlock(state)
		return 0
	}

	if q.count > 0 {
		if item != nil && q.itemSize > 0 {
			cMemcpy(item, q.slotPtr(q.head), uintptr(q.itemSize))
		}
		q.head = (q.head + 1) % q.cap
		q.count--

		if txTid, ok := q.txWaiters.pop(); ok {
			tx := &threadTable[txTid]
			var dstIdx uint32
			if tx.front {
				if q.head == 0 {
					q.head = q.cap - 1
				} else {
					q.head--
				}
				dstIdx = q.head
			} else {
				dstIdx = q.tail
				q.tail = (q.tail + 1) % q.cap
			}
			if tx.itemPtr != nil && q.itemSize > 0 {
				cMemcpy(q.slotPtr(dstIdx), tx.itemPtr, uintptr(q.itemSize))
			}
			q.count++
			tx.itemPtr = nil
			tx.granted = true
			osUnlock(state)
			tx.ev.Signal()
			return 1
		}

		osUnlock(state)
		return 1
	}

	if blockTimeTick == 0 || state != 0 || inInterrupt() {
		osUnlock(state)
		return 0
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.itemPtr = item
	ts.granted = false
	ts.waiting = true
	q.rxWaiters.push(tid)
	osUnlock(state)

	ts.ev.Clear()
	state = osLock()
	alreadyGranted := ts.granted
	osUnlock(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = osLock()
	ts.waiting = false
	ts.itemPtr = nil
	if ts.granted {
		osUnlock(state)
		return 1
	}
	q.rxWaiters.remove(tid)
	osUnlock(state)
	return 0
}

//sigo:section .iram1
func OsiQueueRecvFromISR(queue, item unsafe.Pointer) int32 {
	return OsiQueueRecv(queue, item, 0)
}

//sigo:section .iram1
func OsiQueueMsgWaiting(queue unsafe.Pointer) uint32 {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return 0
	}
	state := osLock()
	n := queueTable[id].count
	osUnlock(state)
	return n
}

func OsiWifiCreateQueue(queueLen, itemSize int32) unsafe.Pointer {
	q := OsiQueueCreate(uint32(queueLen), uint32(itemSize))
	if q == nil {
		return nil
	}
	box := OsiCallocInternal(2, unsafe.Sizeof(uintptr(0)))
	if box == nil {
		OsiQueueDelete(q)
		return nil
	}
	*(*unsafe.Pointer)(box) = q
	queueTable[uintptr(q)].staticBox = box
	return box
}

func OsiWifiDeleteQueue(staticQueue unsafe.Pointer) {
	if staticQueue == nil {
		return
	}
	q := *(*unsafe.Pointer)(staticQueue)
	OsiQueueDelete(q)
	OsiFree(staticQueue)
}

// ---------------------------------------------------------------------------
// Event Groups
// ---------------------------------------------------------------------------

func OsiEventGroupCreate() unsafe.Pointer {
	state := osLock()
	for id := uintptr(1); id < maxEventGroups; id++ {
		if !eventGroupTable[id].inUse {
			eventGroupTable[id] = eventGroupSlot{inUse: true}
			osUnlock(state)
			return unsafe.Pointer(id)
		}
	}
	osUnlock(state)
	panic("esp32/radio: event group table exhausted")
}

func OsiEventGroupDelete(eg unsafe.Pointer) {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return
	}
	state := osLock()
	eventGroupTable[id] = eventGroupSlot{}
	osUnlock(state)
}

func egMatches(bits, mask uint32, waitAll bool) bool {
	if waitAll {
		return (bits & mask) == mask
	}
	return (bits & mask) != 0
}

func OsiEventGroupSetBits(eg unsafe.Pointer, bits uint32) uint32 {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return 0
	}
	var toWake [maxWaiters]uint8
	var wakeCount int
	var clearMask uint32

	state := osLock()
	e := &eventGroupTable[id]
	e.bits |= bits
	cur := e.bits

	n := e.waiters.count
	for i := uint8(0); i < n; i++ {
		tid, _ := e.waiters.pop()
		ts := &threadTable[tid]
		if egMatches(cur, ts.egMask, ts.egWaitAll) {
			ts.egResult = cur
			ts.granted = true
			if ts.egClear {
				clearMask |= ts.egMask
			}
			toWake[wakeCount] = tid
			wakeCount++
		} else {
			e.waiters.push(tid)
		}
	}
	e.bits &^= clearMask
	res := e.bits
	osUnlock(state)

	for i := 0; i < wakeCount; i++ {
		threadTable[toWake[i]].ev.Signal()
	}
	return res
}

func OsiEventGroupClearBits(eg unsafe.Pointer, bits uint32) uint32 {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return 0
	}
	state := osLock()
	prev := eventGroupTable[id].bits
	eventGroupTable[id].bits &^= bits
	osUnlock(state)
	return prev
}

func OsiEventGroupWaitBits(eg unsafe.Pointer, bitsToWaitFor uint32, clearOnExit, waitForAllBits int32, blockTimeTick uint32) uint32 {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return 0
	}
	clear := clearOnExit != 0
	waitAll := waitForAllBits != 0

	state := osLock()
	e := &eventGroupTable[id]
	if egMatches(e.bits, bitsToWaitFor, waitAll) {
		res := e.bits
		if clear {
			e.bits &^= bitsToWaitFor
		}
		osUnlock(state)
		return res
	}
	if blockTimeTick == 0 || state != 0 || inInterrupt() {
		res := e.bits
		osUnlock(state)
		return res
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.egMask = bitsToWaitFor
	ts.egClear = clear
	ts.egWaitAll = waitAll
	ts.egResult = 0
	ts.granted = false
	ts.waiting = true
	e.waiters.push(tid)
	osUnlock(state)

	ts.ev.Clear()
	state = osLock()
	alreadyGranted := ts.granted
	osUnlock(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = osLock()
	ts.waiting = false
	if ts.granted {
		res := ts.egResult
		osUnlock(state)
		return res
	}
	e.waiters.remove(tid)
	res := e.bits
	osUnlock(state)
	return res
}

// ---------------------------------------------------------------------------
// GC-Cooperative Heap Allocators
// ---------------------------------------------------------------------------

//sigo:section .iram1
func mallocMainHeap(size uintptr) unsafe.Pointer {
	if size == 0 {
		size = 1
	}
	if inAtomicContext() {
		return cMalloc(size)
	}
	return runtimeCCalloc(1, size)
}

//sigo:section .iram1
func callocMainHeap(nmemb, size uintptr) unsafe.Pointer {
	total := nmemb * size
	if total == 0 {
		total = 1
	}
	if inAtomicContext() {
		p := cMalloc(total)
		if p != nil {
			cMemset(p, 0, total)
		}
		return p
	}
	return runtimeCCalloc(nmemb, size)
}

//sigo:section .iram1
func OsiMalloc(size uintptr) unsafe.Pointer {
	p := mallocMainHeap(size)
	if p == nil && internalFallbackToMainHeap {
		p = tryMallocInternalArena(size)
	}
	return p
}

//sigo:section .iram1
func OsiCalloc(nmemb, size uintptr) unsafe.Pointer {
	p := callocMainHeap(nmemb, size)
	if p == nil && internalFallbackToMainHeap {
		p = tryCallocInternalArena(nmemb, size)
	}
	return p
}

//sigo:section .iram1
func OsiZalloc(size uintptr) unsafe.Pointer {
	return OsiCalloc(1, size)
}

func OsiRealloc(ptr unsafe.Pointer, size uintptr) unsafe.Pointer {
	if ptr == nil {
		return OsiMalloc(size)
	}
	if size == 0 {
		OsiFree(ptr)
		return nil
	}
	if isInternalPtr(ptr) {
		return OsiReallocInternal(ptr, size)
	}
	p := cRealloc(ptr, size)
	if p == nil && !inAtomicContext() {
		runtime.GC()
		p = cRealloc(ptr, size)
	}
	return p
}

//sigo:section .iram1
func OsiFree(ptr unsafe.Pointer) {
	if ptr == nil {
		return
	}
	if isInternalPtr(ptr) {
		sigoInternalFree(ptr)
		return
	}
	if inAtomicContext() {
		cFree(ptr)
		return
	}
	runtimeCFree(ptr)
}

// ---------------------------------------------------------------------------
// Tasks (Goroutines)
// ---------------------------------------------------------------------------

//sigo:stacksize 16384
func runRadioTask(slotIdx uintptr) {
	state := osLock()
	fn := taskTable[slotIdx].fn
	param := taskTable[slotIdx].param
	taskTable[slotIdx].g = uintptr(runtimeGetgPtr())
	osUnlock(state)

	if fn != nil {
		cRadioCallTask(fn, param)
	}

	state = osLock()
	taskTable[slotIdx] = taskSlot{}
	osUnlock(state)
}

func OsiTaskCreatePinned(taskFunc, name unsafe.Pointer, stackDepth uint32, param unsafe.Pointer, prio uint32, taskHandle unsafe.Pointer, coreID uint32) int32 {
	state := osLock()
	var slot uintptr
	for id := uintptr(1); id < maxTasks; id++ {
		if !taskTable[id].inUse {
			taskTable[id] = taskSlot{
				inUse: true,
				fn:    taskFunc,
				param: param,
			}
			slot = id
			break
		}
	}
	osUnlock(state)
	if slot == 0 {
		return 0
	}

	if taskHandle != nil {
		*(*uintptr)(taskHandle) = slot
	}

	//sigo:stacksize 16384
	go runRadioTask(slot)
	for {
		state := osLock()
		started := !taskTable[slot].inUse || taskTable[slot].g != 0
		osUnlock(state)
		if started {
			break
		}
		runtime.Gosched()
	}
	return 1
}

func OsiTaskCreate(taskFunc, name unsafe.Pointer, stackDepth uint32, param unsafe.Pointer, prio uint32, taskHandle unsafe.Pointer) int32 {
	return OsiTaskCreatePinned(taskFunc, name, stackDepth, param, prio, taskHandle, 0)
}

func OsiTaskDelete(taskHandle unsafe.Pointer) {
	me := uintptr(runtimeGetgPtr())
	h := uintptr(taskHandle)

	if h == 0 || h == me {
		state := osLock()
		for id := uintptr(1); id < maxTasks; id++ {
			if taskTable[id].inUse && taskTable[id].g == me {
				taskTable[id] = taskSlot{}
			}
		}
		osUnlock(state)
		runtime.Goexit()
		return
	}

	if h < maxTasks {
		state := osLock()
		isSelf := taskTable[h].inUse && taskTable[h].g == me
		taskTable[h] = taskSlot{}
		osUnlock(state)
		if isSelf {
			runtime.Goexit()
		}
	}
}

func OsiTaskDelay(ticks uint32) {
	if ticks == 0 {
		runtime.Gosched()
		return
	}
	time.Sleep(time.Duration(ticks) * time.Millisecond)
}

func OsiTaskMsToTick(ms uint32) int32 {
	return int32(ms)
}

func OsiTaskGetCurrent() unsafe.Pointer {
	me := uintptr(runtimeGetgPtr())
	state := osLock()
	for id := uintptr(1); id < maxTasks; id++ {
		if taskTable[id].inUse && taskTable[id].g == me {
			osUnlock(state)
			return unsafe.Pointer(id)
		}
	}
	osUnlock(state)
	return unsafe.Pointer(me)
}

func OsiTaskGetMaxPrio() int32 {
	return 25
}

// ---------------------------------------------------------------------------
// High-Resolution ETS Timers
// ---------------------------------------------------------------------------

type etsTimerC struct {
	next   unsafe.Pointer
	expire uint32
	period uint32
	fn     unsafe.Pointer
	priv   unsafe.Pointer
}

func ensureTimerLoop() {
	if timerLoopStarted.CompareAndSwap(0, 1) {
		//sigo:stacksize 8192
		go timerLoop()
	}
}

//sigo:stacksize 8192
func timerLoop() {
	for {
		timerWakeEv.Clear()

		var fireFn, fireArg unsafe.Pointer
		var hasWait bool
		var waitUs uint64

		now := micros()
		state := osLock()
		for id := uintptr(1); id < maxTimers; id++ {
			t := &timerTable[id]
			if !t.inUse || !t.armed {
				continue
			}
			if t.deadline <= now {
				fireFn = t.fn
				fireArg = t.arg
				if t.repeat && t.periodUs > 0 {
					t.deadline = now + t.periodUs
				} else {
					t.armed = false
				}
				break
			}
			rem := t.deadline - now
			if !hasWait || rem < waitUs {
				hasWait = true
				waitUs = rem
			}
		}
		osUnlock(state)

		if fireFn != nil {
			cRadioCallTimer(fireFn, fireArg)
			continue
		}

		if !hasWait {
			timerWakeEv.Wait()
			continue
		}

		d := time.Duration(waitUs) * time.Microsecond
		if d < time.Millisecond {
			if waitUs <= 250 {
				delayMicros(uint32(waitUs))
				continue
			}
			d = time.Millisecond
		}
		timerWakeEv.WaitTimeout(d)
	}
}

func findTimerSlotLocked(ptimer unsafe.Pointer) uintptr {
	if ptimer == nil {
		return 0
	}
	et := (*etsTimerC)(ptimer)
	id := uintptr(et.priv)
	if id >= 1 && id < maxTimers && timerTable[id].inUse && timerTable[id].etsPtr == uintptr(ptimer) {
		return id
	}
	for i := uintptr(1); i < maxTimers; i++ {
		if timerTable[i].inUse && timerTable[i].etsPtr == uintptr(ptimer) {
			et.priv = unsafe.Pointer(i)
			return i
		}
	}
	return 0
}

func OsiTimerSetfn(ptimer, pfunction, parg unsafe.Pointer) {
	if ptimer == nil {
		return
	}
	ensureTimerLoop()

	et := (*etsTimerC)(ptimer)
	state := osLock()
	id := findTimerSlotLocked(ptimer)
	if id == 0 {
		for i := uintptr(1); i < maxTimers; i++ {
			if !timerTable[i].inUse {
				id = i
				break
			}
		}
		if id == 0 {
			osUnlock(state)
			panic("esp32/radio: timer table exhausted")
		}
	}
	timerTable[id] = timerSlot{
		inUse:  true,
		etsPtr: uintptr(ptimer),
		fn:     pfunction,
		arg:    parg,
	}
	et.next = nil
	et.expire = 0
	et.period = 0
	et.fn = nil
	et.priv = unsafe.Pointer(id)
	osUnlock(state)
}

func OsiTimerArmUs(ptimer unsafe.Pointer, us uint32, repeat bool) {
	if ptimer == nil {
		return
	}
	ensureTimerLoop()

	now := micros()
	state := osLock()
	id := findTimerSlotLocked(ptimer)
	if id != 0 {
		t := &timerTable[id]
		t.periodUs = uint64(us)
		t.deadline = now + uint64(us)
		t.repeat = repeat
		t.armed = true
	}
	osUnlock(state)

	timerWakeEv.Signal()
}

func OsiTimerArm(ptimer unsafe.Pointer, ms uint32, repeat bool) {
	us := uint64(ms) * 1000
	if us > 0xFFFF_FFFF {
		us = 0xFFFF_FFFF
	}
	OsiTimerArmUs(ptimer, uint32(us), repeat)
}

func OsiTimerDisarm(ptimer unsafe.Pointer) {
	if ptimer == nil {
		return
	}
	state := osLock()
	id := findTimerSlotLocked(ptimer)
	if id != 0 {
		timerTable[id].armed = false
	}
	osUnlock(state)
}

func OsiTimerDone(ptimer unsafe.Pointer) {
	if ptimer == nil {
		return
	}
	et := (*etsTimerC)(ptimer)
	state := osLock()
	id := findTimerSlotLocked(ptimer)
	if id != 0 {
		timerTable[id] = timerSlot{}
		et.priv = nil
	}
	osUnlock(state)
}

// ---------------------------------------------------------------------------
// Radio / MAC / Clock / Time / Event Callbacks
// ---------------------------------------------------------------------------

func OsiReadMac(macOut unsafe.Pointer, ifType uint32) int32 {
	if macOut == nil {
		return -1
	}
	mac, ok := InterfaceMAC(ifType)
	if !ok {
		return -1
	}
	dst := unsafe.Slice((*byte)(macOut), 6)
	copy(dst, mac[:])
	return 0
}

func OsiWifiResetMac() {
	ResetWifiMAC()
}

func OsiWifiClockEnable() {
	EnableWifiClock()
}

func OsiWifiClockDisable() {
	DisableWifiClock()
}

func OsiSlowclkCalGet() uint32 {
	return SlowclkCalGet()
}

func OsiLogTimestamp() uint32 {
	return uint32(micros() / 1000)
}

func OsiPhyEnableClock() {
	EnablePhyClock()
}

func OsiPhyDisableClock() {
	DisablePhyClock()
}

func OsiEventPost(eventBase unsafe.Pointer, eventID int32, eventData unsafe.Pointer, eventDataSize uintptr, ticksToWait uint32) int32 {
	h := eventHandler.Load()
	if h == nil {
		return -1
	}
	(*h)(eventBase, eventID, eventData, eventDataSize)
	return 0
}
