//go:build esp32c3

package wifi

/*
#cgo CFLAGS: -I${SRCDIR}/include -I${SRCDIR}/include/esp32c3
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32c3 -T${SRCDIR}/ld/esp32c3_rom.ld -lnet80211 -lpp -lphy -lcoexist -lcore -lwpa_supplicant -lregulatory -lespnow -lmesh -lsmartconfig -lwapi

#include <stdarg.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/time.h>
#include <unistd.h>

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

#include "sdkconfig.h"
#include "esp_wifi.h"
#include "esp_private/wifi.h"
#include "esp_private/wifi_os_adapter.h"
#include "esp_wpa.h"
#include "esp_phy_init.h"
#include "phy.h"
#include "esp_coexist_internal.h"
#include "esp_coexist_adapter.h"
#include "esp_event.h"

// ROM UART helper for optional blob debug logging.
extern int uart_tx_one_char(uint8_t c);

// Heap bounds from esp32c3.ld for _get_free_heap_size().
extern char __heap_end;

// Go-exported OS adapter & hardware callbacks.
extern uint32_t _sigo_phy_enter_critical(void);
extern void     _sigo_phy_exit_critical(uint32_t level);
extern uint32_t _sigo_phy_dport_reg_read(uint32_t reg);
extern uint32_t _sigo_phy_rtc_get_xtal(void);
extern void     _sigo_fill_random(void *dst, uint32_t len);
extern uint32_t _sigo_random_u32(void);
extern int64_t  _sigo_timer_get_time_us(void);

extern void     _sigo_osi_set_intr(int32_t cpu_no, uint32_t intr_source, uint32_t intr_num, int32_t intr_prio);
extern void     _sigo_osi_clear_intr(uint32_t intr_source, uint32_t intr_num);
extern void     _sigo_osi_set_isr(int32_t n, void *f, void *arg);
extern void     _sigo_osi_ints_on(uint32_t mask);
extern void     _sigo_osi_ints_off(uint32_t mask);
extern bool     _sigo_osi_is_from_isr(void);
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
extern int32_t  _sigo_osi_semphr_take_from_isr(void *semphr, void *hptw);
extern int32_t  _sigo_osi_semphr_give_from_isr(void *semphr, void *hptw);
extern void*    _sigo_osi_wifi_thread_semphr_get(void);

extern void*    _sigo_osi_mutex_create(void);
extern void*    _sigo_osi_recursive_mutex_create(void);
extern void     _sigo_osi_mutex_delete(void *mutex);
extern int32_t  _sigo_osi_mutex_lock(void *mutex);
extern int32_t  _sigo_osi_mutex_unlock(void *mutex);

extern void*    _sigo_osi_queue_create(uint32_t queue_len, uint32_t item_size);
extern void     _sigo_osi_queue_delete(void *queue);
extern int32_t  _sigo_osi_queue_send(void *queue, void *item, uint32_t block_time_tick);
extern int32_t  _sigo_osi_queue_send_from_isr(void *queue, void *item, void *hptw);
extern int32_t  _sigo_osi_queue_send_to_back(void *queue, void *item, uint32_t block_time_tick);
extern int32_t  _sigo_osi_queue_send_to_front(void *queue, void *item, uint32_t block_time_tick);
extern int32_t  _sigo_osi_queue_recv(void *queue, void *item, uint32_t block_time_tick);
extern uint32_t _sigo_osi_queue_msg_waiting(void *queue);
extern void*    _sigo_osi_wifi_create_queue(int queue_len, int item_size);
extern void     _sigo_osi_wifi_delete_queue(void *queue);

extern void*    _sigo_osi_event_group_create(void);
extern void     _sigo_osi_event_group_delete(void *eg);
extern uint32_t _sigo_osi_event_group_set_bits(void *eg, uint32_t bits);
extern uint32_t _sigo_osi_event_group_clear_bits(void *eg, uint32_t bits);
extern uint32_t _sigo_osi_event_group_wait_bits(void *eg, uint32_t bits_to_wait_for, int clear_on_exit, int wait_for_all_bits, uint32_t block_time_tick);

extern int32_t  _sigo_osi_task_create_pinned(void *task_func, const char *name, uint32_t stack_depth, void *param, uint32_t prio, void *task_handle, uint32_t core_id);
extern int32_t  _sigo_osi_task_create(void *task_func, const char *name, uint32_t stack_depth, void *param, uint32_t prio, void *task_handle);
extern void     _sigo_osi_task_delete(void *task_handle);
extern void     _sigo_osi_task_delay(uint32_t tick);
extern int32_t  _sigo_osi_task_ms_to_tick(uint32_t ms);
extern void*    _sigo_osi_task_get_current(void);
extern int32_t  _sigo_osi_task_get_max_prio(void);

extern void*    _sigo_osi_malloc(size_t size);
extern void*    _sigo_osi_calloc(size_t nmemb, size_t size);
extern void*    _sigo_osi_zalloc(size_t size);
extern void*    _sigo_osi_realloc(void *ptr, size_t size);
extern void     _sigo_osi_free(void *ptr);

extern void     _sigo_osi_timer_arm(void *timer, uint32_t tmout, bool repeat);
extern void     _sigo_osi_timer_disarm(void *timer);
extern void     _sigo_osi_timer_done(void *ptimer);
extern void     _sigo_osi_timer_setfn(void *ptimer, void *pfunction, void *parg);
extern void     _sigo_osi_timer_arm_us(void *ptimer, uint32_t us, bool repeat);

extern int      _sigo_osi_read_mac(uint8_t *mac, unsigned int type);
extern void     _sigo_osi_wifi_reset_mac(void);
extern void     _sigo_osi_wifi_clock_enable(void);
extern void     _sigo_osi_wifi_clock_disable(void);
extern uint32_t _sigo_osi_slowclk_cal_get(void);
extern uint32_t _sigo_osi_log_timestamp(void);
extern void     _sigo_osi_phy_enable_clock(void);
extern void     _sigo_osi_phy_disable_clock(void);
extern int32_t  _sigo_osi_event_post(const char *event_base, int32_t event_id, void *event_data, size_t event_data_size, uint32_t ticks_to_wait);

extern int32_t  _sigo_wifi_rx_sta(void *buffer, uint16_t len, void *eb);
extern int32_t  _sigo_wifi_rx_ap(void *buffer, uint16_t len, void *eb);
extern void     _sigo_wifi_tx_done(uint8_t ifidx, uint8_t *data, uint16_t *data_len, bool tx_status);

// ---------------------------------------------------------------------------
// Global symbols expected by Espressif Wi-Fi / PHY / Coex / Supplicant libs
// ---------------------------------------------------------------------------

ESP_EVENT_DEFINE_BASE(WIFI_EVENT);
ESP_EVENT_DEFINE_BASE(SC_EVENT);

// WPA3-SAE (bit 0) | Enterprise (bit 7), matching esp-radio defaults.
uint64_t g_wifi_feature_caps = (1ULL << 0) | (1ULL << 7);

static int sigo_wifi_debug_enabled = 0;

static void sigo_vprint(const char *fmt, va_list ap) {
    if (!sigo_wifi_debug_enabled || fmt == NULL) {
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
    for (int i = 0; i < n; i++) {
        if (buf[i] == '\n') {
            uart_tx_one_char('\r');
        }
        uart_tx_one_char((uint8_t)buf[i]);
    }
}

int coexist_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_vprint(fmt, ap); va_end(ap); return 0;
}
int net80211_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_vprint(fmt, ap); va_end(ap); return 0;
}
int phy_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_vprint(fmt, ap); va_end(ap); return 0;
}
int pp_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_vprint(fmt, ap); va_end(ap); return 0;
}
int rtc_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_vprint(fmt, ap); va_end(ap); return 0;
}
int mesh_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_vprint(fmt, ap); va_end(ap); return 0;
}
int sc_printf(const char *fmt, ...) {
    va_list ap; va_start(ap, fmt); sigo_vprint(fmt, ap); va_end(ap); return 0;
}

static void sigo_log_writev(unsigned int level, const char *tag, const char *fmt, va_list args) {
    (void)level; (void)tag;
    sigo_vprint(fmt, args);
}

static void sigo_log_write(unsigned int level, const char *tag, const char *fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    sigo_log_writev(level, tag, fmt, ap);
    va_end(ap);
}

// PHY low-level hooks required by libphy.a.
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

// Standard / ESP-IDF C runtime hooks called directly by libwpa_supplicant / libnet80211.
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

esp_err_t esp_wifi_connect(void) {
    return esp_wifi_connect_internal();
}

esp_err_t esp_wifi_disconnect(void) {
    return esp_wifi_disconnect_internal();
}

// Strong overrides disabling unused FTM & beacon-offset blob features (saves flash/RAM).
extern void pm_beacon_offset_funcs_empty_init(void);
void pm_beacon_offset_funcs_init(void) {
    pm_beacon_offset_funcs_empty_init();
}
esp_err_t ieee80211_ftm_attach(void) {
    return ESP_OK;
}
void ftm_initiator_cleanup(void) {}

// ---------------------------------------------------------------------------
// ESP32-C3 PHY Calibration & Initialization
// ---------------------------------------------------------------------------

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

static esp_phy_calibration_data_t sigo_phy_cal_data;
static uint32_t sigo_phy_dig_regs[21];
static int      sigo_phy_ref_count = 0;
static bool     sigo_phy_calibrated = false;
static bool     sigo_phy_has_dig_backup = false;

static void sigo_phy_enable(void) {
    _sigo_osi_phy_enable_clock();
    if (sigo_phy_ref_count == 0) {
        if (sigo_phy_calibrated) {
            phy_wakeup_init();
            if (sigo_phy_has_dig_backup) {
                phy_dig_reg_backup(false, sigo_phy_dig_regs);
                sigo_phy_has_dig_backup = false;
            }
        } else {
            phy_init_param_set(1);
            phy_bbpll_en_usb(true);
            memset(&sigo_phy_cal_data, 0, sizeof(sigo_phy_cal_data));
            register_chipv7_phy(&sigo_phy_init_data_default, &sigo_phy_cal_data, PHY_RF_CAL_FULL);
            sigo_phy_calibrated = true;
        }
    }
    sigo_phy_ref_count++;
    phy_wifi_enable_set(1);
}

static void sigo_phy_disable(void) {
    phy_wifi_enable_set(0);
    if (sigo_phy_ref_count > 0) {
        sigo_phy_ref_count--;
        if (sigo_phy_ref_count == 0) {
            phy_dig_reg_backup(true, sigo_phy_dig_regs);
            sigo_phy_has_dig_backup = true;
            phy_close_rf();
            phy_xpd_tsens();
        }
    }
    _sigo_osi_phy_disable_clock();
}

static inline void _sigo_phy_init_flag_reset(void) {
    sigo_phy_calibrated = false;
    sigo_phy_has_dig_backup = false;
    phy_init_flag();
}

// ---------------------------------------------------------------------------
// OS Adapter Helper Callbacks & Function Tables
// ---------------------------------------------------------------------------

static bool sigo_env_is_chip(void) { return true; }
static void sigo_noop_void(void) {}
static int  sigo_phy_update_country_info(const char *country) { (void)country; return 0; }

static uint32_t sigo_get_free_heap_size(void) {
    void *brk = sbrk(0);
    uintptr_t cur = (uintptr_t)brk;
    uintptr_t end = (uintptr_t)&__heap_end;
    if (end > cur) {
        return (uint32_t)(end - cur);
    }
    return 0;
}

static int sigo_get_random(uint8_t *buf, size_t len) {
    _sigo_fill_random(buf, (uint32_t)len);
    return 0;
}

static unsigned long sigo_random_ulong(void) {
    return (unsigned long)_sigo_random_u32();
}

static int sigo_get_time(void *t) {
    return gettimeofday((struct timeval *)t, NULL);
}

// NVS stubs (nvs_enable = 0 in wifi_init_config_t).
static int  sigo_nvs_set_i8(uint32_t h, const char *k, int8_t v)   { (void)h;(void)k;(void)v; return -1; }
static int  sigo_nvs_get_i8(uint32_t h, const char *k, int8_t *v)  { (void)h;(void)k;(void)v; return -1; }
static int  sigo_nvs_set_u8(uint32_t h, const char *k, uint8_t v)  { (void)h;(void)k;(void)v; return -1; }
static int  sigo_nvs_get_u8(uint32_t h, const char *k, uint8_t *v) { (void)h;(void)k;(void)v; return -1; }
static int  sigo_nvs_set_u16(uint32_t h, const char *k, uint16_t v)  { (void)h;(void)k;(void)v; return -1; }
static int  sigo_nvs_get_u16(uint32_t h, const char *k, uint16_t *v) { (void)h;(void)k;(void)v; return -1; }
static int  sigo_nvs_open(const char *n, unsigned int m, uint32_t *h) { (void)n;(void)m;(void)h; return -1; }
static void sigo_nvs_close(uint32_t h) { (void)h; }
static int  sigo_nvs_commit(uint32_t h) { (void)h; return 0; }
static int  sigo_nvs_set_blob(uint32_t h, const char *k, const void *v, size_t l) { (void)h;(void)k;(void)v;(void)l; return -1; }
static int  sigo_nvs_get_blob(uint32_t h, const char *k, void *v, size_t *l)      { (void)h;(void)k;(void)v;(void)l; return -1; }
static int  sigo_nvs_erase_key(uint32_t h, const char *k) { (void)h;(void)k; return -1; }

// Coexistence wrappers (libcoexist.a).
extern int      coex_init(void);
extern void     coex_deinit(void);
extern esp_err_t coex_pre_init(void);
extern esp_err_t coex_enable(void);
extern void     coex_disable(void);
extern uint32_t coex_status_get(uint8_t bitmap);
extern int      coex_wifi_request(uint32_t event, uint32_t latency, uint32_t duration);
extern int      coex_wifi_release(uint32_t event);
extern int      coex_wifi_channel_set(uint8_t primary, uint8_t secondary);
extern int      coex_schm_flexible_period_set(uint8_t period);
extern uint8_t  coex_schm_flexible_period_get(void);

static void sigo_coex_condition_set(uint32_t type, bool dissatisfy) { (void)type; (void)dissatisfy; }
static int sigo_coex_enable_wrap(void) { return (int)coex_enable(); }
static uint32_t sigo_coex_status_get_wrap(void) { return coex_status_get(1); }
static int sigo_coex_schm_register_cb_wrap(int type, int (*cb)(int)) {
    return coex_schm_register_callback((coex_schm_callback_type_t)type, (void *)cb);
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
    ._task_yield_from_isr  = _sigo_osi_task_yield_from_isr,
    ._semphr_create        = _sigo_osi_semphr_create,
    ._semphr_delete        = _sigo_osi_semphr_delete,
    ._semphr_take_from_isr = _sigo_osi_semphr_take_from_isr,
    ._semphr_give_from_isr = _sigo_osi_semphr_give_from_isr,
    ._semphr_take          = _sigo_osi_semphr_take,
    ._semphr_give          = _sigo_osi_semphr_give,
    ._is_in_isr            = _sigo_osi_is_in_isr,
    ._malloc_internal      = _sigo_osi_malloc,
    ._free                 = _sigo_osi_free,
    ._esp_timer_get_time   = _sigo_timer_get_time_us,
    ._env_is_chip          = sigo_env_is_chip,
    ._timer_disarm         = _sigo_osi_timer_disarm,
    ._timer_done           = _sigo_osi_timer_done,
    ._timer_setfn          = _sigo_osi_timer_setfn,
    ._timer_arm_us         = _sigo_osi_timer_arm_us,
    ._debug_matrix_init    = sigo_coex_debug_matrix_init,
    ._xtal_freq_get        = sigo_coex_xtal_freq_get,
    ._magic                = COEX_ADAPTER_MAGIC,
};

wifi_osi_funcs_t g_wifi_osi_funcs = {
    ._version                                 = ESP_WIFI_OS_ADAPTER_VERSION,
    ._env_is_chip                             = sigo_env_is_chip,
    ._set_intr                                = _sigo_osi_set_intr,
    ._clear_intr                              = _sigo_osi_clear_intr,
    ._set_isr                                 = _sigo_osi_set_isr,
    ._ints_on                                 = _sigo_osi_ints_on,
    ._ints_off                                = _sigo_osi_ints_off,
    ._is_from_isr                             = _sigo_osi_is_from_isr,
    ._spin_lock_create                        = _sigo_osi_spin_lock_create,
    ._spin_lock_delete                        = _sigo_osi_spin_lock_delete,
    ._wifi_int_disable                        = _sigo_osi_wifi_int_disable,
    ._wifi_int_restore                        = _sigo_osi_wifi_int_restore,
    ._task_yield_from_isr                     = _sigo_osi_task_yield_from_isr,
    ._semphr_create                           = _sigo_osi_semphr_create,
    ._semphr_delete                           = _sigo_osi_semphr_delete,
    ._semphr_take                             = _sigo_osi_semphr_take,
    ._semphr_give                             = _sigo_osi_semphr_give,
    ._wifi_thread_semphr_get                  = _sigo_osi_wifi_thread_semphr_get,
    ._mutex_create                            = _sigo_osi_mutex_create,
    ._recursive_mutex_create                  = _sigo_osi_recursive_mutex_create,
    ._mutex_delete                            = _sigo_osi_mutex_delete,
    ._mutex_lock                              = _sigo_osi_mutex_lock,
    ._mutex_unlock                            = _sigo_osi_mutex_unlock,
    ._queue_create                            = _sigo_osi_queue_create,
    ._queue_delete                            = _sigo_osi_queue_delete,
    ._queue_send                              = _sigo_osi_queue_send,
    ._queue_send_from_isr                     = _sigo_osi_queue_send_from_isr,
    ._queue_send_to_back                      = _sigo_osi_queue_send_to_back,
    ._queue_send_to_front                     = _sigo_osi_queue_send_to_front,
    ._queue_recv                              = _sigo_osi_queue_recv,
    ._queue_msg_waiting                       = _sigo_osi_queue_msg_waiting,
    ._event_group_create                      = _sigo_osi_event_group_create,
    ._event_group_delete                      = _sigo_osi_event_group_delete,
    ._event_group_set_bits                    = _sigo_osi_event_group_set_bits,
    ._event_group_clear_bits                  = _sigo_osi_event_group_clear_bits,
    ._event_group_wait_bits                   = _sigo_osi_event_group_wait_bits,
    ._task_create_pinned_to_core              = _sigo_osi_task_create_pinned,
    ._task_create                             = _sigo_osi_task_create,
    ._task_delete                             = _sigo_osi_task_delete,
    ._task_delay                              = _sigo_osi_task_delay,
    ._task_ms_to_tick                         = _sigo_osi_task_ms_to_tick,
    ._task_get_current_task                   = _sigo_osi_task_get_current,
    ._task_get_max_priority                   = _sigo_osi_task_get_max_prio,
    ._malloc                                  = _sigo_osi_malloc,
    ._free                                    = _sigo_osi_free,
    ._event_post                              = _sigo_osi_event_post,
    ._get_free_heap_size                      = sigo_get_free_heap_size,
    ._rand                                    = _sigo_random_u32,
    ._dport_access_stall_other_cpu_start_wrap = sigo_noop_void,
    ._dport_access_stall_other_cpu_end_wrap   = sigo_noop_void,
    ._wifi_pm_sleep_lock_acquire              = sigo_noop_void,
    ._wifi_pm_sleep_lock_release              = sigo_noop_void,
    ._phy_disable                             = sigo_phy_disable,
    ._phy_enable                              = sigo_phy_enable,
    ._phy_update_country_info                 = sigo_phy_update_country_info,
    ._read_mac                                = _sigo_osi_read_mac,
    ._timer_arm                               = _sigo_osi_timer_arm,
    ._timer_disarm                            = _sigo_osi_timer_disarm,
    ._timer_done                              = _sigo_osi_timer_done,
    ._timer_setfn                             = _sigo_osi_timer_setfn,
    ._timer_arm_us                            = _sigo_osi_timer_arm_us,
    ._wifi_reset_mac                          = _sigo_osi_wifi_reset_mac,
    ._wifi_clock_enable                       = _sigo_osi_wifi_clock_enable,
    ._wifi_clock_disable                      = _sigo_osi_wifi_clock_disable,
    ._wifi_rtc_enable_iso                     = sigo_noop_void,
    ._wifi_rtc_disable_iso                    = sigo_noop_void,
    ._esp_timer_get_time                      = _sigo_timer_get_time_us,
    ._nvs_set_i8                              = sigo_nvs_set_i8,
    ._nvs_get_i8                              = sigo_nvs_get_i8,
    ._nvs_set_u8                              = sigo_nvs_set_u8,
    ._nvs_get_u8                              = sigo_nvs_get_u8,
    ._nvs_set_u16                             = sigo_nvs_set_u16,
    ._nvs_get_u16                             = sigo_nvs_get_u16,
    ._nvs_open                                = sigo_nvs_open,
    ._nvs_close                               = sigo_nvs_close,
    ._nvs_commit                              = sigo_nvs_commit,
    ._nvs_set_blob                            = sigo_nvs_set_blob,
    ._nvs_get_blob                            = sigo_nvs_get_blob,
    ._nvs_erase_key                           = sigo_nvs_erase_key,
    ._get_random                              = sigo_get_random,
    ._get_time                                = sigo_get_time,
    ._random                                  = sigo_random_ulong,
    ._slowclk_cal_get                         = _sigo_osi_slowclk_cal_get,
    ._log_write                               = sigo_log_write,
    ._log_writev                              = sigo_log_writev,
    ._log_timestamp                           = _sigo_osi_log_timestamp,
    ._malloc_internal                         = _sigo_osi_malloc,
    ._realloc_internal                        = _sigo_osi_realloc,
    ._calloc_internal                         = _sigo_osi_calloc,
    ._zalloc_internal                         = _sigo_osi_zalloc,
    ._wifi_malloc                             = _sigo_osi_malloc,
    ._wifi_realloc                            = _sigo_osi_realloc,
    ._wifi_calloc                             = _sigo_osi_calloc,
    ._wifi_zalloc                             = _sigo_osi_zalloc,
    ._wifi_create_queue                       = _sigo_osi_wifi_create_queue,
    ._wifi_delete_queue                       = _sigo_osi_wifi_delete_queue,
    ._coex_init                               = coex_init,
    ._coex_deinit                             = coex_deinit,
    ._coex_enable                             = sigo_coex_enable_wrap,
    ._coex_disable                            = coex_disable,
    ._coex_status_get                         = sigo_coex_status_get_wrap,
    ._coex_condition_set                      = sigo_coex_condition_set,
    ._coex_wifi_request                       = coex_wifi_request,
    ._coex_wifi_release                       = coex_wifi_release,
    ._coex_wifi_channel_set                   = coex_wifi_channel_set,
    ._coex_event_duration_get                 = coex_event_duration_get,
    ._coex_pti_get                            = coex_pti_get,
    ._coex_schm_status_bit_clear              = coex_schm_status_bit_clear,
    ._coex_schm_status_bit_set                = coex_schm_status_bit_set,
    ._coex_schm_interval_set                  = coex_schm_interval_set,
    ._coex_schm_interval_get                  = coex_schm_interval_get,
    ._coex_schm_curr_period_get               = coex_schm_curr_period_get,
    ._coex_schm_curr_phase_get                = coex_schm_curr_phase_get,
    ._coex_schm_process_restart               = coex_schm_process_restart,
    ._coex_schm_register_cb                   = sigo_coex_schm_register_cb_wrap,
    ._coex_register_start_cb                  = coex_register_start_cb,
    ._coex_schm_flexible_period_set           = coex_schm_flexible_period_set,
    ._coex_schm_flexible_period_get           = coex_schm_flexible_period_get,
    ._coex_schm_get_phase_by_idx              = coex_schm_get_phase_by_idx,
    ._magic                                   = ESP_WIFI_OS_ADAPTER_MAGIC,
};

// ---------------------------------------------------------------------------
// C Helpers Callable from Go
// ---------------------------------------------------------------------------

static inline void __attribute__((section(".iram1"))) _sigo_call_isr(void *fn, void *arg) {
    ((void (*)(void *))fn)(arg);
}

static inline void _sigo_call_task(void *fn, void *arg) {
    ((void (*)(void *))fn)(arg);
}

static inline void _sigo_call_timer(void *fn, void *arg) {
    ((void (*)(void *))fn)(arg);
}

static wifi_init_config_t sigo_wifi_cfg;

static inline int32_t _sigo_wifi_init_all(int32_t static_rx, int32_t dynamic_rx, int32_t dynamic_tx, int32_t rx_ba_win, int32_t debug) {
    sigo_wifi_debug_enabled = (int)debug;
    if (debug) {
        esp_wifi_internal_set_log_level(WIFI_LOG_INFO);
    }

    esp_err_t err = esp_coex_adapter_register(&sigo_coex_adapter_funcs);
    if (err != ESP_OK) return (int32_t)err;
    err = coex_pre_init();
    if (err != ESP_OK) return (int32_t)err;
    err = coex_init();
    if (err != ESP_OK) return (int32_t)err;

    memset(&sigo_wifi_cfg, 0, sizeof(sigo_wifi_cfg));
    sigo_wifi_cfg.osi_funcs              = &g_wifi_osi_funcs;
    sigo_wifi_cfg.wpa_crypto_funcs       = g_wifi_default_wpa_crypto_funcs;
    sigo_wifi_cfg.static_rx_buf_num      = static_rx;
    sigo_wifi_cfg.dynamic_rx_buf_num     = dynamic_rx;
    sigo_wifi_cfg.tx_buf_type            = CONFIG_ESP_WIFI_TX_BUFFER_TYPE;
    sigo_wifi_cfg.static_tx_buf_num      = 0;
    sigo_wifi_cfg.dynamic_tx_buf_num     = dynamic_tx;
    sigo_wifi_cfg.rx_mgmt_buf_type       = CONFIG_ESP_WIFI_DYNAMIC_RX_MGMT_BUF;
    sigo_wifi_cfg.rx_mgmt_buf_num        = CONFIG_ESP_WIFI_RX_MGMT_BUF_NUM_DEF;
    sigo_wifi_cfg.cache_tx_buf_num       = WIFI_CACHE_TX_BUFFER_NUM;
    sigo_wifi_cfg.csi_enable             = 0;
    sigo_wifi_cfg.ampdu_rx_enable        = 1;
    sigo_wifi_cfg.ampdu_tx_enable        = 1;
    sigo_wifi_cfg.amsdu_tx_enable        = 0;
    sigo_wifi_cfg.nvs_enable             = 0;
    sigo_wifi_cfg.nano_enable            = 0;
    sigo_wifi_cfg.rx_ba_win              = rx_ba_win;
    sigo_wifi_cfg.wifi_task_core_id      = 0;
    sigo_wifi_cfg.beacon_max_len         = WIFI_SOFTAP_BEACON_MAX_LEN;
    sigo_wifi_cfg.mgmt_sbuf_num          = WIFI_MGMT_SBUF_NUM;
    sigo_wifi_cfg.feature_caps           = g_wifi_feature_caps;
    sigo_wifi_cfg.sta_disconnected_pm    = false;
    sigo_wifi_cfg.espnow_max_encrypt_num = CONFIG_ESP_WIFI_ESPNOW_MAX_ENCRYPT_NUM;
    sigo_wifi_cfg.tx_hetb_queue_num      = 3;
    sigo_wifi_cfg.dump_hesigb_enable     = false;
    sigo_wifi_cfg.privacy_enhancements   = false;
    sigo_wifi_cfg.rmac_auto_reset_int    = 0;
    sigo_wifi_cfg.magic                  = WIFI_INIT_CONFIG_MAGIC;

    err = esp_wifi_init_internal(&sigo_wifi_cfg);
    if (err != ESP_OK) return (int32_t)err;

    err = esp_wifi_set_mode(WIFI_MODE_NULL);
    if (err != ESP_OK) return (int32_t)err;

    err = esp_supplicant_init();
    if (err != ESP_OK) return (int32_t)err;

    err = esp_wifi_set_tx_done_cb(_sigo_wifi_tx_done);
    if (err != ESP_OK) return (int32_t)err;

    err = esp_wifi_internal_reg_rxcb(WIFI_IF_STA, (wifi_rxcb_t)_sigo_wifi_rx_sta);
    if (err != ESP_OK) return (int32_t)err;

    err = esp_wifi_internal_reg_rxcb(WIFI_IF_AP, (wifi_rxcb_t)_sigo_wifi_rx_ap);
    if (err != ESP_OK) return (int32_t)err;

    return 0;
}

static inline int32_t _sigo_wifi_deinit_all(void) {
    esp_wifi_stop();
    esp_wifi_deinit_internal();
    esp_supplicant_deinit();
    coex_disable();
    coex_deinit();
    return 0;
}

static inline int32_t _sigo_wifi_set_mode(int32_t mode) {
    return (int32_t)esp_wifi_set_mode((wifi_mode_t)mode);
}

static inline int32_t _sigo_wifi_get_mode(int32_t *mode_out) {
    wifi_mode_t m = WIFI_MODE_NULL;
    esp_err_t err = esp_wifi_get_mode(&m);
    if (mode_out != NULL) *mode_out = (int32_t)m;
    return (int32_t)err;
}

static inline int32_t _sigo_wifi_start(void) {
    return (int32_t)esp_wifi_start();
}

static inline int32_t _sigo_wifi_stop(void) {
    return (int32_t)esp_wifi_stop();
}

static inline int32_t _sigo_wifi_set_country(const char *cc, bool ieee80211d) {
    return (int32_t)esp_wifi_set_country_code(cc, ieee80211d);
}

static inline int32_t _sigo_wifi_set_ps(int32_t ps_mode) {
    return (int32_t)esp_wifi_set_ps((wifi_ps_type_t)ps_mode);
}

static inline int32_t _sigo_wifi_set_max_tx_power(int8_t power) {
    return (int32_t)esp_wifi_set_max_tx_power(power);
}

static inline int32_t _sigo_wifi_get_max_tx_power(int8_t *power) {
    return (int32_t)esp_wifi_get_max_tx_power(power);
}

static inline int32_t _sigo_wifi_sta_get_rssi(int32_t *rssi_out) {
    int r = 0;
    esp_err_t err = esp_wifi_sta_get_rssi(&r);
    if (rssi_out != NULL) *rssi_out = (int32_t)r;
    return (int32_t)err;
}

static inline int32_t _sigo_wifi_apply_scan_defaults(void) {
    wifi_scan_default_params_t params;
    memset(&params, 0, sizeof(params));
    params.scan_time.passive = 120;
    return (int32_t)esp_wifi_set_scan_parameters(&params);
}

static inline int32_t _sigo_wifi_scan_start(uint8_t *ssid, uint8_t *bssid, uint8_t channel, bool show_hidden, bool passive, uint32_t min_ms, uint32_t max_ms) {
    wifi_scan_config_t cfg;
    memset(&cfg, 0, sizeof(cfg));
    cfg.ssid        = ssid;
    cfg.bssid       = bssid;
    cfg.channel     = channel;
    cfg.show_hidden = show_hidden;
    if (passive) {
        cfg.scan_type = WIFI_SCAN_TYPE_PASSIVE;
        cfg.scan_time.passive = max_ms;
    } else {
        cfg.scan_type = WIFI_SCAN_TYPE_ACTIVE;
        cfg.scan_time.active.min = min_ms;
        cfg.scan_time.active.max = max_ms;
    }
    return (int32_t)esp_wifi_scan_start(&cfg, false);
}

static inline int32_t _sigo_wifi_scan_stop(void) {
    return (int32_t)esp_wifi_scan_stop();
}

static inline int32_t _sigo_wifi_scan_get_num(uint16_t *num_out) {
    return (int32_t)esp_wifi_scan_get_ap_num(num_out);
}

static inline int32_t _sigo_wifi_scan_pop_record(uint8_t *ssid_out33, uint8_t *bssid_out6, uint8_t *chan_out, uint8_t *sec_chan_out, int8_t *rssi_out, uint32_t *auth_out, uint8_t *cc_out2) {
    wifi_ap_record_t rec;
    memset(&rec, 0, sizeof(rec));
    esp_err_t err = esp_wifi_scan_get_ap_record(&rec);
    if (err != ESP_OK) return (int32_t)err;
    memcpy(ssid_out33, rec.ssid, 33);
    memcpy(bssid_out6, rec.bssid, 6);
    *chan_out     = rec.primary;
    *sec_chan_out = (uint8_t)rec.second;
    *rssi_out     = rec.rssi;
    *auth_out     = (uint32_t)rec.authmode;
    cc_out2[0]    = (uint8_t)rec.country.cc[0];
    cc_out2[1]    = (uint8_t)rec.country.cc[1];
    return 0;
}

static inline void _sigo_wifi_scan_clear(void) {
    esp_wifi_clear_ap_list();
}

static inline int32_t _sigo_wifi_set_sta_config(const uint8_t *ssid, uint32_t ssid_len, const uint8_t *pass, uint32_t pass_len, const uint8_t *bssid, bool bssid_set, uint8_t channel, uint32_t authmode, uint16_t listen_interval, uint8_t retry_cnt) {
    wifi_config_t cfg;
    memset(&cfg, 0, sizeof(cfg));
    if (ssid != NULL && ssid_len > 0) {
        if (ssid_len > 32) ssid_len = 32;
        memcpy(cfg.sta.ssid, ssid, ssid_len);
    }
    if (pass != NULL && pass_len > 0) {
        if (pass_len > 64) pass_len = 64;
        memcpy(cfg.sta.password, pass, pass_len);
    }
    cfg.sta.scan_method            = WIFI_ALL_CHANNEL_SCAN;
    cfg.sta.bssid_set              = bssid_set;
    if (bssid_set && bssid != NULL) {
        memcpy(cfg.sta.bssid, bssid, 6);
    }
    cfg.sta.channel                = channel;
    cfg.sta.listen_interval        = listen_interval;
    cfg.sta.sort_method            = WIFI_CONNECT_AP_BY_SIGNAL;
    cfg.sta.threshold.rssi         = -99;
    cfg.sta.threshold.authmode     = (wifi_auth_mode_t)authmode;
    cfg.sta.pmf_cfg.capable        = true;
    cfg.sta.pmf_cfg.required       = false;
    cfg.sta.sae_pwe_h2e            = WPA3_SAE_PWE_BOTH;
    cfg.sta.failure_retry_cnt      = retry_cnt;

    esp_err_t err = esp_wifi_set_config(WIFI_IF_STA, &cfg);
    if (err != ESP_OK) return (int32_t)err;

    wifi_protocols_t protos = {
        .ghz_2g = WIFI_PROTOCOL_11B | WIFI_PROTOCOL_11G | WIFI_PROTOCOL_11N,
        .ghz_5g = 0,
    };
    esp_wifi_set_protocols(WIFI_IF_STA, &protos);
    return 0;
}

static inline int32_t _sigo_wifi_connect_now(void) {
    return (int32_t)esp_wifi_connect_internal();
}

static inline int32_t _sigo_wifi_disconnect_now(void) {
    return (int32_t)esp_wifi_disconnect_internal();
}

static inline int32_t _sigo_wifi_set_ap_config(const uint8_t *ssid, uint32_t ssid_len, const uint8_t *pass, uint32_t pass_len, uint8_t channel, uint32_t authmode, bool hidden, uint8_t max_conn, uint16_t beacon_interval, uint8_t dtim_period) {
    wifi_config_t cfg;
    memset(&cfg, 0, sizeof(cfg));
    if (ssid != NULL && ssid_len > 0) {
        if (ssid_len > 32) ssid_len = 32;
        memcpy(cfg.ap.ssid, ssid, ssid_len);
        cfg.ap.ssid_len = (uint8_t)ssid_len;
    }
    if (pass != NULL && pass_len > 0) {
        if (pass_len > 64) pass_len = 64;
        memcpy(cfg.ap.password, pass, pass_len);
    }
    cfg.ap.channel          = channel;
    cfg.ap.authmode         = (wifi_auth_mode_t)authmode;
    cfg.ap.ssid_hidden      = hidden ? 1 : 0;
    cfg.ap.max_connection   = max_conn;
    cfg.ap.beacon_interval  = beacon_interval;
    cfg.ap.pairwise_cipher  = WIFI_CIPHER_TYPE_CCMP;
    cfg.ap.ftm_responder    = false;
    cfg.ap.pmf_cfg.capable  = true;
    cfg.ap.pmf_cfg.required = false;
    cfg.ap.csa_count        = 3;
    cfg.ap.dtim_period      = dtim_period;

    esp_err_t err = esp_wifi_set_config(WIFI_IF_AP, &cfg);
    if (err != ESP_OK) return (int32_t)err;

    wifi_protocols_t protos = {
        .ghz_2g = WIFI_PROTOCOL_11B | WIFI_PROTOCOL_11G | WIFI_PROTOCOL_11N,
        .ghz_5g = 0,
    };
    esp_wifi_set_protocols(WIFI_IF_AP, &protos);
    return 0;
}

static inline int32_t _sigo_wifi_tx(int32_t ifx, void *buf, uint16_t len) {
    return (int32_t)esp_wifi_internal_tx((wifi_interface_t)ifx, buf, len);
}

static inline void _sigo_wifi_free_rx_buf(void *eb) {
    if (eb != NULL) {
        esp_wifi_internal_free_rx_buffer(eb);
    }
}

static inline void _sigo_unpack_sta_connected(void *data, uint8_t *ssid32, uint8_t *ssid_len, uint8_t *bssid6, uint8_t *channel, uint32_t *authmode, uint16_t *aid) {
    wifi_event_sta_connected_t *ev = (wifi_event_sta_connected_t *)data;
    memcpy(ssid32, ev->ssid, 32);
    *ssid_len = ev->ssid_len;
    memcpy(bssid6, ev->bssid, 6);
    *channel  = ev->channel;
    *authmode = (uint32_t)ev->authmode;
    *aid      = ev->aid;
}

static inline void _sigo_unpack_sta_disconnected(void *data, uint8_t *ssid32, uint8_t *ssid_len, uint8_t *bssid6, uint8_t *reason, int8_t *rssi) {
    wifi_event_sta_disconnected_t *ev = (wifi_event_sta_disconnected_t *)data;
    memcpy(ssid32, ev->ssid, 32);
    *ssid_len = ev->ssid_len;
    memcpy(bssid6, ev->bssid, 6);
    *reason   = ev->reason;
    *rssi     = ev->rssi;
}

static inline void _sigo_unpack_ap_staconnected(void *data, uint8_t *mac6, uint8_t *aid) {
    wifi_event_ap_staconnected_t *ev = (wifi_event_ap_staconnected_t *)data;
    memcpy(mac6, ev->mac, 6);
    *aid = ev->aid;
}

static inline void _sigo_unpack_ap_stadisconnected(void *data, uint8_t *mac6, uint8_t *aid, uint16_t *reason) {
    wifi_event_ap_stadisconnected_t *ev = (wifi_event_ap_stadisconnected_t *)data;
    memcpy(mac6, ev->mac, 6);
    *aid    = ev->aid;
    *reason = ev->reason;
}
*/
import "C"

