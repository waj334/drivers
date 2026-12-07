//go:build esp32c3

package wifi

import (
	"event"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3"
	"pkg.si-go.dev/chip/riscv/rv32"
)

const (
	osiTimeBlocking uint32 = 0xFFFF_FFFF

	maxThreads     = 32
	maxWaiters     = 16
	maxSemaphores  = 96
	maxMutexes     = 64
	maxQueues      = 32
	maxEventGroups = 16
	maxTimers      = 64
	maxTasks       = 8
	maxNVSEntries  = 32
)

// Runtime hooks exported by SiGo's runtime package.
//
//sigo:extern runtimeGetgPtr runtime.getgPtr
func runtimeGetgPtr() unsafe.Pointer

//sigo:extern runtimeCCalloc runtime.cCalloc
func runtimeCCalloc(nmemb, size uintptr) unsafe.Pointer

//sigo:extern runtimeCFree runtime.cFree
func runtimeCFree(ptr unsafe.Pointer)

// C memory primitives (picolibc, interrupt-safe via rv32 libc lock).
//
//sigo:extern cMalloc malloc
func cMalloc(size uintptr) unsafe.Pointer

//sigo:extern cCalloc calloc
func cCalloc(nmemb, size uintptr) unsafe.Pointer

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
	// Allocate a blank slot first.
	for i := uint8(0); i < maxThreads; i++ {
		if threadTable[i].g == 0 {
			threadTable[i].g = g
			return i
		}
	}
	// Recycle a slot from an exited/idle goroutine that is not parked.
	for i := uint8(0); i < maxThreads; i++ {
		if !threadTable[i].waiting {
			threadTable[i].g = g
			if sid := threadTable[i].threadSem; sid != 0 && sid < maxSemaphores {
				semTable[sid].count = 0
			}
			return i
		}
	}
	panic("esp32/wifi: thread table exhausted")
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
	panic("esp32/wifi: semaphore table exhausted")
}

// ---------------------------------------------------------------------------
// Interrupts & Critical Sections
// ---------------------------------------------------------------------------

//sigo:export sigoOsiSetIntr _sigo_osi_set_intr
func sigoOsiSetIntr(cpuNo int32, intrSource, intrNum uint32, intrPrio int32) {
	// Interrupt routing to CPU lineDevices is handled by esp32c3's intmatrix
	// when enableWifiISR() enables WIFI_MAC (0) and WIFI_PWR (2).
}

//sigo:export sigoOsiClearIntr _sigo_osi_clear_intr
func sigoOsiClearIntr(intrSource, intrNum uint32) {}

//sigo:export sigoOsiSetISR _sigo_osi_set_isr
func sigoOsiSetISR(n int32, fn, arg unsafe.Pointer) {
	state := rv32.DisableInterrupts()
	wifiISRFunc = fn
	wifiISRArg = arg
	rv32.EnableInterrupts(state)
	enableWifiISR()
}

//sigo:export sigoOsiIntsOn _sigo_osi_ints_on
//sigo:section .iram1
func sigoOsiIntsOn(mask uint32) {
	if mask != 0 {
		enableWifiISR()
	}
}

//sigo:export sigoOsiIntsOff _sigo_osi_ints_off
//sigo:section .iram1
func sigoOsiIntsOff(mask uint32) {
	if mask != 0 {
		disableWifiISR()
	}
}

//sigo:export sigoOsiIsFromISR _sigo_osi_is_from_isr
//sigo:section .iram1
func sigoOsiIsFromISR() bool {
	return rv32.InInterrupt()
}

//sigo:export sigoOsiIsInISR _sigo_osi_is_in_isr
//sigo:section .iram1
func sigoOsiIsInISR() int32 {
	if rv32.InInterrupt() {
		return 1
	}
	return 0
}

//sigo:export sigoOsiSpinLockCreate _sigo_osi_spin_lock_create
func sigoOsiSpinLockCreate() unsafe.Pointer {
	state := rv32.DisableInterrupts()
	id := allocSemLocked(1, 1)
	rv32.EnableInterrupts(state)
	return unsafe.Pointer(id)
}

//sigo:export sigoOsiSpinLockDelete _sigo_osi_spin_lock_delete
func sigoOsiSpinLockDelete(lock unsafe.Pointer) {
	sigoOsiSemphrDelete(lock)
}

