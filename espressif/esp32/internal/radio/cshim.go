//go:build esp32 || esp32c3 || esp32s2 || esp32s3

package radio

// The include paths, libraries and ROM symbols of each chip are in
// cgo_<chip>.go.

/*
#include <stdarg.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/time.h>
#include <unistd.h>

#ifndef SIGO_ESP32_CGO_TYPES_DEFINED
#define SIGO_ESP32_CGO_TYPES_DEFINED
typedef int      _lock_t;
typedef uint32_t TickType_t;
typedef uint32_t UBaseType_t;
typedef int32_t  BaseType_t;
typedef void*    QueueHandle_t;
typedef void*    esp_netif_t;
typedef void*    esp_netif_inherent_config_t;

struct ets_timer {
    void     *next;
    uint32_t  expire;
    uint32_t  period;
    void    (*func)(void *priv);
    void     *priv;
};
#endif

#include "sdkconfig.h"
#include "soc/soc_caps.h"
#include "esp_err.h"
#include "esp_phy_init.h"
#include "phy.h"
#include "esp_coexist_internal.h"
#include "esp_coexist_adapter.h"
#include "esp_event_base.h"


// Go-exported OS adapter & hardware callbacks.
extern char     __heap_end;
extern char     __internal_heap_start[];
extern char     __internal_heap_end[];
extern void     __real_free(void *ptr);
extern void     _sigo_internal_free(void *ptr);

extern uint32_t _sigo_phy_enter_critical(void);
extern void     _sigo_phy_exit_critical(uint32_t level);
extern bool     _sigo_interrupts_disabled(void);
extern uint32_t _sigo_phy_dport_reg_read(uint32_t reg);
extern uint32_t _sigo_phy_rtc_get_xtal(void);
extern uint8_t  _sigo_phy_chip_rev_major(void);
extern void     _sigo_fill_random(void *dst, uint32_t len);
extern uint32_t _sigo_random_u32(void);
extern int64_t  _sigo_timer_get_time_us(void);
extern void     _sigo_radio_write(const char *buf, int32_t len);

extern int      _sigo_osi_is_in_isr(void);
extern void*    _sigo_osi_spin_lock_create(void);
extern void     _sigo_osi_spin_lock_delete(void *lock);
extern uint32_t _sigo_osi_wifi_int_disable(void *wifi_int_mux);
extern void     _sigo_osi_wifi_int_restore(void *wifi_int_mux, uint32_t tmp);
extern void     _sigo_osi_task_yield_from_isr(void);

extern void*    _sigo_osi_semphr_create(uint32_t max, uint32_t init);
extern void     _sigo_osi_semphr_delete(void *semphr);
extern int32_t  _sigo_osi_semphr_take(void *semphr, uint32_t block_time_tick);
extern int32_t  _sigo_osi_semphr_give(void *semphr);
extern int32_t  _sigo_osi_semphr_take_from_isr(void *semphr);
extern int32_t  _sigo_osi_semphr_give_from_isr(void *semphr);

extern void     _sigo_osi_task_delay(uint32_t tick);

extern void*    _sigo_osi_malloc(size_t size);
extern void*    _sigo_osi_malloc_internal(size_t size);
extern void     _sigo_osi_free(void *ptr);

// Route direct C free() calls from vendor blobs (e.g. libpp's hal_crypto.o) to
// the internal-DRAM arena when ptr belongs to [__internal_heap_start, __internal_heap_end).
void __attribute__((section(".iram1"))) __wrap_free(void *ptr) {
    uintptr_t p = (uintptr_t)ptr;
    if (p >= (uintptr_t)__internal_heap_start && p < (uintptr_t)__internal_heap_end) {
        _sigo_internal_free(ptr);
        return;
    }
    __real_free(ptr);
}

static inline uint32_t _sigo_radio_sbrk_free_bytes(void) {
    void *brk = sbrk(0);
    uintptr_t cur = (uintptr_t)brk;
    uintptr_t end = (uintptr_t)&__heap_end;
    if (end > cur) {
        return (uint32_t)(end - cur);
    }
    return 0;
}

extern void     _sigo_osi_timer_disarm(void *timer);
extern void     _sigo_osi_timer_done(void *ptimer);
extern void     _sigo_osi_timer_setfn(void *ptimer, void *pfunction, void *parg);
extern void     _sigo_osi_timer_arm_us(void *ptimer, uint32_t us, bool repeat);

extern void     _sigo_osi_phy_enable_clock(void);
extern void     _sigo_osi_phy_disable_clock(void);
extern int32_t  _sigo_osi_event_post(const char *event_base, int32_t event_id, void *event_data, size_t event_data_size, uint32_t ticks_to_wait);

// ---------------------------------------------------------------------------
// Shared Debug & Logging Symbols (libphy.a, libcoexist.a, Wi-Fi & BT libs)
// ---------------------------------------------------------------------------

static int sigo_radio_debug_enabled = 0;

void _sigo_radio_set_debug(int32_t enabled) {
    sigo_radio_debug_enabled = (int)enabled;
}

void sigo_shared_vprint(const char *fmt, va_list ap) {
    if (!sigo_radio_debug_enabled || fmt == NULL || _sigo_interrupts_disabled()) {
        return;
    }
    char buf[192];
    int n = vsnprintf(buf, sizeof(buf), fmt, ap);
    if (n <= 0) {
        return;
    }
    if (n >= (int)sizeof(buf)) {
        n = (int)sizeof(buf) - 1;
    }
    _sigo_radio_write(buf, (int32_t)n);
}

int coexist_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_shared_vprint(fmt, ap); va_end(ap); return 0;
}
int phy_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_shared_vprint(fmt, ap); va_end(ap); return 0;
}
int rtc_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_shared_vprint(fmt, ap); va_end(ap); return 0;
}

// ---------------------------------------------------------------------------
// PHY Low-Level Hooks & Shared Refcounted PHY Calibration (libphy.a)
// ---------------------------------------------------------------------------

uint32_t __attribute__((section(".iram1"))) phy_enter_critical(void) {
    return _sigo_phy_enter_critical();
}

void __attribute__((section(".iram1"))) phy_exit_critical(uint32_t level) {
    _sigo_phy_exit_critical(level);
}

uint32_t __attribute__((section(".iram1"))) esp_dport_access_reg_read(uint32_t reg) {
    return _sigo_phy_dport_reg_read(reg);
}

uint32_t __attribute__((section(".iram1"))) rtc_get_xtal(void) {
    return _sigo_phy_rtc_get_xtal();
}

void esp_fill_random(void *buf, size_t len) {
    _sigo_fill_random(buf, (uint32_t)len);
}

uint32_t esp_random(void) {
    return _sigo_random_u32();
}

int64_t esp_timer_get_time(void) {
    return _sigo_timer_get_time_us();
}

esp_err_t esp_event_post(esp_event_base_t event_base, int32_t event_id, const void *event_data, size_t event_data_size, TickType_t ticks_to_wait) {
    return _sigo_osi_event_post(event_base, event_id, (void *)event_data, event_data_size, ticks_to_wait);
}

void vTaskDelay(TickType_t ticks) {
    _sigo_osi_task_delay(ticks);
}

int usleep(useconds_t us) {
    uint32_t ms = (uint32_t)((us + 999) / 1000);
    if (ms == 0) ms = 1;
    _sigo_osi_task_delay(ms);
    return 0;
}

unsigned int sleep(unsigned int seconds) {
    _sigo_osi_task_delay((uint32_t)seconds * 1000U);
    return 0;
}

int gettimeofday(struct timeval *tv, void *tz) {
    (void)tz;
    if (tv != NULL) {
        int64_t us = _sigo_timer_get_time_us();
        tv->tv_sec  = (time_t)(us / 1000000LL);
        tv->tv_usec = (suseconds_t)(us % 1000000LL);
    }
    return 0;
}

#if CONFIG_IDF_TARGET_ESP32
static const esp_phy_init_data_t sigo_phy_init_data_default = { {
    0x03, 0x03, 0x05, 0x09, 0x06, 0x05, 0x03, 0x06,
    0x05, 0x04, 0x06, 0x04, 0x05, 0x00, 0x00, 0x00,
    0x00, 0x05, 0x09, 0x06, 0x05, 0x03, 0x06, 0x05,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0xfc, 0xfc, 0xfe, 0xf0, 0xf0, 0xf0, 0xe0, 0xe0,
    0xe0, 0x18, 0x18, 0x18, 80,   72,   66,   60,
    56,   52,   0,    1,    1,    2,    2,    3,
    4,    5,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0
} };
#elif CONFIG_IDF_TARGET_ESP32S2
static const esp_phy_init_data_t sigo_phy_init_data_default = { {
    0x80, 0x00, 0x4e, 0x4e, 0x48, 0x48, 0x48, 0x48,
    0x48, 0x48, 0x44, 0x44, 0x48, 0x48, 0x44, 0x42,
    0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf1
} };
#else
extern void phy_bbpll_en_usb(bool en);
extern void phy_init_flag(void);

static const esp_phy_init_data_t sigo_phy_init_data_default = { {
    0x00, 0x00, 0x50, 0x50, 0x50, 0x4c, 0x4c, 0x48,
    0x4c, 0x48, 0x48, 0x44, 0x4a, 0x46, 0x46, 0x42,
    0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
    0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x74,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00
} };
#endif

static esp_phy_calibration_data_t sigo_phy_cal_data;
#if !CONFIG_IDF_TARGET_ESP32S2
static uint32_t sigo_phy_dig_regs[21];
static bool     sigo_phy_has_dig_backup = false;
#endif
static int      sigo_phy_ref_count = 0;
static bool     sigo_phy_calibrated = false;

void sigo_shared_phy_enable(void) {
    _sigo_osi_phy_enable_clock();
    if (sigo_phy_ref_count == 0) {
        if (sigo_phy_calibrated) {
            phy_wakeup_init();
#if !CONFIG_IDF_TARGET_ESP32S2
            if (sigo_phy_has_dig_backup) {
                phy_dig_reg_backup(false, sigo_phy_dig_regs);
                sigo_phy_has_dig_backup = false;
            }
#endif
        } else {
#if CONFIG_IDF_TARGET_ESP32S2
            phy_eco_version_sel(_sigo_phy_chip_rev_major());
            memset(&sigo_phy_cal_data, 0, sizeof(sigo_phy_cal_data));
            uint32_t lvl = _sigo_phy_enter_critical();
            register_chipv7_phy(&sigo_phy_init_data_default, &sigo_phy_cal_data, PHY_RF_CAL_FULL);
            _sigo_phy_exit_critical(lvl);
#elif CONFIG_IDF_TARGET_ESP32
            phy_init_param_set(1);
            memset(&sigo_phy_cal_data, 0, sizeof(sigo_phy_cal_data));
            uint32_t lvl = _sigo_phy_enter_critical();
            register_chipv7_phy(&sigo_phy_init_data_default, &sigo_phy_cal_data, PHY_RF_CAL_FULL);
            _sigo_phy_exit_critical(lvl);
#else
            phy_init_param_set(1);
            phy_bbpll_en_usb(true);
            memset(&sigo_phy_cal_data, 0, sizeof(sigo_phy_cal_data));
            register_chipv7_phy(&sigo_phy_init_data_default, &sigo_phy_cal_data, PHY_RF_CAL_FULL);
#endif
            sigo_phy_calibrated = true;
        }
    }
    sigo_phy_ref_count++;
}

void sigo_shared_phy_disable(void) {
    if (sigo_phy_ref_count > 0) {
        sigo_phy_ref_count--;
        if (sigo_phy_ref_count == 0) {
#if !CONFIG_IDF_TARGET_ESP32S2
            phy_dig_reg_backup(true, sigo_phy_dig_regs);
            sigo_phy_has_dig_backup = true;
#endif
            phy_close_rf();
#if !CONFIG_IDF_TARGET_ESP32
            phy_xpd_tsens();
#endif
        }
    }
    _sigo_osi_phy_disable_clock();
}

void _sigo_radio_phy_init_flag_reset(void) {
    sigo_phy_ref_count = 0;
    sigo_phy_calibrated = false;
#if !CONFIG_IDF_TARGET_ESP32S2
    sigo_phy_has_dig_backup = false;
#if !CONFIG_IDF_TARGET_ESP32
    phy_init_flag();
#endif
#endif
}

// ---------------------------------------------------------------------------
// Shared Wi-Fi / BLE Coexistence Adapter (libcoexist.a)
// ---------------------------------------------------------------------------

extern int       coex_init(void);
extern void      coex_deinit(void);
extern esp_err_t coex_pre_init(void);
extern esp_err_t coex_enable(void);
extern void      coex_disable(void);

static bool sigo_coex_env_is_chip(void) { return true; }

static int32_t __attribute__((section(".iram1"))) sigo_coex_semphr_take_from_isr(void *semphr, void *hptw) {
    if (hptw != NULL) {
        *(int32_t *)hptw = 0;
    }
    return _sigo_osi_semphr_take_from_isr(semphr);
}

static int32_t __attribute__((section(".iram1"))) sigo_coex_semphr_give_from_isr(void *semphr, void *hptw) {
    if (hptw != NULL) {
        *(int32_t *)hptw = 0;
    }
    return _sigo_osi_semphr_give_from_isr(semphr);
}

static int sigo_coex_debug_matrix_init(int evt, int sig, bool rev) {
    (void)evt; (void)sig; (void)rev;
    return ESP_ERR_NOT_SUPPORTED;
}

static int sigo_coex_xtal_freq_get(void) {
    return (int)_sigo_phy_rtc_get_xtal();
}

static coex_adapter_funcs_t sigo_coex_adapter_funcs = {
    ._version              = COEX_ADAPTER_VERSION,
#if CONFIG_IDF_TARGET_ESP32
    ._spin_lock_create     = _sigo_osi_spin_lock_create,
    ._spin_lock_delete     = _sigo_osi_spin_lock_delete,
    ._int_disable          = _sigo_osi_wifi_int_disable,
    ._int_enable           = _sigo_osi_wifi_int_restore,
#endif
    ._task_yield_from_isr  = _sigo_osi_task_yield_from_isr,
    ._semphr_create        = _sigo_osi_semphr_create,
    ._semphr_delete        = _sigo_osi_semphr_delete,
    ._semphr_take_from_isr = sigo_coex_semphr_take_from_isr,
    ._semphr_give_from_isr = sigo_coex_semphr_give_from_isr,
    ._semphr_take          = _sigo_osi_semphr_take,
    ._semphr_give          = _sigo_osi_semphr_give,
    ._is_in_isr            = _sigo_osi_is_in_isr,
    ._malloc_internal      = _sigo_osi_malloc_internal,
    ._free                 = _sigo_osi_free,
    ._esp_timer_get_time   = _sigo_timer_get_time_us,
    ._env_is_chip          = sigo_coex_env_is_chip,
    ._timer_disarm         = _sigo_osi_timer_disarm,
    ._timer_done           = _sigo_osi_timer_done,
    ._timer_setfn          = _sigo_osi_timer_setfn,
    ._timer_arm_us         = _sigo_osi_timer_arm_us,
    ._debug_matrix_init    = sigo_coex_debug_matrix_init,
    ._xtal_freq_get        = sigo_coex_xtal_freq_get,
    ._magic                = COEX_ADAPTER_MAGIC,
};

static bool sigo_coex_pre_inited = false;

int32_t sigo_shared_coex_init(void) {
    if (!sigo_coex_pre_inited) {
        esp_err_t err = esp_coex_adapter_register(&sigo_coex_adapter_funcs);
        if (err != ESP_OK) return (int32_t)err;
        err = coex_pre_init();
        if (err != ESP_OK) return (int32_t)err;
        sigo_coex_pre_inited = true;
    }
    return (int32_t)coex_init();
}

int32_t _sigo_radio_coex_enable(void) {
    return (int32_t)coex_enable();
}

void _sigo_radio_coex_reset_on_power_down(void) {
    if (sigo_coex_pre_inited) {
        coex_disable();
        coex_deinit();
        sigo_coex_pre_inited = false;
    }
}

// ---------------------------------------------------------------------------
// Function Pointer Invocation Helpers
// ---------------------------------------------------------------------------

static inline void _sigo_radio_phy_enable(void) {
    sigo_shared_phy_enable();
}

static inline void _sigo_radio_phy_disable(void) {
    sigo_shared_phy_disable();
}

static inline int32_t _sigo_radio_coex_init(void) {
    return sigo_shared_coex_init();
}

static inline void __attribute__((section(".iram1"))) _sigo_radio_call_isr(void *fn, void *arg) {
    ((void (*)(void *))fn)(arg);
}

static inline void _sigo_radio_call_task(void *fn, void *arg) {
    ((void (*)(void *))fn)(arg);
}

static inline void _sigo_radio_call_timer(void *fn, void *arg) {
    ((void (*)(void *))fn)(arg);
}
*/
import "C"

import "unsafe"

func cRadioSetDebug(enabled int32) {
	C._sigo_radio_set_debug(C.int32_t(enabled))
}

func cRadioPhyEnable() {
	C._sigo_radio_phy_enable()
}

func cRadioPhyDisable() {
	C._sigo_radio_phy_disable()
}

func cPhyInitFlagReset() {
	C._sigo_radio_phy_init_flag_reset()
}

func cRadioCoexInit() int32 {
	return int32(C._sigo_radio_coex_init())
}

func cRadioCoexEnable() int32 {
	return int32(C._sigo_radio_coex_enable())
}

func cCoexResetOnPowerDown() {
	C._sigo_radio_coex_reset_on_power_down()
}

//sigo:section .iram1
func cRadioCallISR(fn, arg unsafe.Pointer) {
	C._sigo_radio_call_isr(fn, arg)
}

func cRadioCallTask(fn, arg unsafe.Pointer) {
	C._sigo_radio_call_task(fn, arg)
}

func cRadioCallTimer(fn, arg unsafe.Pointer) {
	C._sigo_radio_call_timer(fn, arg)
}

//sigo:section .iram1
func cRadioSbrkFreeBytes() uint32 {
	return uint32(C._sigo_radio_sbrk_free_bytes())
}