import "unsafe"

func cPhyInitFlagReset() {
	C._sigo_phy_init_flag_reset()
}

//sigo:section .iram1
func cCallISR(fn, arg unsafe.Pointer) {
	C._sigo_call_isr(fn, arg)
}

func cCallTask(fn, arg unsafe.Pointer) {
	C._sigo_call_task(fn, arg)
}

func cCallTimer(fn, arg unsafe.Pointer) {
	C._sigo_call_timer(fn, arg)
}

func cWifiInitAll(staticRx, dynamicRx, dynamicTx, rxBaWin, debug int32) int32 {
	return int32(C._sigo_wifi_init_all(C.int32_t(staticRx), C.int32_t(dynamicRx), C.int32_t(dynamicTx), C.int32_t(rxBaWin), C.int32_t(debug)))
}

func cWifiDeinitAll() int32 {
	return int32(C._sigo_wifi_deinit_all())
}

func cWifiSetMode(mode int32) int32 {
	return int32(C._sigo_wifi_set_mode(C.int32_t(mode)))
}

func cWifiGetMode() (int32, int32) {
	var m int32
	rc := int32(C._sigo_wifi_get_mode(&m))
	return m, rc
}

func cWifiStart() int32 {
	return int32(C._sigo_wifi_start())
}

func cWifiStop() int32 {
	return int32(C._sigo_wifi_stop())
}

