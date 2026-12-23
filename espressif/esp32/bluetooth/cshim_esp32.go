//go:build esp32

package bluetooth

// The include paths and libraries for ESP32 are in cgo_esp32.go.

/*
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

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
#include "esp_bt.h"
#include "phy.h"
#include "esp_coexist_internal.h"

// Shared radio C helpers exported by internal/radio.
extern void    sigo_shared_phy_enable(void);
extern void    sigo_shared_phy_disable(void);
extern int32_t sigo_shared_coex_init(void);

// Shared OS adapter & hardware callbacks exported by internal/radio.
extern uint32_t _sigo_phy_enter_critical(void);
extern void     _sigo_phy_exit_critical(uint32_t level);
extern uint32_t _sigo_random_u32(void);

extern int      _sigo_osi_is_in_isr(void);
extern void     _sigo_osi_task_yield(void);
extern void     _sigo_osi_task_yield_from_isr(void);

extern void*    _sigo_osi_semphr_create(uint32_t max, uint32_t init);
extern void     _sigo_osi_semphr_delete(void *semphr);
extern int32_t  _sigo_osi_semphr_take(void *semphr, uint32_t block_time_tick);
extern int32_t  _sigo_osi_semphr_give(void *semphr);
extern int32_t  _sigo_osi_semphr_take_from_isr(void *semphr);
extern int32_t  _sigo_osi_semphr_give_from_isr(void *semphr);

extern void*    _sigo_osi_mutex_create(void);
extern void     _sigo_osi_mutex_delete(void *mutex);
extern int32_t  _sigo_osi_mutex_lock(void *mutex);
extern int32_t  _sigo_osi_mutex_unlock(void *mutex);

extern void*    _sigo_osi_queue_create(uint32_t queue_len, uint32_t item_size);
extern void     _sigo_osi_queue_delete(void *queue);
extern int32_t  _sigo_osi_queue_send(void *queue, void *item, uint32_t block_time_tick);
extern int32_t  _sigo_osi_queue_send_from_isr(void *queue, void *item);
extern int32_t  _sigo_osi_queue_recv(void *queue, void *item, uint32_t block_time_tick);
extern int32_t  _sigo_osi_queue_recv_from_isr(void *queue, void *item);

extern int32_t  _sigo_osi_task_create_pinned(void *task_func, const char *name, uint32_t stack_depth, void *param, uint32_t prio, void *task_handle, uint32_t core_id);
extern void     _sigo_osi_task_delete(void *task_handle);

extern void*    _sigo_osi_malloc(size_t size);
extern void*    _sigo_osi_malloc_internal(size_t size);
extern void     _sigo_osi_free(void *ptr);
extern int      _sigo_osi_read_mac(uint8_t *mac, unsigned int type);

// Bluetooth-specific Go callbacks.
extern void     _sigo_bt_set_isr(int32_t intr_no, void *fn, void *arg);
extern int32_t  _sigo_bt_cause_sw_intr(int32_t core_id, int32_t intr_no);
extern void     _sigo_bt_vhci_send_avail(void);
extern int32_t  _sigo_bt_vhci_recv(uint8_t *data, uint16_t len);

// ---------------------------------------------------------------------------
// ESP32 BTDM Controller ABI (libbtdm_app.a + ESP32 mask ROM)
// ---------------------------------------------------------------------------

typedef void (*sigo_xt_handler)(void *arg);

typedef struct {
    void    (*notify_host_send_available)(void);
    int32_t (*notify_host_recv)(uint8_t *data, uint16_t len);
} sigo_bt_vhci_host_cb_t;

// Matches ESP-IDF components/bt/controller/esp32/bt.c struct osi_funcs_t
// (OSI_VERSION = 0x00010005, OSI_MAGIC_VALUE = 0xFADEBEAD).
typedef struct {
    uint32_t _version;
    sigo_xt_handler (*_set_isr)(int n, sigo_xt_handler f, void *arg);
    void     (*_ints_on)(unsigned int mask);
    void     (*_interrupt_disable)(void);
    void     (*_interrupt_restore)(void);
    void     (*_task_yield)(void);
    void     (*_task_yield_from_isr)(void);
    void*    (*_semphr_create)(uint32_t max, uint32_t init);
    void     (*_semphr_delete)(void *semphr);
    int32_t  (*_semphr_take_from_isr)(void *semphr, void *hptw);
    int32_t  (*_semphr_give_from_isr)(void *semphr, void *hptw);
    int32_t  (*_semphr_take)(void *semphr, uint32_t block_time_ms);
    int32_t  (*_semphr_give)(void *semphr);
    void*    (*_mutex_create)(void);
    void     (*_mutex_delete)(void *mutex);
    int32_t  (*_mutex_lock)(void *mutex);
    int32_t  (*_mutex_unlock)(void *mutex);
    void*    (*_queue_create)(uint32_t queue_len, uint32_t item_size);
    void     (*_queue_delete)(void *queue);
    int32_t  (*_queue_send)(void *queue, void *item, uint32_t block_time_ms);
    int32_t  (*_queue_send_from_isr)(void *queue, void *item, void *hptw);
    int32_t  (*_queue_recv)(void *queue, void *item, uint32_t block_time_ms);
    int32_t  (*_queue_recv_from_isr)(void *queue, void *item, void *hptw);
    int32_t  (*_task_create)(void *task_func, const char *name, uint32_t stack_depth, void *param, uint32_t prio, void *task_handle, uint32_t core_id);
    void     (*_task_delete)(void *task_handle);
    bool     (*_is_in_isr)(void);
    int      (*_cause_sw_intr_to_core)(int core_id, int intr_no);
    void*    (*_malloc)(size_t size);
    void*    (*_malloc_internal)(size_t size);
    void     (*_free)(void *p);
    int32_t  (*_read_efuse_mac)(uint8_t mac[6]);
    void     (*_srand)(unsigned int seed);
    int      (*_rand)(void);
    uint32_t (*_btdm_lpcycles_2_us)(uint32_t cycles, uint32_t error_corr);
    uint32_t (*_btdm_us_2_lpcycles)(uint32_t us);
    bool     (*_btdm_sleep_check_duration)(uint32_t *slot_cnt);
    void     (*_btdm_sleep_enter_phase1)(uint32_t lpcycles);
    void     (*_btdm_sleep_enter_phase2)(void);
    void     (*_btdm_sleep_exit_phase1)(void);
    void     (*_btdm_sleep_exit_phase2)(void);
    void     (*_btdm_sleep_exit_phase3)(void);
    bool     (*_coex_bt_wakeup_request)(void);
    void     (*_coex_bt_wakeup_request_end)(void);
    int      (*_coex_bt_request)(uint32_t event, uint32_t latency, uint32_t duration);
    int      (*_coex_bt_release)(uint32_t event);
    int      (*_coex_register_bt_cb)(coex_func_cb_t cb);
    uint32_t (*_coex_bb_reset_lock)(void);
    void     (*_coex_bb_reset_unlock)(uint32_t restore);
    int      (*_coex_schm_register_btdm_callback)(void *callback);
    void     (*_coex_schm_status_bit_clear)(uint32_t type, uint32_t status);
    void     (*_coex_schm_status_bit_set)(uint32_t type, uint32_t status);
    uint32_t (*_coex_schm_interval_get)(void);
    uint8_t  (*_coex_schm_curr_period_get)(void);
    void*    (*_coex_schm_curr_phase_get)(void);
    int      (*_coex_wifi_channel_get)(uint8_t *primary, uint8_t *secondary);
    int      (*_coex_register_wifi_channel_change_callback)(void *cb);
    sigo_xt_handler (*_set_isr_l3)(int n, sigo_xt_handler f, void *arg);
    void     (*_interrupt_l3_disable)(void);
    void     (*_interrupt_l3_restore)(void);
    void*    (*_customer_queue_create)(uint32_t queue_len, uint32_t item_size);
    int      (*_coex_version_get)(unsigned int *major, unsigned int *minor, unsigned int *patch);
    void     (*_patch_apply)(void);
    uint32_t _magic;
} sigo_btdm_osi_funcs_t;

extern uint32_t    _data_start_btdm_rom;
extern int32_t     btdm_osi_funcs_register(const sigo_btdm_osi_funcs_t *osi_funcs);
extern int32_t     btdm_controller_init(uint32_t config_mask, esp_bt_controller_config_t *config_opts);
extern int32_t     btdm_controller_enable(esp_bt_mode_t mode);
extern void        btdm_controller_disable(void);
extern void        btdm_controller_deinit(void);
extern void        btdm_controller_set_sleep_mode(uint8_t mode);
extern bool        btdm_lpclk_select_src(uint32_t sel);
extern bool        btdm_lpclk_set_div(uint32_t div);
extern void        coex_update_lpclk_interval(void);
extern void        sdk_config_set_bt_pll_track_enable(bool enable);
extern void        btdm_rf_bb_init_phase2(void);

extern void        config_btdm_funcs_reset(void);
extern void        config_ble_funcs_reset(void);

extern bool        API_vhci_host_check_send_available(void);
extern void        API_vhci_host_send_packet(const uint8_t *data, uint16_t len);
extern int32_t     API_vhci_host_register_callback(const sigo_bt_vhci_host_cb_t *cb);

// ---------------------------------------------------------------------------
// ESP32 BTDM OS Adapter Callbacks
// ---------------------------------------------------------------------------

// 40 MHz main XTAL / 80 (div = 40*2 - 1 = 79) = 500 kHz LP clock (2 us/cycle).
#define SIGO_BT_LP_CYCLE_US_FRAC 19U
static const uint32_t sigo_bt_lpcycle_us = (2U << SIGO_BT_LP_CYCLE_US_FRAC);

#define SIGO_BT_CRIT_MAX 8U
static uint32_t sigo_bt_crit_depth = 0;
static uint32_t sigo_bt_crit_state[SIGO_BT_CRIT_MAX];

static void __attribute__((section(".iram1"))) sigo_bt_int_disable(void) {
    uint32_t st = _sigo_phy_enter_critical();
    uint32_t d = sigo_bt_crit_depth < SIGO_BT_CRIT_MAX ? sigo_bt_crit_depth : SIGO_BT_CRIT_MAX - 1U;
    if (sigo_bt_crit_depth < SIGO_BT_CRIT_MAX) {
        sigo_bt_crit_state[d] = st;
    }
    sigo_bt_crit_depth++;
}

static void __attribute__((section(".iram1"))) sigo_bt_int_restore(void) {
    if (sigo_bt_crit_depth > 0) {
        sigo_bt_crit_depth--;
        uint32_t d = sigo_bt_crit_depth < SIGO_BT_CRIT_MAX ? sigo_bt_crit_depth : SIGO_BT_CRIT_MAX - 1U;
        _sigo_phy_exit_critical(sigo_bt_crit_state[d]);
    }
}

static sigo_xt_handler sigo_bt_set_isr(int n, sigo_xt_handler f, void *arg) {
    _sigo_bt_set_isr((int32_t)n, (void *)f, arg);
    return NULL;
}

static void sigo_bt_ints_on(unsigned int mask) {
    (void)mask;
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_semphr_take_from_isr(void *semphr, void *hptw) {
    if (hptw != NULL) {
        *(int32_t *)hptw = 0;
    }
    return _sigo_osi_semphr_take_from_isr(semphr);
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_semphr_give_from_isr(void *semphr, void *hptw) {
    if (hptw != NULL) {
        *(int32_t *)hptw = 0;
    }
    return _sigo_osi_semphr_give_from_isr(semphr);
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_queue_send_from_isr(void *queue, void *item, void *hptw) {
    if (hptw != NULL) {
        *(int32_t *)hptw = 0;
    }
    return _sigo_osi_queue_send_from_isr(queue, item);
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_queue_recv_from_isr(void *queue, void *item, void *hptw) {
    if (hptw != NULL) {
        *(int32_t *)hptw = 0;
    }
    return _sigo_osi_queue_recv_from_isr(queue, item);
}

static bool __attribute__((section(".iram1"))) sigo_bt_is_in_isr(void) {
    return _sigo_osi_is_in_isr() != 0;
}

static int __attribute__((section(".iram1"))) sigo_bt_cause_sw_intr(int core_id, int intr_no) {
    return (int)_sigo_bt_cause_sw_intr((int32_t)core_id, (int32_t)intr_no);
}

static int32_t sigo_bt_read_efuse_mac(uint8_t mac[6]) {
    return _sigo_osi_read_mac(mac, 2);
}

static void sigo_bt_srand(unsigned int seed) {
    (void)seed;
}

static int __attribute__((section(".iram1"))) sigo_bt_rand(void) {
    return (int)_sigo_random_u32();
}

static uint32_t __attribute__((section(".iram1"))) sigo_bt_lpcycles_2_us(uint32_t cycles, uint32_t error_corr) {
    (void)error_corr;
    uint64_t us = (uint64_t)cycles * (uint64_t)sigo_bt_lpcycle_us;
    return (uint32_t)((us + (1ULL << (SIGO_BT_LP_CYCLE_US_FRAC - 1U))) >> SIGO_BT_LP_CYCLE_US_FRAC);
}

static uint32_t __attribute__((section(".iram1"))) sigo_bt_us_2_lpcycles(uint32_t us) {
    return (uint32_t)(((uint64_t)us << SIGO_BT_LP_CYCLE_US_FRAC) / (uint64_t)sigo_bt_lpcycle_us);
}

static bool __attribute__((section(".iram1"))) sigo_bt_sleep_check_duration(uint32_t *slot_cnt) {
    (void)slot_cnt;
    return false;
}

static void sigo_bt_sleep_enter_phase1(uint32_t lpcycles) { (void)lpcycles; }
static void sigo_bt_noop_void(void) {}
static bool sigo_bt_coex_wakeup_req(void) { return false; }

static int sigo_bt_coex_reg_btdm_cb(void *callback) {
    return coex_schm_register_callback(COEX_SCHM_CALLBACK_TYPE_BT, callback);
}

static int sigo_bt_coex_reg_wifi_ch_cb(void *cb) {
    return coex_register_wifi_channel_change_callback((coex_wifi_channel_change_cb_t)cb);
}

static int sigo_bt_coex_version_get(unsigned int *major, unsigned int *minor, unsigned int *patch) {
    coex_version_t ver;
    memset(&ver, 0, sizeof(ver));
    esp_err_t rc = coex_version_get_value(&ver);
    if (major != NULL) *major = ver.major;
    if (minor != NULL) *minor = ver.minor;
    if (patch != NULL) *patch = ver.patch;
    return (int)rc;
}

static void sigo_bt_patch_apply(void) {
    config_btdm_funcs_reset();
    config_ble_funcs_reset();
}

static const sigo_btdm_osi_funcs_t sigo_btdm_osi_funcs = {
    ._version                                   = 0x00010005U,
    ._set_isr                                   = sigo_bt_set_isr,
    ._ints_on                                   = sigo_bt_ints_on,
    ._interrupt_disable                         = sigo_bt_int_disable,
    ._interrupt_restore                         = sigo_bt_int_restore,
    ._task_yield                                = _sigo_osi_task_yield,
    ._task_yield_from_isr                       = _sigo_osi_task_yield_from_isr,
    ._semphr_create                             = _sigo_osi_semphr_create,
    ._semphr_delete                             = _sigo_osi_semphr_delete,
    ._semphr_take_from_isr                      = sigo_bt_semphr_take_from_isr,
    ._semphr_give_from_isr                      = sigo_bt_semphr_give_from_isr,
    ._semphr_take                               = _sigo_osi_semphr_take,
    ._semphr_give                               = _sigo_osi_semphr_give,
    ._mutex_create                              = _sigo_osi_mutex_create,
    ._mutex_delete                              = _sigo_osi_mutex_delete,
    ._mutex_lock                                = _sigo_osi_mutex_lock,
    ._mutex_unlock                              = _sigo_osi_mutex_unlock,
    ._queue_create                              = _sigo_osi_queue_create,
    ._queue_delete                              = _sigo_osi_queue_delete,
    ._queue_send                                = _sigo_osi_queue_send,
    ._queue_send_from_isr                       = sigo_bt_queue_send_from_isr,
    ._queue_recv                                = _sigo_osi_queue_recv,
    ._queue_recv_from_isr                       = sigo_bt_queue_recv_from_isr,
    ._task_create                               = _sigo_osi_task_create_pinned,
    ._task_delete                               = _sigo_osi_task_delete,
    ._is_in_isr                                 = sigo_bt_is_in_isr,
    ._cause_sw_intr_to_core                     = sigo_bt_cause_sw_intr,
    ._malloc                                    = _sigo_osi_malloc,
    ._malloc_internal                           = _sigo_osi_malloc_internal,
    ._free                                      = _sigo_osi_free,
    ._read_efuse_mac                            = sigo_bt_read_efuse_mac,
    ._srand                                     = sigo_bt_srand,
    ._rand                                      = sigo_bt_rand,
    ._btdm_lpcycles_2_us                        = sigo_bt_lpcycles_2_us,
    ._btdm_us_2_lpcycles                        = sigo_bt_us_2_lpcycles,
    ._btdm_sleep_check_duration                 = sigo_bt_sleep_check_duration,
    ._btdm_sleep_enter_phase1                   = sigo_bt_sleep_enter_phase1,
    ._btdm_sleep_enter_phase2                   = sigo_bt_noop_void,
    ._btdm_sleep_exit_phase1                    = sigo_bt_noop_void,
    ._btdm_sleep_exit_phase2                    = sigo_bt_noop_void,
    ._btdm_sleep_exit_phase3                    = sigo_bt_noop_void,
    ._coex_bt_wakeup_request                    = sigo_bt_coex_wakeup_req,
    ._coex_bt_wakeup_request_end                = sigo_bt_noop_void,
    ._coex_bt_request                           = coex_bt_request,
    ._coex_bt_release                           = coex_bt_release,
    ._coex_register_bt_cb                       = coex_register_bt_cb,
    ._coex_bb_reset_lock                        = coex_bb_reset_lock,
    ._coex_bb_reset_unlock                      = coex_bb_reset_unlock,
    ._coex_schm_register_btdm_callback          = sigo_bt_coex_reg_btdm_cb,
    ._coex_schm_status_bit_clear                = coex_schm_status_bit_clear,
    ._coex_schm_status_bit_set                  = coex_schm_status_bit_set,
    ._coex_schm_interval_get                    = coex_schm_interval_get,
    ._coex_schm_curr_period_get                 = coex_schm_curr_period_get,
    ._coex_schm_curr_phase_get                  = coex_schm_curr_phase_get,
    ._coex_wifi_channel_get                     = coex_wifi_channel_get,
    ._coex_register_wifi_channel_change_callback = sigo_bt_coex_reg_wifi_ch_cb,
    ._set_isr_l3                                = sigo_bt_set_isr,
    ._interrupt_l3_disable                      = sigo_bt_int_disable,
    ._interrupt_l3_restore                      = sigo_bt_int_restore,
    ._customer_queue_create                     = NULL,
    ._coex_version_get                          = sigo_bt_coex_version_get,
    ._patch_apply                               = sigo_bt_patch_apply,
    ._magic                                     = 0xFADEBEADU,
};

static const sigo_bt_vhci_host_cb_t sigo_bt_vhci_cb = {
    .notify_host_send_available = _sigo_bt_vhci_send_avail,
    .notify_host_recv           = _sigo_bt_vhci_recv,
};

// ---------------------------------------------------------------------------
// ESP32 BTDM Memory Init, Controller Bring-Up & VHCI Wrappers
// ---------------------------------------------------------------------------

static void sigo_btdm_mem_init(void) {
    // Copy BTDM ROM initialized .data section into reserved SRAM2.
    memcpy((void *)SOC_MEM_BT_DATA_START,
           (const void *)(uintptr_t)_data_start_btdm_rom,
           SOC_MEM_BT_DATA_END - SOC_MEM_BT_DATA_START);
    // Clear BLE + BTDM0/1 exchange memory, BTDM .bss, and misc BTDM regions.
    // We run ESP_BT_MODE_BLE only; 0x3FFB_2730..0x3FFB_8000 (unused BR/EDR EM)
    // holds BOOTSTACK on ESP32 and must not be zeroed.
    memset((void *)SOC_MEM_BT_EM_START, 0, SOC_MEM_BT_EM_BTDM1_END - SOC_MEM_BT_EM_START);
    memset((void *)SOC_MEM_BT_BSS_START, 0, SOC_MEM_BT_BSS_END - SOC_MEM_BT_BSS_START);
    memset((void *)SOC_MEM_BT_MISC_START, 0, SOC_MEM_BT_MISC_END - SOC_MEM_BT_MISC_START);
}

static esp_bt_controller_config_t sigo_bt_cfg;

static inline int32_t _sigo_bt_init_all(uint8_t max_conn, uint8_t tx_pwr_idx, uint8_t tx_ant, uint8_t rx_ant, uint16_t dup_list_sz, uint16_t dup_refresh_s, uint8_t cca_thresh) {
    (void)tx_pwr_idx;
    (void)tx_ant;
    (void)rx_ant;
    (void)cca_thresh;

    // 1. Initialize BTDM ROM .data and zero BTDM .bss/EM regions in SRAM2.
    sigo_btdm_mem_init();

    // 2. Register ESP32 BTDM OS adapter table.
    int32_t rc = btdm_osi_funcs_register(&sigo_btdm_osi_funcs);
    if (rc != 0) {
        return rc;
    }

    // 3. Initialize shared Wi-Fi/BLE coexistence and program BTDM LP clock
    //    (40 MHz main XTAL / 80 = 500 kHz, matching ESP-IDF esp32/bt.c).
    rc = sigo_shared_coex_init();
    if (rc != 0) {
        return rc;
    }
    btdm_lpclk_select_src(0);
    btdm_lpclk_set_div(79);
    coex_update_lpclk_interval();
    btdm_controller_set_sleep_mode(0);

    // 4. Populate ESP32 BLE controller configuration (static lifetime).
    if (max_conn < 1) {
        max_conn = 1;
    } else if (max_conn > BTDM_CONTROLLER_BLE_MAX_CONN_LIMIT) {
        max_conn = BTDM_CONTROLLER_BLE_MAX_CONN_LIMIT;
    }
    memset(&sigo_bt_cfg, 0, sizeof(sigo_bt_cfg));
    sigo_bt_cfg.controller_task_stack_size = 8192;
    sigo_bt_cfg.controller_task_prio       = 23;
    sigo_bt_cfg.hci_uart_no                = BT_HCI_UART_NO_DEFAULT;
    sigo_bt_cfg.hci_uart_baudrate          = BT_HCI_UART_BAUDRATE_DEFAULT;
    sigo_bt_cfg.scan_duplicate_mode        = SCAN_DUPLICATE_MODE_NORMAL_ADV_ONLY;
    sigo_bt_cfg.scan_duplicate_type        = 0;
    sigo_bt_cfg.normal_adv_size            = dup_list_sz;
    sigo_bt_cfg.mesh_adv_size              = 0;
    sigo_bt_cfg.send_adv_reserved_size     = SCAN_SEND_ADV_RESERVED_SIZE;
    sigo_bt_cfg.controller_debug_flag      = 0;
    sigo_bt_cfg.mode                       = ESP_BT_MODE_BLE;
    sigo_bt_cfg.ble_max_conn               = max_conn;
    sigo_bt_cfg.bt_max_acl_conn            = 0;
    sigo_bt_cfg.bt_sco_datapath            = 0;
    sigo_bt_cfg.auto_latency               = false;
    sigo_bt_cfg.bt_legacy_auth_vs_evt      = false;
    sigo_bt_cfg.bt_max_sync_conn           = 0;
    sigo_bt_cfg.ble_sca                    = ESP_BLE_SCA_250PPM;
    sigo_bt_cfg.pcm_role                   = 0;
    sigo_bt_cfg.pcm_polar                  = 0;
    sigo_bt_cfg.pcm_fsyncshp               = 0;
    sigo_bt_cfg.hli                        = false;
    sigo_bt_cfg.enc_key_sz_min             = 7;
    sigo_bt_cfg.dup_list_refresh_period    = dup_refresh_s;
    sigo_bt_cfg.ble_scan_backoff           = false;
    sigo_bt_cfg.ble_llcp_disc_flag         = 0;
    sigo_bt_cfg.ble_aa_check               = false;
    sigo_bt_cfg.ble_chan_ass_en            = 1;
    sigo_bt_cfg.ble_ping_en                = 1;
    sigo_bt_cfg.magic                      = ESP_BT_CONTROLLER_CONFIG_MAGIC_VAL;

    // 5. Initialize BTDM controller (VHCI + BLE-only config mask), enable
    //    coexistence & RF PHY, run phase-2 RF/BB init, and enable BLE.
    const uint32_t cfg_mask = (1U << 3) | (1U << 4);
    rc = btdm_controller_init(cfg_mask, &sigo_bt_cfg);
    if (rc != 0) {
        return rc;
    }

    coex_enable();
    sigo_shared_phy_enable();
    sdk_config_set_bt_pll_track_enable(true);
    btdm_rf_bb_init_phase2();
    coex_bt_high_prio();
    rc = btdm_controller_enable(ESP_BT_MODE_BLE);
    if (rc != 0) {
        btdm_controller_deinit();
        sigo_shared_phy_disable();
        return rc;
    }

    rc = API_vhci_host_register_callback(&sigo_bt_vhci_cb);
    if (rc != 0) {
        btdm_controller_disable();
        btdm_controller_deinit();
        sigo_shared_phy_disable();
        return rc;
    }

    return 0;
}

static inline void _sigo_bt_deinit_all(void) {
    btdm_controller_disable();
    btdm_controller_deinit();
    sigo_shared_phy_disable();
}

static inline bool _sigo_bt_vhci_can_send(void) {
    return API_vhci_host_check_send_available();
}

static inline void _sigo_bt_vhci_send(const uint8_t *data, uint16_t len) {
    API_vhci_host_send_packet(data, len);
}
*/
import "C"

func cBtInitAll(maxConn, txPwrIdx, txAnt, rxAnt uint8, dupListSz, dupRefreshS uint16, ccaThresh uint8) int32 {
	return int32(C._sigo_bt_init_all(
		C.uint8_t(maxConn),
		C.uint8_t(txPwrIdx),
		C.uint8_t(txAnt),
		C.uint8_t(rxAnt),
		C.uint16_t(dupListSz),
		C.uint16_t(dupRefreshS),
		C.uint8_t(ccaThresh),
	))
}

func cBtDeinitAll() {
	C._sigo_bt_deinit_all()
}

func cBtVhciCanSend() bool {
	return bool(C._sigo_bt_vhci_can_send())
}

func cBtVhciSend(pkt []byte) {
	if len(pkt) == 0 {
		return
	}
	C._sigo_bt_vhci_send(&pkt[0], C.uint16_t(len(pkt)))
}
