//go:build esp32 || esp32c3 || esp32s2 || esp32s3

package radio

import "unsafe"

//sigo:extern __internal_heap_start
var __internal_heap_start byte

//sigo:extern __internal_heap_end
var __internal_heap_end byte

const (
	internalAlign     uintptr = 16
	internalHdrSize   uintptr = 16
	internalMinSplit  uintptr = internalHdrSize + internalAlign
	internalUsedMagic uint32  = 0x51601A7A
)

// internalBlock sits immediately before each 16-byte-aligned payload in the
// dedicated internal-DRAM arena ([__internal_heap_start, __internal_heap_end))
// that linker scripts reserve when the Go heap is placed in PSRAM.
type internalBlock struct {
	size uintptr
	used uint32
	pad0 uint32
	pad1 uintptr
}

var (
	internalInited     bool
	internalHasArena   bool
	internalArenaStart uintptr
	internalArenaEnd   uintptr
	internalFreeBytes  uintptr
)

//sigo:section .iram1
func initInternalArenaLocked() {
	if internalInited {
		return
	}
	internalInited = true

	rawStart := uintptr(unsafe.Pointer(&__internal_heap_start))
	rawEnd := uintptr(unsafe.Pointer(&__internal_heap_end))
	if rawEnd <= rawStart {
		return
	}
	start := (rawStart + (internalAlign - 1)) &^ (internalAlign - 1)
	end := rawEnd &^ (internalAlign - 1)
	if end <= start || end-start < internalMinSplit {
		return
	}

	internalArenaStart = start
	internalArenaEnd = end
	internalHasArena = true
	blk := (*internalBlock)(unsafe.Pointer(start))
	*blk = internalBlock{size: end - start}
	internalFreeBytes = (end - start) - internalHdrSize
}

//sigo:section .iram1
func isInternalPtr(ptr unsafe.Pointer) bool {
	p := uintptr(ptr)
	rawStart := uintptr(unsafe.Pointer(&__internal_heap_start))
	rawEnd := uintptr(unsafe.Pointer(&__internal_heap_end))
	return rawEnd > rawStart && p >= rawStart && p < rawEnd
}

// FreeInternalRAM returns the number of free bytes available for internal-DRAM
// radio allocations (from the dedicated internal arena when the Go heap is in
// PSRAM, or from the main sbrk heap when the heap is already in internal RAM).
func FreeInternalRAM() int {
	return int(sigoOsiFreeInternalHeapSize())
}

//sigo:export sigoOsiFreeInternalHeapSize _sigo_osi_free_internal_heap_size
//sigo:section .iram1
func sigoOsiFreeInternalHeapSize() uint32 {
	state := osLock()
	initInternalArenaLocked()
	if internalHasArena {
		freeBytes := internalFreeBytes
		osUnlock(state)
		if internalFallbackToMainHeap {
			freeBytes += uintptr(cRadioSbrkFreeBytes())
		}
		return uint32(freeBytes)
	}
	osUnlock(state)
	return cRadioSbrkFreeBytes()
}

// tryMallocInternalArena allocates strictly from the dedicated internal-DRAM
// arena ([__internal_heap_start, __internal_heap_end)) without falling back to
// the main heap.
//
//sigo:section .iram1
func tryMallocInternalArena(size uintptr) unsafe.Pointer {
	if size == 0 {
		size = 1
	}
	state := osLock()
	initInternalArenaLocked()
	if !internalHasArena {
		osUnlock(state)
		return nil
	}

	payload := (size + (internalAlign - 1)) &^ (internalAlign - 1)
	need := internalHdrSize + payload

	for cur := internalArenaStart; cur+internalHdrSize <= internalArenaEnd; {
		blk := (*internalBlock)(unsafe.Pointer(cur))
		if blk.size < internalMinSplit || cur+blk.size > internalArenaEnd {
			break
		}
		if blk.used == 0 && blk.size >= need {
			rem := blk.size - need
			if rem >= internalMinSplit {
				next := (*internalBlock)(unsafe.Pointer(cur + need))
				*next = internalBlock{size: rem}
				blk.size = need
				internalFreeBytes -= need
			} else {
				internalFreeBytes -= blk.size - internalHdrSize
			}
			blk.used = internalUsedMagic
			osUnlock(state)
			return unsafe.Pointer(cur + internalHdrSize)
		}
		cur += blk.size
	}

	osUnlock(state)
	return nil
}

