//go:build esp32 || esp32c3 || esp32s2 || esp32s3

package radio

import (
	radioc "C/./radio_headers.h"
	"C/stdio.h"
	"runtime/cgo"
	"sync/atomic"
	"unsafe"
)

//sigo:extern __heap_end
var __heap_end byte

//sigo:extern cRealFree __real_free
func cRealFree(ptr unsafe.Pointer)

//sigo:extern cSbrk sbrk
func cSbrk(incr int32) unsafe.Pointer

var radioDebugEnabled atomic.Bool

func cRadioSetDebug(enabled int32) {
	radioDebugEnabled.Store(enabled != 0)
}

// ---------------------------------------------------------------------------
// Heap Wrapper & sbrk Free-Space Probe
// ---------------------------------------------------------------------------

// Route direct C free() calls from vendor blobs (e.g. libpp's hal_crypto.o) to
// the internal-DRAM arena when ptr belongs to [__internal_heap_start, __internal_heap_end).
//
//sigo:export wrapFree __wrap_free
//sigo:section .iram1
func wrapFree(ptr unsafe.Pointer) {
	if isInternalPtr(ptr) {
		sigoInternalFree(ptr)
		return
	}
	cRealFree(ptr)
}

//sigo:section .iram1
func cRadioSbrkFreeBytes() uint32 {
	cur := uintptr(cSbrk(0))
	end := uintptr(unsafe.Pointer(&__heap_end))
	if end > cur {
		return uint32(end - cur)
	}
	return 0
}

// ---------------------------------------------------------------------------
// C ABI Printf / Log Hooks
// ---------------------------------------------------------------------------

// SharedVprint formats and writes a C `va_list` log message when radio debug
// output is enabled. Also exported as `sigo_shared_vprint` for C callers.
func SharedVprint(fmt *byte, ap cgo.VAList) {
	if !radioDebugEnabled.Load() || fmt == nil || sigoInterruptsDisabled() {
		return
	}
	var buf [192]byte
	n := stdio.vsnprintf(unsafe.Pointer(&buf[0]), uintptr(len(buf)), unsafe.Pointer(fmt), ap)
	if n <= 0 {
		return
	}
	if n >= int32(len(buf)) {
		n = int32(len(buf)) - 1
	}
	sigoRadioWrite(&buf[0], n)
}

//sigo:export coexistPrintf coexist_printf
func coexistPrintf(fmt *byte, args cgo.VarArgs) int32 {
	SharedVprint(fmt, args.VAList())
	return 0
}

//sigo:export phyPrintf phy_printf
func phyPrintf(fmt *byte, args cgo.VarArgs) int32 {
	SharedVprint(fmt, args.VAList())
	return 0
}

//sigo:export rtcPrintf rtc_printf
func rtcPrintf(fmt *byte, args cgo.VarArgs) int32 {
	SharedVprint(fmt, args.VAList())
	return 0
}

// ---------------------------------------------------------------------------
// PHY Low-Level & POSIX / ESP-IDF C ABI Symbols
// ---------------------------------------------------------------------------

//sigo:export cPhyEnterCritical phy_enter_critical
//sigo:section .iram1
func cPhyEnterCritical() uint32 {
	return osLock()
}

//sigo:export cPhyExitCritical phy_exit_critical
//sigo:section .iram1
func cPhyExitCritical(level uint32) {
	osUnlock(level)
}

//sigo:export cEspDportAccessRegRead esp_dport_access_reg_read
//sigo:section .iram1
func cEspDportAccessRegRead(reg uint32) uint32 {
	return sigoPhyDportRegRead(reg)
}

//sigo:export cRtcGetXtal rtc_get_xtal
//sigo:section .iram1
func cRtcGetXtal() uint32 {
	return sigoPhyRtcGetXtal()
}

//sigo:export cEspFillRandom esp_fill_random
func cEspFillRandom(buf unsafe.Pointer, n uintptr) {
	FillRandom(buf, uint32(n))
}

//sigo:export cEspRandom esp_random
func cEspRandom() uint32 {
	return randomUint32()
}

//sigo:export cEspTimerGetTime esp_timer_get_time
func cEspTimerGetTime() int64 {
	return int64(micros())
}

//sigo:export cEspEventPost esp_event_post
func cEspEventPost(eventBase unsafe.Pointer, eventID int32, eventData unsafe.Pointer, eventDataSize uintptr, ticksToWait uint32) int32 {
	return OsiEventPost(eventBase, eventID, eventData, eventDataSize, ticksToWait)
}

//sigo:export cVTaskDelay vTaskDelay
func cVTaskDelay(ticks uint32) {
	OsiTaskDelay(ticks)
}

//sigo:export cUsleep usleep
func cUsleep(us uint32) int32 {
	ms := (us + 999) / 1000
	if ms == 0 {
		ms = 1
	}
	OsiTaskDelay(ms)
	return 0
}

//sigo:export cSleep sleep
func cSleep(seconds uint32) uint32 {
	OsiTaskDelay(seconds * 1000)
	return 0
}

// GetTimeOfDay populates a C `struct timeval *` with the monotonic microsecond
// uptime. Also exported as `gettimeofday` for C callers.
func GetTimeOfDay(t unsafe.Pointer) int32 {
	if t != nil {
		tv := (*radioc.timeval)(t)
		us := int64(micros())
		tv.tv_sec = radioc.time_t(us / 1_000_000)
		tv.tv_usec = radioc.suseconds_t(us % 1_000_000)
	}
	return 0
}