func cWifiSetCountry(cc *[4]byte, ieee80211d bool) int32 {
	return int32(C._sigo_wifi_set_country(unsafe.Pointer(&cc[0]), C.bool(ieee80211d)))
}

func cWifiSetPS(ps int32) int32 {
	return int32(C._sigo_wifi_set_ps(C.int32_t(ps)))
}

func cWifiSetMaxTxPower(power int8) int32 {
	return int32(C._sigo_wifi_set_max_tx_power(C.int8_t(power)))
}

func cWifiGetMaxTxPower() (int8, int32) {
	var p int8
	rc := int32(C._sigo_wifi_get_max_tx_power(&p))
	return p, rc
}

func cWifiStaGetRSSI() (int, int32) {
	var r int32
	rc := int32(C._sigo_wifi_sta_get_rssi(&r))
	return int(r), rc
}

func cWifiApplyScanDefaults() int32 {
	return int32(C._sigo_wifi_apply_scan_defaults())
}

func cWifiScanStart(ssid, bssid *uint8, channel uint8, showHidden, passive bool, minMs, maxMs uint32) int32 {
	return int32(C._sigo_wifi_scan_start(ssid, bssid, C.uint8_t(channel), C.bool(showHidden), C.bool(passive), C.uint32_t(minMs), C.uint32_t(maxMs)))
}