//sigo:export sigoOsiWifiIntDisable _sigo_osi_wifi_int_disable
//sigo:section .iram1
func sigoOsiWifiIntDisable(mux unsafe.Pointer) uint32 {
	return rv32.DisableInterrupts()
}

//sigo:export sigoOsiWifiIntRestore _sigo_osi_wifi_int_restore
//sigo:section .iram1
func sigoOsiWifiIntRestore(mux unsafe.Pointer, tmp uint32) {
	rv32.EnableInterrupts(tmp)
}

//sigo:export sigoOsiTaskYieldFromISR _sigo_osi_task_yield_from_isr
//sigo:section .iram1
func sigoOsiTaskYieldFromISR() {
	runtime.Gosched()
}

// ---------------------------------------------------------------------------
// Semaphores & Per-Thread Semaphore
// ---------------------------------------------------------------------------

//sigo:export sigoOsiSemphrCreate _sigo_osi_semphr_create
func sigoOsiSemphrCreate(max, init uint32) unsafe.Pointer {
	state := rv32.DisableInterrupts()
	id := allocSemLocked(max, init)
	rv32.EnableInterrupts(state)
	return unsafe.Pointer(id)
}

//sigo:export sigoOsiSemphrDelete _sigo_osi_semphr_delete
func sigoOsiSemphrDelete(semphr unsafe.Pointer) {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return
	}
	state := rv32.DisableInterrupts()
	semTable[id] = semSlot{}
	rv32.EnableInterrupts(state)
}

//sigo:export sigoOsiSemphrTake _sigo_osi_semphr_take
func sigoOsiSemphrTake(semphr unsafe.Pointer, blockTimeTick uint32) int32 {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return 0
	}

	state := rv32.DisableInterrupts()
	s := &semTable[id]
	if !s.inUse {
		rv32.EnableInterrupts(state)
		return 0
	}
	if s.count > 0 {
		s.count--
		rv32.EnableInterrupts(state)
		return 1
	}
	if blockTimeTick == 0 || rv32.InInterrupt() {
		rv32.EnableInterrupts(state)
		return 0
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.granted = false
	ts.waiting = true
	s.waiters.push(tid)
	rv32.EnableInterrupts(state)

	ts.ev.Clear()
	// Re-check granted after Clear in case an ISR signalled between
	// EnableInterrupts and Clear.
	state = rv32.DisableInterrupts()
	alreadyGranted := ts.granted
	rv32.EnableInterrupts(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = rv32.DisableInterrupts()
	ts.waiting = false
	if ts.granted {
		rv32.EnableInterrupts(state)
		return 1
	}
	s.waiters.remove(tid)
	rv32.EnableInterrupts(state)
	return 0
}

//sigo:export sigoOsiSemphrGive _sigo_osi_semphr_give
//sigo:section .iram1
func sigoOsiSemphrGive(semphr unsafe.Pointer) int32 {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return 0
	}

	state := rv32.DisableInterrupts()
	s := &semTable[id]
	if !s.inUse {
		rv32.EnableInterrupts(state)
		return 0
	}
	if tid, ok := s.waiters.pop(); ok {
		threadTable[tid].granted = true
		rv32.EnableInterrupts(state)
		threadTable[tid].ev.Signal()
		return 1
	}
	if s.count < s.max {
		s.count++
		rv32.EnableInterrupts(state)
		return 1
	}
	rv32.EnableInterrupts(state)
	return 0
}

//sigo:export sigoOsiSemphrTakeFromISR _sigo_osi_semphr_take_from_isr
//sigo:section .iram1
func sigoOsiSemphrTakeFromISR(semphr, hptw unsafe.Pointer) int32 {
	id := uintptr(semphr)
	if id == 0 || id >= maxSemaphores {
		return 0
	}
	state := rv32.DisableInterrupts()
	s := &semTable[id]
	ok := int32(0)
	if s.inUse && s.count > 0 {
		s.count--
		ok = 1
	}
	rv32.EnableInterrupts(state)
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return ok
}

//sigo:export sigoOsiSemphrGiveFromISR _sigo_osi_semphr_give_from_isr
//sigo:section .iram1
func sigoOsiSemphrGiveFromISR(semphr, hptw unsafe.Pointer) int32 {
	res := sigoOsiSemphrGive(semphr)
	if hptw != nil && res != 0 {
		*(*int32)(hptw) = 1
	}
	return res
}