// tryCallocInternalArena allocates zero-initialized memory strictly from the
// dedicated internal-DRAM arena without falling back to the main heap.
//
//sigo:section .iram1
func tryCallocInternalArena(nmemb, size uintptr) unsafe.Pointer {
	if nmemb != 0 && size > ^uintptr(0)/nmemb {
		return nil
	}
	total := nmemb * size
	if total == 0 {
		total = 1
	}
	p := tryMallocInternalArena(total)
	if p != nil {
		cMemset(p, 0, total)
	}
	return p
}

//sigo:export sigoOsiMallocInternal _sigo_osi_malloc_internal
//sigo:section .iram1
func sigoOsiMallocInternal(size uintptr) unsafe.Pointer {
	p := tryMallocInternalArena(size)
	if p == nil && (!internalHasArena || internalFallbackToMainHeap) {
		return mallocMainHeap(size)
	}
	return p
}

//sigo:export sigoOsiCallocInternal _sigo_osi_calloc_internal
//sigo:section .iram1
func sigoOsiCallocInternal(nmemb, size uintptr) unsafe.Pointer {
	if nmemb != 0 && size > ^uintptr(0)/nmemb {
		return nil
	}
	p := tryCallocInternalArena(nmemb, size)
	if p == nil && (!internalHasArena || internalFallbackToMainHeap) {
		return callocMainHeap(nmemb, size)
	}
	return p
}

//sigo:export sigoOsiZallocInternal _sigo_osi_zalloc_internal
//sigo:section .iram1
func sigoOsiZallocInternal(size uintptr) unsafe.Pointer {
	return sigoOsiCallocInternal(1, size)
}

//sigo:export sigoOsiReallocInternal _sigo_osi_realloc_internal
func sigoOsiReallocInternal(ptr unsafe.Pointer, size uintptr) unsafe.Pointer {
	if ptr == nil {
		return sigoOsiMallocInternal(size)
	}
	if size == 0 {
		sigoOsiFree(ptr)
		return nil
	}
	if !isInternalPtr(ptr) {
		return sigoOsiRealloc(ptr, size)
	}

	p := uintptr(ptr)
	state := osLock()
	if !internalHasArena || p < internalArenaStart+internalHdrSize || p >= internalArenaEnd || p&(internalAlign-1) != 0 {
		osUnlock(state)
		return nil
	}
	blk := (*internalBlock)(unsafe.Pointer(p - internalHdrSize))
	if blk.used != internalUsedMagic || blk.size <= internalHdrSize {
		osUnlock(state)
		return nil
	}
	oldCap := blk.size - internalHdrSize
	osUnlock(state)

	if size <= oldCap {
		return ptr
	}
	dst := sigoOsiMallocInternal(size)
	if dst == nil {
		return nil
	}
	cMemcpy(dst, ptr, oldCap)
	sigoInternalFree(ptr)
	return dst
}

//sigo:export sigoInternalFree _sigo_internal_free
//sigo:section .iram1
func sigoInternalFree(ptr unsafe.Pointer) {
	if ptr == nil {
		return
	}
	p := uintptr(ptr)
	state := osLock()
	if !internalHasArena || p < internalArenaStart+internalHdrSize || p >= internalArenaEnd || p&(internalAlign-1) != 0 {
		osUnlock(state)
		return
	}
	blk := (*internalBlock)(unsafe.Pointer(p - internalHdrSize))
	if blk.used != internalUsedMagic {
		osUnlock(state)
		return
	}
	blk.used = 0
	internalFreeBytes += blk.size - internalHdrSize

	// Coalesce adjacent free blocks in a single linear pass.
	for cur := internalArenaStart; cur+internalHdrSize <= internalArenaEnd; {
		b := (*internalBlock)(unsafe.Pointer(cur))
		if b.size < internalMinSplit || cur+b.size > internalArenaEnd {
			break
		}
		if b.used == 0 {
			for cur+b.size+internalHdrSize <= internalArenaEnd {
				nxt := (*internalBlock)(unsafe.Pointer(cur + b.size))
				if nxt.used != 0 || nxt.size < internalMinSplit || cur+b.size+nxt.size > internalArenaEnd {
					break
				}
				b.size += nxt.size
				internalFreeBytes += internalHdrSize
			}
		}
		cur += b.size
	}
	osUnlock(state)
}