func cWifiScanStop() int32 {
	return int32(C._sigo_wifi_scan_stop())
}

func cWifiScanGetNum() (uint16, int32) {
	var n uint16
	rc := int32(C._sigo_wifi_scan_get_num(&n))
	return n, rc
}

func cWifiScanPopRecord() (ssid [33]byte, bssid [6]byte, channel, secChan uint8, rssi int8, auth uint32, cc [2]byte, rc int32) {
	rc = int32(C._sigo_wifi_scan_pop_record(
		&ssid[0],
		&bssid[0],
		&channel,
		&secChan,
		&rssi,
		&auth,
		&cc[0],
	))
	return ssid, bssid, channel, secChan, rssi, auth, cc, rc
}

func cWifiScanClear() {
	C._sigo_wifi_scan_clear()
}

func cWifiSetStaConfig(ssid []byte, pass []byte, bssid *[6]byte, channel uint8, authmode uint32, listenInterval uint16, retryCnt uint8) int32 {
	var ssidPtr, passPtr, bssidPtr *uint8
	if len(ssid) > 0 {
		ssidPtr = &ssid[0]
	}
	if len(pass) > 0 {
		passPtr = &pass[0]
	}
	bssidSet := false
	if bssid != nil {
		bssidSet = true
		bssidPtr = &bssid[0]
	}
	return int32(C._sigo_wifi_set_sta_config(ssidPtr, C.uint32_t(len(ssid)), passPtr, C.uint32_t(len(pass)), bssidPtr, C.bool(bssidSet), C.uint8_t(channel), C.uint32_t(authmode), C.uint16_t(listenInterval), C.uint8_t(retryCnt)))
}