//sigo:export sigoOsiWifiThreadSemphrGet _sigo_osi_wifi_thread_semphr_get
func sigoOsiWifiThreadSemphrGet() unsafe.Pointer {
	state := rv32.DisableInterrupts()
	tid := currentThreadSlotLocked()
	sid := threadTable[tid].threadSem
	if sid == 0 {
		sid = allocSemLocked(1, 0)
		threadTable[tid].threadSem = sid
	}
	rv32.EnableInterrupts(state)
	return unsafe.Pointer(sid)
}

// ---------------------------------------------------------------------------
// Mutexes & Recursive Mutexes
// ---------------------------------------------------------------------------

func createMutex(recursive bool) unsafe.Pointer {
	state := rv32.DisableInterrupts()
	for id := uintptr(1); id < maxMutexes; id++ {
		if !mutexTable[id].inUse {
			mutexTable[id] = mutexSlot{
				inUse:     true,
				recursive: recursive,
			}
			rv32.EnableInterrupts(state)
			return unsafe.Pointer(id)
		}
	}
	rv32.EnableInterrupts(state)
	panic("esp32/wifi: mutex table exhausted")
}

//sigo:export sigoOsiMutexCreate _sigo_osi_mutex_create
func sigoOsiMutexCreate() unsafe.Pointer {
	return createMutex(false)
}

//sigo:export sigoOsiRecursiveMutexCreate _sigo_osi_recursive_mutex_create
func sigoOsiRecursiveMutexCreate() unsafe.Pointer {
	return createMutex(true)
}

//sigo:export sigoOsiMutexDelete _sigo_osi_mutex_delete
func sigoOsiMutexDelete(mutex unsafe.Pointer) {
	id := uintptr(mutex)
	if id == 0 || id >= maxMutexes {
		return
	}
	state := rv32.DisableInterrupts()
	mutexTable[id] = mutexSlot{}
	rv32.EnableInterrupts(state)
}

//sigo:export sigoOsiMutexLock _sigo_osi_mutex_lock
func sigoOsiMutexLock(mutex unsafe.Pointer) int32 {
	id := uintptr(mutex)
	if id == 0 || id >= maxMutexes {
		return 0
	}
	me := uintptr(runtimeGetgPtr())

	state := rv32.DisableInterrupts()
	m := &mutexTable[id]
	if !m.inUse {
		rv32.EnableInterrupts(state)
		return 0
	}
	if m.owner == 0 {
		m.owner = me
		m.depth = 1
		rv32.EnableInterrupts(state)
		return 1
	}
	if m.recursive && m.owner == me {
		m.depth++
		rv32.EnableInterrupts(state)
		return 1
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.granted = false
	ts.waiting = true
	m.waiters.push(tid)
	rv32.EnableInterrupts(state)

	for {
		ts.ev.Clear()
		state = rv32.DisableInterrupts()
		done := ts.granted
		rv32.EnableInterrupts(state)
		if done {
			break
		}
		ts.ev.Wait()
	}

	state = rv32.DisableInterrupts()
	ts.waiting = false
	rv32.EnableInterrupts(state)
	return 1
}

//sigo:export sigoOsiMutexUnlock _sigo_osi_mutex_unlock
func sigoOsiMutexUnlock(mutex unsafe.Pointer) int32 {
	id := uintptr(mutex)
	if id == 0 || id >= maxMutexes {
		return 0
	}

	state := rv32.DisableInterrupts()
	m := &mutexTable[id]
	if !m.inUse || m.depth == 0 {
		rv32.EnableInterrupts(state)
		return 0
	}
	m.depth--
	if m.depth > 0 {
		rv32.EnableInterrupts(state)
		return 1
	}

	if tid, ok := m.waiters.pop(); ok {
		m.owner = threadTable[tid].g
		m.depth = 1
		threadTable[tid].granted = true
		rv32.EnableInterrupts(state)
		threadTable[tid].ev.Signal()
		return 1
	}

	m.owner = 0
	rv32.EnableInterrupts(state)
	return 1
}

// ---------------------------------------------------------------------------
// Message Queues
// ---------------------------------------------------------------------------

//sigo:export sigoOsiQueueCreate _sigo_osi_queue_create
func sigoOsiQueueCreate(queueLen, itemSize uint32) unsafe.Pointer {
	if queueLen == 0 {
		queueLen = 1
	}
	var storage unsafe.Pointer
	if itemSize > 0 {
		storage = sigoOsiCalloc(uintptr(queueLen), uintptr(itemSize))
		if storage == nil {
			return nil
		}
	}

	state := rv32.DisableInterrupts()
	for id := uintptr(1); id < maxQueues; id++ {
		if !queueTable[id].inUse {
			queueTable[id] = queueSlot{
				inUse:    true,
				storage:  storage,
				itemSize: itemSize,
				cap:      queueLen,
			}
			rv32.EnableInterrupts(state)
			return unsafe.Pointer(id)
		}
	}
	rv32.EnableInterrupts(state)
	if storage != nil {
		sigoOsiFree(storage)
	}
	panic("esp32/wifi: queue table exhausted")
}

//sigo:export sigoOsiQueueDelete _sigo_osi_queue_delete
func sigoOsiQueueDelete(queue unsafe.Pointer) {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return
	}
	state := rv32.DisableInterrupts()
	storage := queueTable[id].storage
	queueTable[id] = queueSlot{}
	rv32.EnableInterrupts(state)
	if storage != nil {
		sigoOsiFree(storage)
	}
}