//sigo:export cGettimeofday gettimeofday
func cGettimeofday(tv unsafe.Pointer, _ unsafe.Pointer) int32 {
	return GetTimeOfDay(tv)
}

// ---------------------------------------------------------------------------
// Shared Refcounted PHY Calibration (libphy.a)
// ---------------------------------------------------------------------------

var (
	sigoPhyCalData    radioc.esp_phy_calibration_data_t
	sigoPhyRefCount   int32
	sigoPhyCalibrated bool
)

func cRadioPhyEnable() {
	OsiPhyEnableClock()
	if sigoPhyRefCount == 0 {
		if sigoPhyCalibrated {
			radioc.phy_wakeup_init()
			phyWakeupChip()
		} else {
			phyCalibrateChip(&sigoPhyCalData)
			sigoPhyCalibrated = true
		}
	}
	sigoPhyRefCount++
}

func cRadioPhyDisable() {
	if sigoPhyRefCount > 0 {
		sigoPhyRefCount--
		if sigoPhyRefCount == 0 {
			phyPowerDownChip()
		}
	}
	OsiPhyDisableClock()
}

func cPhyInitFlagReset() {
	sigoPhyRefCount = 0
	sigoPhyCalibrated = false
	phyResetChip()
}

// ---------------------------------------------------------------------------
// Shared Wi-Fi / BLE Coexistence Adapter (libcoexist.a)
// ---------------------------------------------------------------------------

func sigoCoexEnvIsChip() bool { return true }

//sigo:section .iram1
func sigoCoexSemphrTakeFromISR(semphr, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return OsiSemphrTakeFromISR(semphr)
}

//sigo:section .iram1
func sigoCoexSemphrGiveFromISR(semphr, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return OsiSemphrGiveFromISR(semphr)
}

func sigoCoexDebugMatrixInit(_, _ int32, _ bool) int32 {
	return radioc.ESP_ERR_NOT_SUPPORTED
}

func sigoCoexXtalFreqGet() int32 {
	return int32(sigoPhyRtcGetXtal())
}

var (
	sigoCoexAdapterFuncs radioc.coex_adapter_funcs_t
	sigoCoexPreInited    bool
)

func initCoexAdapterFuncs() {
	sigoCoexAdapterFuncs._version = radioc.COEX_ADAPTER_VERSION
	initCoexAdapterChip(&sigoCoexAdapterFuncs)
	sigoCoexAdapterFuncs._task_yield_from_isr = OsiTaskYieldFromISR
	sigoCoexAdapterFuncs._semphr_create = OsiSemphrCreate
	sigoCoexAdapterFuncs._semphr_delete = OsiSemphrDelete
	sigoCoexAdapterFuncs._semphr_take_from_isr = sigoCoexSemphrTakeFromISR
	sigoCoexAdapterFuncs._semphr_give_from_isr = sigoCoexSemphrGiveFromISR
	sigoCoexAdapterFuncs._semphr_take = OsiSemphrTake
	sigoCoexAdapterFuncs._semphr_give = OsiSemphrGive
	sigoCoexAdapterFuncs._is_in_isr = OsiIsInISR
	sigoCoexAdapterFuncs._malloc_internal = OsiMallocInternal
	sigoCoexAdapterFuncs._free = OsiFree
	sigoCoexAdapterFuncs._esp_timer_get_time = TimerGetTimeUs
	sigoCoexAdapterFuncs._env_is_chip = sigoCoexEnvIsChip
	sigoCoexAdapterFuncs._timer_disarm = OsiTimerDisarm
	sigoCoexAdapterFuncs._timer_done = OsiTimerDone
	sigoCoexAdapterFuncs._timer_setfn = OsiTimerSetfn
	sigoCoexAdapterFuncs._timer_arm_us = OsiTimerArmUs
	sigoCoexAdapterFuncs._debug_matrix_init = sigoCoexDebugMatrixInit
	sigoCoexAdapterFuncs._xtal_freq_get = sigoCoexXtalFreqGet
	magic := uint32(radioc.COEX_ADAPTER_MAGIC)
	sigoCoexAdapterFuncs._magic = int32(magic)
}

func cRadioCoexInit() int32 {
	if !sigoCoexPreInited {
		initCoexAdapterFuncs()
		if err := radioc.esp_coex_adapter_register(&sigoCoexAdapterFuncs); err != radioc.ESP_OK {
			return err
		}
		if err := radioc.coex_pre_init(); err != radioc.ESP_OK {
			return err
		}
		sigoCoexPreInited = true
	}
	return radioc.coex_init()
}

func cRadioCoexEnable() int32 {
	return radioc.coex_enable()
}

func cCoexResetOnPowerDown() {
	if sigoCoexPreInited {
		radioc.coex_disable()
		radioc.coex_deinit()
		sigoCoexPreInited = false
	}
}

// ---------------------------------------------------------------------------
// Opaque C Function Pointer Dispatch
// ---------------------------------------------------------------------------

//sigo:section .iram1
func cRadioCallISR(fn, arg unsafe.Pointer) {
	cgo.Func[func(unsafe.Pointer)](fn)(arg)
}

func cRadioCallTask(fn, arg unsafe.Pointer) {
	cgo.Func[func(unsafe.Pointer)](fn)(arg)
}

func cRadioCallTimer(fn, arg unsafe.Pointer) {
	cgo.Func[func(unsafe.Pointer)](fn)(arg)
}