func cWifiConnectNow() int32 {
	return int32(C._sigo_wifi_connect_now())
}

func cWifiDisconnectNow() int32 {
	return int32(C._sigo_wifi_disconnect_now())
}

func cWifiSetApConfig(ssid []byte, pass []byte, channel uint8, authmode uint32, hidden bool, maxConn uint8, beaconInterval uint16, dtimPeriod uint8) int32 {
	var ssidPtr, passPtr *uint8
	if len(ssid) > 0 {
		ssidPtr = &ssid[0]
	}
	if len(pass) > 0 {
		passPtr = &pass[0]
	}
	return int32(C._sigo_wifi_set_ap_config(ssidPtr, C.uint32_t(len(ssid)), passPtr, C.uint32_t(len(pass)), C.uint8_t(channel), C.uint32_t(authmode), C.bool(hidden), C.uint8_t(maxConn), C.uint16_t(beaconInterval), C.uint8_t(dtimPeriod)))
}

func cWifiTx(ifx int32, buf unsafe.Pointer, n uint16) int32 {
	return int32(C._sigo_wifi_tx(C.int32_t(ifx), buf, C.uint16_t(n)))
}

func cWifiFreeRxBuf(eb unsafe.Pointer) {
	C._sigo_wifi_free_rx_buf(eb)
}