func (q *queueSlot) slotPtr(idx uint32) unsafe.Pointer {
	return unsafe.Add(q.storage, uintptr(idx*q.itemSize))
}

func queueSendCommon(queue, item unsafe.Pointer, blockTimeTick uint32, front bool) int32 {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return 0
	}

	state := rv32.DisableInterrupts()
	q := &queueTable[id]
	if !q.inUse {
		rv32.EnableInterrupts(state)
		return 0
	}

	// Direct handoff if a receiver is already waiting (queue is empty).
	if rxTid, ok := q.rxWaiters.pop(); ok {
		dst := threadTable[rxTid].itemPtr
		if dst != nil && item != nil && q.itemSize > 0 {
			cMemcpy(dst, item, uintptr(q.itemSize))
		}
		threadTable[rxTid].itemPtr = nil
		threadTable[rxTid].granted = true
		rv32.EnableInterrupts(state)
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
		rv32.EnableInterrupts(state)
		return 1
	}

	if blockTimeTick == 0 || rv32.InInterrupt() {
		rv32.EnableInterrupts(state)
		return 0
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.itemPtr = item
	ts.front = front
	ts.granted = false
	ts.waiting = true
	q.txWaiters.push(tid)
	rv32.EnableInterrupts(state)

	ts.ev.Clear()
	state = rv32.DisableInterrupts()
	alreadyGranted := ts.granted
	rv32.EnableInterrupts(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = rv32.DisableInterrupts()
	ts.waiting = false
	ts.itemPtr = nil
	if ts.granted {
		rv32.EnableInterrupts(state)
		return 1
	}
	q.txWaiters.remove(tid)
	rv32.EnableInterrupts(state)
	return 0
}

//sigo:export sigoOsiQueueSend _sigo_osi_queue_send
func sigoOsiQueueSend(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	return queueSendCommon(queue, item, blockTimeTick, false)
}

//sigo:export sigoOsiQueueSendToBack _sigo_osi_queue_send_to_back
func sigoOsiQueueSendToBack(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	return queueSendCommon(queue, item, blockTimeTick, false)
}

//sigo:export sigoOsiQueueSendToFront _sigo_osi_queue_send_to_front
func sigoOsiQueueSendToFront(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	return queueSendCommon(queue, item, blockTimeTick, true)
}

//sigo:export sigoOsiQueueSendFromISR _sigo_osi_queue_send_from_isr
//sigo:section .iram1
func sigoOsiQueueSendFromISR(queue, item, hptw unsafe.Pointer) int32 {
	res := queueSendCommon(queue, item, 0, false)
	if hptw != nil && res != 0 {
		*(*int32)(hptw) = 1
	}
	return res
}

//sigo:export sigoOsiQueueRecv _sigo_osi_queue_recv
func sigoOsiQueueRecv(queue, item unsafe.Pointer, blockTimeTick uint32) int32 {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return 0
	}

	state := rv32.DisableInterrupts()
	q := &queueTable[id]
	if !q.inUse {
		rv32.EnableInterrupts(state)
		return 0
	}

	if q.count > 0 {
		if item != nil && q.itemSize > 0 {
			cMemcpy(item, q.slotPtr(q.head), uintptr(q.itemSize))
		}
		q.head = (q.head + 1) % q.cap
		q.count--

		// If a sender was blocked waiting for space, copy its item now.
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
			rv32.EnableInterrupts(state)
			tx.ev.Signal()
			return 1
		}

		rv32.EnableInterrupts(state)
		return 1
	}

	if blockTimeTick == 0 || rv32.InInterrupt() {
		rv32.EnableInterrupts(state)
		return 0
	}

	tid := currentThreadSlotLocked()
	ts := &threadTable[tid]
	ts.itemPtr = item
	ts.granted = false
	ts.waiting = true
	q.rxWaiters.push(tid)
	rv32.EnableInterrupts(state)

	ts.ev.Clear()
	state = rv32.DisableInterrupts()
	alreadyGranted := ts.granted
	rv32.EnableInterrupts(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = rv32.DisableInterrupts()
	ts.waiting = false
	ts.itemPtr = nil
	if ts.granted {
		rv32.EnableInterrupts(state)
		return 1
	}
	q.rxWaiters.remove(tid)
	rv32.EnableInterrupts(state)
	return 0
}

//sigo:export sigoOsiQueueMsgWaiting _sigo_osi_queue_msg_waiting
//sigo:section .iram1
func sigoOsiQueueMsgWaiting(queue unsafe.Pointer) uint32 {
	id := uintptr(queue)
	if id == 0 || id >= maxQueues {
		return 0
	}
	state := rv32.DisableInterrupts()
	n := queueTable[id].count
	rv32.EnableInterrupts(state)
	return n
}

// wifi_create_queue returns a pointer to wifi_static_queue_t whose first word
// is the QueueHandle_t passed back into queue_send / queue_recv.
//
//sigo:export sigoOsiWifiCreateQueue _sigo_osi_wifi_create_queue
func sigoOsiWifiCreateQueue(queueLen, itemSize int32) unsafe.Pointer {
	q := sigoOsiQueueCreate(uint32(queueLen), uint32(itemSize))
	if q == nil {
		return nil
	}
	// sizeof(wifi_static_queue_t) == 2 * sizeof(void*) == 8 bytes on rv32.
	box := sigoOsiCalloc(2, unsafe.Sizeof(uintptr(0)))
	if box == nil {
		sigoOsiQueueDelete(q)
		return nil
	}
	*(*unsafe.Pointer)(box) = q
	queueTable[uintptr(q)].staticBox = box
	return box
}

//sigo:export sigoOsiWifiDeleteQueue _sigo_osi_wifi_delete_queue
func sigoOsiWifiDeleteQueue(staticQueue unsafe.Pointer) {
	if staticQueue == nil {
		return
	}
	q := *(*unsafe.Pointer)(staticQueue)
	sigoOsiQueueDelete(q)
	sigoOsiFree(staticQueue)
}

// ---------------------------------------------------------------------------
// Event Groups
// ---------------------------------------------------------------------------

//sigo:export sigoOsiEventGroupCreate _sigo_osi_event_group_create
func sigoOsiEventGroupCreate() unsafe.Pointer {
	state := rv32.DisableInterrupts()
	for id := uintptr(1); id < maxEventGroups; id++ {
		if !eventGroupTable[id].inUse {
			eventGroupTable[id] = eventGroupSlot{inUse: true}
			rv32.EnableInterrupts(state)
			return unsafe.Pointer(id)
		}
	}
	rv32.EnableInterrupts(state)
	panic("esp32/wifi: event group table exhausted")
}

//sigo:export sigoOsiEventGroupDelete _sigo_osi_event_group_delete
func sigoOsiEventGroupDelete(eg unsafe.Pointer) {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return
	}
	state := rv32.DisableInterrupts()
	eventGroupTable[id] = eventGroupSlot{}
	rv32.EnableInterrupts(state)
}

func egMatches(bits, mask uint32, waitAll bool) bool {
	if waitAll {
		return (bits & mask) == mask
	}
	return (bits & mask) != 0
}

//sigo:export sigoOsiEventGroupSetBits _sigo_osi_event_group_set_bits
func sigoOsiEventGroupSetBits(eg unsafe.Pointer, bits uint32) uint32 {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return 0
	}
	var toWake [maxWaiters]uint8
	var wakeCount int
	var clearMask uint32

	state := rv32.DisableInterrupts()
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
	rv32.EnableInterrupts(state)

	for i := 0; i < wakeCount; i++ {
		threadTable[toWake[i]].ev.Signal()
	}
	return res
}

//sigo:export sigoOsiEventGroupClearBits _sigo_osi_event_group_clear_bits
func sigoOsiEventGroupClearBits(eg unsafe.Pointer, bits uint32) uint32 {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return 0
	}
	state := rv32.DisableInterrupts()
	prev := eventGroupTable[id].bits
	eventGroupTable[id].bits &^= bits
	rv32.EnableInterrupts(state)
	return prev
}