func cUnpackStaConnected(data unsafe.Pointer) (ssid string, bssid [6]byte, channel uint8, auth AuthMode, aid uint16) {
	var rawSSID [32]byte
	var slen uint8
	var au uint32
	C._sigo_unpack_sta_connected(data, &rawSSID[0], &slen, &bssid[0], &channel, &au, &aid)
	n := int(slen)
	if n > 32 {
		n = 32
	}
	return string(rawSSID[:n]), bssid, channel, AuthMode(au), aid
}

func cUnpackStaDisconnected(data unsafe.Pointer) (ssid string, bssid [6]byte, reason uint8, rssi int8) {
	var rawSSID [32]byte
	var slen uint8
	C._sigo_unpack_sta_disconnected(data, &rawSSID[0], &slen, &bssid[0], &reason, &rssi)
	n := int(slen)
	if n > 32 {
		n = 32
	}
	return string(rawSSID[:n]), bssid, reason, rssi
}

func cUnpackApStaConnected(data unsafe.Pointer) (mac [6]byte, aid uint8) {
	C._sigo_unpack_ap_staconnected(data, &mac[0], &aid)
	return mac, aid
}

func cUnpackApStaDisconnected(data unsafe.Pointer) (mac [6]byte, aid uint8, reason uint16) {
	C._sigo_unpack_ap_stadisconnected(data, &mac[0], &aid, &reason)
	return mac, aid, reason
}