//sigo:export sigoOsiEventGroupWaitBits _sigo_osi_event_group_wait_bits
func sigoOsiEventGroupWaitBits(eg unsafe.Pointer, bitsToWaitFor uint32, clearOnExit, waitForAllBits int32, blockTimeTick uint32) uint32 {
	id := uintptr(eg)
	if id == 0 || id >= maxEventGroups {
		return 0
	}
	clear := clearOnExit != 0
	waitAll := waitForAllBits != 0

	state := rv32.DisableInterrupts()
	e := &eventGroupTable[id]
	if egMatches(e.bits, bitsToWaitFor, waitAll) {
		res := e.bits
		if clear {
			e.bits &^= bitsToWaitFor
		}
		rv32.EnableInterrupts(state)
		return res
	}
	if blockTimeTick == 0 || rv32.InInterrupt() {
		res := e.bits
		rv32.EnableInterrupts(state)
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
	rv32.EnableInterrupts(state)

	ts.ev.Clear()
	state = rv32.DisableInterrupts()
	alreadyGranted := ts.granted
	rv32.EnableInterrupts(state)

	if !alreadyGranted {
		if blockTimeTick == osiTimeBlocking {
			ts.ev.Wait()
		} else {
			ts.ev.WaitTimeout(time.Duration(blockTimeTick) * time.Millisecond)
		}
	}

	state = rv32.DisableInterrupts()
	ts.waiting = false
	if ts.granted {
		res := ts.egResult
		rv32.EnableInterrupts(state)
		return res
	}
	e.waiters.remove(tid)
	res := e.bits
	rv32.EnableInterrupts(state)
	return res
}

// ---------------------------------------------------------------------------
// ---------------------------------------------------------------------------
// GC-Cooperative Heap Allocators
// ---------------------------------------------------------------------------

//sigo:export sigoOsiMalloc _sigo_osi_malloc
//sigo:section .iram1
func sigoOsiMalloc(size uintptr) unsafe.Pointer {
	if size == 0 {
		size = 1
	}
	if rv32.InInterrupt() {
		return cMalloc(size)
	}
	return runtimeCCalloc(1, size)
}

//sigo:export sigoOsiCalloc _sigo_osi_calloc
//sigo:section .iram1
func sigoOsiCalloc(nmemb, size uintptr) unsafe.Pointer {
	total := nmemb * size
	if total == 0 {
		total = 1
	}
	if rv32.InInterrupt() {
		p := cMalloc(total)
		if p != nil {
			cMemset(p, 0, total)
		}
		return p
	}
	return runtimeCCalloc(nmemb, size)
}

//sigo:export sigoOsiZalloc _sigo_osi_zalloc
//sigo:section .iram1
func sigoOsiZalloc(size uintptr) unsafe.Pointer {
	return sigoOsiCalloc(1, size)
}

//sigo:export sigoOsiRealloc _sigo_osi_realloc
func sigoOsiRealloc(ptr unsafe.Pointer, size uintptr) unsafe.Pointer {
	if ptr == nil {
		return sigoOsiMalloc(size)
	}
	if size == 0 {
		sigoOsiFree(ptr)
		return nil
	}
	p := cRealloc(ptr, size)
	if p == nil && !rv32.InInterrupt() {
		runtime.GC()
		p = cRealloc(ptr, size)
	}
	return p
}

//sigo:export sigoOsiFree _sigo_osi_free
//sigo:section .iram1
func sigoOsiFree(ptr unsafe.Pointer) {
	if ptr == nil {
		return
	}
	if rv32.InInterrupt() {
		cFree(ptr)
		return
	}
	runtimeCFree(ptr)
}

// ---------------------------------------------------------------------------
// Tasks (Goroutines)
// ---------------------------------------------------------------------------

//sigo:stacksize 12288
func runWifiTask(slotIdx uintptr) {
	state := rv32.DisableInterrupts()
	fn := taskTable[slotIdx].fn
	param := taskTable[slotIdx].param
	taskTable[slotIdx].g = uintptr(runtimeGetgPtr())
	rv32.EnableInterrupts(state)

	if fn != nil {
		cCallTask(fn, param)
	}

	state = rv32.DisableInterrupts()
	taskTable[slotIdx] = taskSlot{}
	rv32.EnableInterrupts(state)
}

//sigo:export sigoOsiTaskCreatePinned _sigo_osi_task_create_pinned
func sigoOsiTaskCreatePinned(taskFunc, name unsafe.Pointer, stackDepth uint32, param unsafe.Pointer, prio uint32, taskHandle unsafe.Pointer, coreID uint32) int32 {
	state := rv32.DisableInterrupts()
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
	rv32.EnableInterrupts(state)
	if slot == 0 {
		return 0
	}

	if taskHandle != nil {
		*(*uintptr)(taskHandle) = slot
	}

	//sigo:stacksize 12288
	go runWifiTask(slot)
	for {
		state := rv32.DisableInterrupts()
		started := !taskTable[slot].inUse || taskTable[slot].g != 0
		rv32.EnableInterrupts(state)
		if started {
			break
		}
		runtime.Gosched()
	}
	return 1
}

//sigo:export sigoOsiTaskCreate _sigo_osi_task_create
func sigoOsiTaskCreate(taskFunc, name unsafe.Pointer, stackDepth uint32, param unsafe.Pointer, prio uint32, taskHandle unsafe.Pointer) int32 {
	return sigoOsiTaskCreatePinned(taskFunc, name, stackDepth, param, prio, taskHandle, 0)
}

//sigo:export sigoOsiTaskDelete _sigo_osi_task_delete
func sigoOsiTaskDelete(taskHandle unsafe.Pointer) {
	me := uintptr(runtimeGetgPtr())
	h := uintptr(taskHandle)

	if h == 0 || h == me {
		state := rv32.DisableInterrupts()
		for id := uintptr(1); id < maxTasks; id++ {
			if taskTable[id].inUse && taskTable[id].g == me {
				taskTable[id] = taskSlot{}
			}
		}
		rv32.EnableInterrupts(state)
		runtime.Goexit()
		return
	}

	if h < maxTasks {
		state := rv32.DisableInterrupts()
		isSelf := taskTable[h].inUse && taskTable[h].g == me
		taskTable[h] = taskSlot{}
		rv32.EnableInterrupts(state)
		if isSelf {
			runtime.Goexit()
		}
	}
}

//sigo:export sigoOsiTaskDelay _sigo_osi_task_delay
func sigoOsiTaskDelay(ticks uint32) {
	if ticks == 0 {
		runtime.Gosched()
		return
	}
	time.Sleep(time.Duration(ticks) * time.Millisecond)
}

//sigo:export sigoOsiTaskMsToTick _sigo_osi_task_ms_to_tick
func sigoOsiTaskMsToTick(ms uint32) int32 {
	return int32(ms)
}

//sigo:export sigoOsiTaskGetCurrent _sigo_osi_task_get_current
func sigoOsiTaskGetCurrent() unsafe.Pointer {
	me := uintptr(runtimeGetgPtr())
	state := rv32.DisableInterrupts()
	for id := uintptr(1); id < maxTasks; id++ {
		if taskTable[id].inUse && taskTable[id].g == me {
			rv32.EnableInterrupts(state)
			return unsafe.Pointer(id)
		}
	}
	rv32.EnableInterrupts(state)
	return unsafe.Pointer(me)
}

//sigo:export sigoOsiTaskGetMaxPrio _sigo_osi_task_get_max_prio
func sigoOsiTaskGetMaxPrio() int32 {
	return 25
}

// ---------------------------------------------------------------------------
// High-Resolution ETS Timers
// ---------------------------------------------------------------------------

// etsTimerC matches struct ets_timer in ESP-IDF's esp_private headers.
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

		now := esp32c3.Micros()
		state := rv32.DisableInterrupts()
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
		rv32.EnableInterrupts(state)

		if fireFn != nil {
			cCallTimer(fireFn, fireArg)
			continue
		}

		if !hasWait {
			timerWakeEv.Wait()
			continue
		}

		d := time.Duration(waitUs) * time.Microsecond
		if d < time.Millisecond {
			// Sub-millisecond timer: busy-yield briefly or wait 1 ms tick.
			if waitUs <= 250 {
				esp32c3.DelayMicros(uint32(waitUs))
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

//sigo:export sigoOsiTimerSetfn _sigo_osi_timer_setfn
func sigoOsiTimerSetfn(ptimer, pfunction, parg unsafe.Pointer) {
	if ptimer == nil {
		return
	}
	ensureTimerLoop()

	et := (*etsTimerC)(ptimer)
	state := rv32.DisableInterrupts()
	id := findTimerSlotLocked(ptimer)
	if id == 0 {
		for i := uintptr(1); i < maxTimers; i++ {
			if !timerTable[i].inUse {
				id = i
				break
			}
		}
		if id == 0 {
			rv32.EnableInterrupts(state)
			panic("esp32/wifi: timer table exhausted")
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
	rv32.EnableInterrupts(state)
}

//sigo:export sigoOsiTimerArmUs _sigo_osi_timer_arm_us
func sigoOsiTimerArmUs(ptimer unsafe.Pointer, us uint32, repeat bool) {
	if ptimer == nil {
		return
	}
	ensureTimerLoop()

	now := esp32c3.Micros()
	state := rv32.DisableInterrupts()
	id := findTimerSlotLocked(ptimer)
	if id != 0 {
		t := &timerTable[id]
		t.periodUs = uint64(us)
		t.deadline = now + uint64(us)
		t.repeat = repeat
		t.armed = true
	}
	rv32.EnableInterrupts(state)

	timerWakeEv.Signal()
}

//sigo:export sigoOsiTimerArm _sigo_osi_timer_arm
func sigoOsiTimerArm(ptimer unsafe.Pointer, ms uint32, repeat bool) {
	us := uint64(ms) * 1000
	if us > 0xFFFF_FFFF {
		us = 0xFFFF_FFFF
	}
	sigoOsiTimerArmUs(ptimer, uint32(us), repeat)
}

//sigo:export sigoOsiTimerDisarm _sigo_osi_timer_disarm
func sigoOsiTimerDisarm(ptimer unsafe.Pointer) {
	if ptimer == nil {
		return
	}
	state := rv32.DisableInterrupts()
	id := findTimerSlotLocked(ptimer)
	if id != 0 {
		timerTable[id].armed = false
	}
	rv32.EnableInterrupts(state)
}

//sigo:export sigoOsiTimerDone _sigo_osi_timer_done
func sigoOsiTimerDone(ptimer unsafe.Pointer) {
	if ptimer == nil {
		return
	}
	et := (*etsTimerC)(ptimer)
	state := rv32.DisableInterrupts()
	id := findTimerSlotLocked(ptimer)
	if id != 0 {
		timerTable[id] = timerSlot{}
		et.priv = nil
	}
	rv32.EnableInterrupts(state)
}

// ---------------------------------------------------------------------------
// Radio / MAC / Clock / NVS / Time / Event Callbacks
// ---------------------------------------------------------------------------

//sigo:export sigoOsiReadMac _sigo_osi_read_mac
func sigoOsiReadMac(macOut unsafe.Pointer, ifType uint32) int32 {
	if macOut == nil {
		return -1
	}
	mac, ok := interfaceMAC(ifType)
	if !ok {
		return -1
	}
	dst := unsafe.Slice((*byte)(macOut), 6)
	copy(dst, mac[:])
	return 0
}

//sigo:export sigoOsiWifiResetMac _sigo_osi_wifi_reset_mac
func sigoOsiWifiResetMac() {
	resetWifiMAC()
}

//sigo:export sigoOsiWifiClockEnable _sigo_osi_wifi_clock_enable
func sigoOsiWifiClockEnable() {}

//sigo:export sigoOsiWifiClockDisable _sigo_osi_wifi_clock_disable
func sigoOsiWifiClockDisable() {}

//sigo:export sigoOsiSlowclkCalGet _sigo_osi_slowclk_cal_get
func sigoOsiSlowclkCalGet() uint32 {
	return slowclkCalGet()
}

//sigo:export sigoOsiLogTimestamp _sigo_osi_log_timestamp
func sigoOsiLogTimestamp() uint32 {
	return uint32(esp32c3.Micros() / 1000)
}

//sigo:export sigoOsiPhyEnableClock _sigo_osi_phy_enable_clock
func sigoOsiPhyEnableClock() {
	enablePhyClock()
}

//sigo:export sigoOsiPhyDisableClock _sigo_osi_phy_disable_clock
func sigoOsiPhyDisableClock() {
	disablePhyClock()
}

//sigo:export sigoOsiEventPost _sigo_osi_event_post
func sigoOsiEventPost(eventBase unsafe.Pointer, eventID int32, eventData unsafe.Pointer, eventDataSize uintptr, ticksToWait uint32) int32 {
	handleWifiEvent(eventID, eventData, eventDataSize)
	return 0
}
