//go:build esp32c3 || esp32s3

package bluetooth

// The include paths and libraries of each chip are in cgo_<chip>.go.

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
#include "btbb.h"
#include "esp_coexist_internal.h"

// Mask ROM helpers provided by the ROM symbols in internal/radio/ld.
extern void ets_delay_us(uint32_t us);
extern void ets_backup_dma_copy(uint32_t reg, uint32_t mem_addr, uint32_t num, bool to_mem);
extern int  coex_core_ble_conn_dyn_prio_get(int32_t *low, int32_t *high);

// Shared radio C helpers exported by internal/radio.
extern void    sigo_shared_phy_enable(void);
extern void    sigo_shared_phy_disable(void);
extern int32_t sigo_shared_coex_init(void);

// Shared OS adapter & hardware callbacks exported by internal/radio.
extern uint32_t _sigo_phy_enter_critical(void);
extern void     _sigo_phy_exit_critical(uint32_t level);
extern uint32_t _sigo_random_u32(void);
extern int64_t  _sigo_timer_get_time_us(void);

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
extern void     _sigo_osi_free(void *ptr);
extern int      _sigo_osi_read_mac(uint8_t *mac, unsigned int type);

// Bluetooth-specific Go callbacks.
extern void     _sigo_bt_set_isr(int32_t intr_no, void *fn, void *arg);
extern void     _sigo_bt_vhci_send_avail(void);
extern int32_t  _sigo_bt_vhci_recv(uint8_t *data, uint16_t len);
extern void     _sigo_bt_assert_fail(void);

// ---------------------------------------------------------------------------
// BTDM Controller & ROM Table Symbols (libbtdm_app.a / libbtbb.a)
// ---------------------------------------------------------------------------

typedef struct {
    void    (*notify_host_send_available)(void);
    int32_t (*notify_host_recv)(uint8_t *data, uint16_t len);
} sigo_bt_vhci_host_cb_t;

typedef struct {
    uint32_t magic;
    uint32_t version;
    int32_t  (*interrupt_alloc)(int32_t cpu_no, int32_t intr_source, void (*handler)(void *), void *arg, void **ret_handle);
    int32_t  (*interrupt_free)(void *handle);
    void     (*interrupt_handler_set)(int32_t intr_no, void (*fn)(void *), void *arg);
    void     (*interrupt_disable)(void);
    void     (*interrupt_restore)(void);
    void     (*task_yield)(void);
    void     (*task_yield_from_isr)(void);
    void*    (*semphr_create)(uint32_t max, uint32_t init);
    void     (*semphr_delete)(void *semphr);
    int32_t  (*semphr_take_from_isr)(void *semphr, bool *hptw);
    int32_t  (*semphr_give_from_isr)(void *semphr, bool *hptw);
    int32_t  (*semphr_take)(void *semphr, uint32_t block_time_ms);
    int32_t  (*semphr_give)(void *semphr);
    void*    (*mutex_create)(void);
    void     (*mutex_delete)(void *mutex);
    int32_t  (*mutex_lock)(void *mutex);
    int32_t  (*mutex_unlock)(void *mutex);
    void*    (*queue_create)(uint32_t queue_len, uint32_t item_size);
    void     (*queue_delete)(void *queue);
    int32_t  (*queue_send)(void *queue, void *item, uint32_t block_time_ms);
    int32_t  (*queue_send_from_isr)(void *queue, void *item, void *hptw);
    int32_t  (*queue_recv)(void *queue, void *item, uint32_t block_time_ms);
    int32_t  (*queue_recv_from_isr)(void *queue, void *item, void *hptw);
    int32_t  (*task_create)(void *func, const char *name, uint32_t stack_depth, void *param, uint32_t prio, void *handle, uint32_t core_id);
    void     (*task_delete)(void *task);
    int32_t  (*is_in_isr)(void);
    int32_t  (*cause_sw_intr_to_core)(int32_t core, int32_t intr_no);
    void*    (*malloc)(uint32_t size);
    void*    (*malloc_internal)(uint32_t size);
    void     (*free)(void *ptr);
    int32_t  (*read_efuse_mac)(void *mac);
    void     (*srand)(uint32_t seed);
    int32_t  (*rand)(void);
    uint32_t (*btdm_lpcycles_2_hus)(uint32_t cycles, uint32_t error_corr);
    uint32_t (*btdm_hus_2_lpcycles)(uint32_t hus);
    int32_t  (*btdm_sleep_check_duration)(int32_t slot_cnt);
    void     (*btdm_sleep_enter_phase1)(int32_t lpcycles);
    void     (*btdm_sleep_enter_phase2)(void);
    void     (*btdm_sleep_exit_phase1)(void);
    void     (*btdm_sleep_exit_phase2)(void);
    void     (*btdm_sleep_exit_phase3)(void);
    void     (*coex_wifi_sleep_set)(int32_t sleep);
    int32_t  (*coex_core_ble_conn_dyn_prio_get)(int32_t *low, int32_t *high);
    int32_t  (*coex_schm_register_btdm_callback)(void *callback);
    void     (*coex_schm_status_bit_set)(uint32_t type, uint32_t status);
    void     (*coex_schm_status_bit_clear)(uint32_t type, uint32_t status);
    uint32_t (*coex_schm_interval_get)(void);
    uint8_t  (*coex_schm_curr_period_get)(void);
    void*    (*coex_schm_curr_phase_get)(void);
    int32_t  (*interrupt_on)(int32_t intr_num);
    int32_t  (*interrupt_off)(int32_t intr_num);
    void     (*esp_hw_power_down)(void);
    void     (*esp_hw_power_up)(void);
    void     (*ets_backup_dma_copy)(uint32_t reg, uint32_t mem_addr, uint32_t num, int32_t to_mem);
    void*    (*malloc_retention)(uint32_t size);
    void     (*ets_delay_us)(uint32_t us);
    void     (*btdm_rom_table_ready)(void);
    bool     (*coex_bt_wakeup_request)(void);
    void     (*coex_bt_wakeup_request_end)(void);
    uint64_t (*get_time_us)(void);
    void     (*assert_fn)(void);
} sigo_btdm_osi_funcs_t;

extern int32_t     btdm_controller_rom_data_init(void);
extern int32_t     btdm_osi_funcs_register(const sigo_btdm_osi_funcs_t *osi_funcs);
extern const char *btdm_controller_get_compile_version(void);
extern int32_t     btdm_controller_init(esp_bt_controller_config_t *config_opts);
extern void        btdm_controller_enable(esp_bt_mode_t mode);
extern void        btdm_controller_disable(void);
extern int32_t     btdm_controller_deinit(void);

extern bool        btdm_lpclk_select_src(uint32_t sel);
extern bool        btdm_lpclk_set_div(uint32_t div);
extern void        coex_update_lpclk_interval(void);
extern void        coex_pti_v2(void);
extern esp_err_t   coex_enable(void);

extern bool        API_vhci_host_check_send_available(void);
extern void        API_vhci_host_send_packet(const uint8_t *data, uint16_t len);
extern int32_t     API_vhci_host_register_callback(const sigo_bt_vhci_host_cb_t *cb);

extern void ble_base_funcs_reset(void);
extern void ble_42_adv_funcs_reset(void);
extern void ble_ext_adv_funcs_reset(void);
extern void ble_dtm_funcs_reset(void);
extern void ble_scan_funcs_reset(void);
extern void ble_ext_scan_funcs_reset(void);
extern void ble_enc_funcs_reset(void);
extern void ble_init_funcs_reset(void);
extern void ble_con_funcs_reset(void);

// ---------------------------------------------------------------------------
// BTDM OS Adapter Callbacks
// ---------------------------------------------------------------------------

// 40 MHz main XTAL / 1250 = 32,000 Hz BLE LP clock -> (1_000_000 << 19) / 32_000 = 16,384,000.
#define SIGO_BT_LP_CYCLE_US_FRAC 19U
static uint32_t sigo_bt_lpcycle_us = (1000000ULL << SIGO_BT_LP_CYCLE_US_FRAC) / 32000ULL;

// The controller's interrupt disable/restore pair nests and carries no state,
// so each level's state is kept here. Every disable enters the critical
// section and every restore leaves it once: on dual-core chips the section
// is a lock that counts its nesting. The section is held while depth > 0, so
// one core at a time uses the stack.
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

static void sigo_bt_interrupt_handler_set(int32_t intr_no, void (*fn)(void *), void *arg) {
    _sigo_bt_set_isr(intr_no, (void *)fn, arg);
}

static int32_t sigo_bt_interrupt_alloc(int32_t cpu_no, int32_t intr_source, void (*handler)(void *), void *arg, void **ret_handle) {
    (void)cpu_no;
    if (ret_handle != NULL) {
        *ret_handle = (void *)(uintptr_t)intr_source;
    }
    _sigo_bt_set_isr(intr_source, (void *)handler, arg);
    return 0;
}

static int32_t sigo_bt_interrupt_free(void *handle) {
    (void)handle;
    return 0;
}

static int32_t sigo_bt_interrupt_on(int32_t intr_num) {
    (void)intr_num;
    return 0;
}

static int32_t sigo_bt_interrupt_off(int32_t intr_num) {
    (void)intr_num;
    return 0;
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_semphr_take_from_isr(void *semphr, bool *hptw) {
    if (hptw != NULL) {
        *hptw = false;
    }
    return _sigo_osi_semphr_take_from_isr(semphr);
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_semphr_give_from_isr(void *semphr, bool *hptw) {
    if (hptw != NULL) {
        *hptw = false;
    }
    return _sigo_osi_semphr_give_from_isr(semphr);
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_queue_send_from_isr(void *queue, void *item, void *hptw) {
    if (hptw != NULL) {
        *(bool *)hptw = false;
    }
    return _sigo_osi_queue_send_from_isr(queue, item);
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_queue_recv_from_isr(void *queue, void *item, void *hptw) {
    if (hptw != NULL) {
        *(bool *)hptw = false;
    }
    return _sigo_osi_queue_recv_from_isr(queue, item);
}

static void* __attribute__((section(".iram1"))) sigo_bt_malloc(uint32_t size) {
    return _sigo_osi_malloc((size_t)size);
}

static int32_t sigo_bt_read_efuse_mac(void *mac) {
    return _sigo_osi_read_mac((uint8_t *)mac, 2);
}

static void sigo_bt_srand(uint32_t seed) {
    (void)seed;
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_rand(void) {
    return (int32_t)_sigo_random_u32();
}

static uint32_t __attribute__((section(".iram1"))) sigo_bt_lpcycles_2_hus(uint32_t cycles, uint32_t error_corr) {
    uint32_t lp = sigo_bt_lpcycle_us ? sigo_bt_lpcycle_us : 1U;
    uint32_t *corr = (uint32_t *)(uintptr_t)error_corr;
    uint64_t local = (corr != NULL) ? (uint64_t)(*corr) : 0ULL;
    uint64_t res = (uint64_t)lp * (uint64_t)cycles * 2ULL;
    local += res;
    res = local >> SIGO_BT_LP_CYCLE_US_FRAC;
    local -= (res << SIGO_BT_LP_CYCLE_US_FRAC);
    if (corr != NULL) {
        *corr = (uint32_t)local;
    }
    return (uint32_t)res;
}

static uint32_t __attribute__((section(".iram1"))) sigo_bt_hus_2_lpcycles(uint32_t hus) {
    uint64_t lp = sigo_bt_lpcycle_us ? (uint64_t)sigo_bt_lpcycle_us : 1ULL;
    uint64_t cycles = ((uint64_t)hus << SIGO_BT_LP_CYCLE_US_FRAC) / lp;
    return (uint32_t)(cycles >> 1);
}

static int32_t __attribute__((section(".iram1"))) sigo_bt_sleep_check_duration(int32_t slot_cnt) {
    (void)slot_cnt;
    return 0;
}

static void sigo_bt_sleep_enter_phase1(int32_t lpcycles) { (void)lpcycles; }
static void sigo_bt_noop_void(void) {}
static void sigo_bt_coex_wifi_sleep_set(int32_t sleep) { (void)sleep; }

static int32_t sigo_bt_coex_reg_btdm_cb(void *callback) {
    return coex_schm_register_callback(COEX_SCHM_CALLBACK_TYPE_BT, callback);
}

static void sigo_bt_ets_backup_dma_copy(uint32_t reg, uint32_t mem_addr, uint32_t num, int32_t to_mem) {
    ets_backup_dma_copy(reg, mem_addr, num, to_mem != 0);
}

static void sigo_bt_ets_delay_us(uint32_t us) {
    ets_delay_us(us);
}

static void sigo_bt_rom_table_ready(void) {
    ble_base_funcs_reset();
    ble_42_adv_funcs_reset();
    ble_ext_adv_funcs_reset();
    ble_dtm_funcs_reset();
    ble_scan_funcs_reset();
    ble_ext_scan_funcs_reset();
    ble_enc_funcs_reset();
    ble_init_funcs_reset();
    ble_con_funcs_reset();
}

static bool sigo_bt_coex_wakeup_req(void) {
    return false;
}

static uint64_t __attribute__((section(".iram1"))) sigo_bt_get_time_us(void) {
    return (uint64_t)_sigo_timer_get_time_us();
}

static void sigo_bt_assert(void) {
    _sigo_bt_assert_fail();
}

static const sigo_btdm_osi_funcs_t sigo_btdm_osi_funcs = {
    .magic                            = 0xfadebeadU,
    .version                          = 0x0001000BU,
    .interrupt_alloc                  = sigo_bt_interrupt_alloc,
    .interrupt_free                   = sigo_bt_interrupt_free,
    .interrupt_handler_set            = sigo_bt_interrupt_handler_set,
    .interrupt_disable                = sigo_bt_int_disable,
    .interrupt_restore                = sigo_bt_int_restore,
    .task_yield                       = _sigo_osi_task_yield,
    .task_yield_from_isr              = _sigo_osi_task_yield_from_isr,
    .semphr_create                    = _sigo_osi_semphr_create,
    .semphr_delete                    = _sigo_osi_semphr_delete,
    .semphr_take_from_isr             = sigo_bt_semphr_take_from_isr,
    .semphr_give_from_isr             = sigo_bt_semphr_give_from_isr,
    .semphr_take                      = _sigo_osi_semphr_take,
    .semphr_give                      = _sigo_osi_semphr_give,
    .mutex_create                     = _sigo_osi_mutex_create,
    .mutex_delete                     = _sigo_osi_mutex_delete,
    .mutex_lock                       = _sigo_osi_mutex_lock,
    .mutex_unlock                     = _sigo_osi_mutex_unlock,
    .queue_create                     = _sigo_osi_queue_create,
    .queue_delete                     = _sigo_osi_queue_delete,
    .queue_send                       = _sigo_osi_queue_send,
    .queue_send_from_isr              = sigo_bt_queue_send_from_isr,
    .queue_recv                       = _sigo_osi_queue_recv,
    .queue_recv_from_isr              = sigo_bt_queue_recv_from_isr,
    .task_create                      = _sigo_osi_task_create_pinned,
    .task_delete                      = _sigo_osi_task_delete,
    .is_in_isr                        = _sigo_osi_is_in_isr,
    .cause_sw_intr_to_core            = NULL,
    .malloc                           = sigo_bt_malloc,
    .malloc_internal                  = sigo_bt_malloc,
    .free                             = _sigo_osi_free,
    .read_efuse_mac                   = sigo_bt_read_efuse_mac,
    .srand                            = sigo_bt_srand,
    .rand                             = sigo_bt_rand,
    .btdm_lpcycles_2_hus              = sigo_bt_lpcycles_2_hus,
    .btdm_hus_2_lpcycles              = sigo_bt_hus_2_lpcycles,
    .btdm_sleep_check_duration        = sigo_bt_sleep_check_duration,
    .btdm_sleep_enter_phase1          = sigo_bt_sleep_enter_phase1,
    .btdm_sleep_enter_phase2          = sigo_bt_noop_void,
    .btdm_sleep_exit_phase1           = sigo_bt_noop_void,
    .btdm_sleep_exit_phase2           = sigo_bt_noop_void,
    .btdm_sleep_exit_phase3           = sigo_bt_noop_void,
    .coex_wifi_sleep_set              = sigo_bt_coex_wifi_sleep_set,
    .coex_core_ble_conn_dyn_prio_get  = coex_core_ble_conn_dyn_prio_get,
    .coex_schm_register_btdm_callback = sigo_bt_coex_reg_btdm_cb,
    .coex_schm_status_bit_set         = coex_schm_status_bit_set,
    .coex_schm_status_bit_clear       = coex_schm_status_bit_clear,
    .coex_schm_interval_get           = coex_schm_interval_get,
    .coex_schm_curr_period_get        = coex_schm_curr_period_get,
    .coex_schm_curr_phase_get         = coex_schm_curr_phase_get,
    .interrupt_on                     = sigo_bt_interrupt_on,
    .interrupt_off                    = sigo_bt_interrupt_off,
    .esp_hw_power_down                = sigo_bt_noop_void,
    .esp_hw_power_up                  = sigo_bt_noop_void,
    .ets_backup_dma_copy              = sigo_bt_ets_backup_dma_copy,
    .malloc_retention                 = sigo_bt_malloc,
    .ets_delay_us                     = sigo_bt_ets_delay_us,
    .btdm_rom_table_ready             = sigo_bt_rom_table_ready,
    .coex_bt_wakeup_request           = sigo_bt_coex_wakeup_req,
    .coex_bt_wakeup_request_end       = sigo_bt_noop_void,
    .get_time_us                      = sigo_bt_get_time_us,
    .assert_fn                        = sigo_bt_assert,
};

static const sigo_bt_vhci_host_cb_t sigo_bt_vhci_cb = {
    .notify_host_send_available = _sigo_bt_vhci_send_avail,
    .notify_host_recv           = _sigo_bt_vhci_recv,
};

// ---------------------------------------------------------------------------
// BLE Controller Bring-Up & VHCI Wrappers
// ---------------------------------------------------------------------------

static esp_bt_controller_config_t sigo_bt_cfg;

static inline int32_t _sigo_bt_init_all(uint8_t max_conn, uint8_t tx_pwr_idx, uint8_t tx_ant, uint8_t rx_ant, uint16_t dup_list_sz, uint16_t dup_refresh_s, uint8_t cca_thresh) {
    // 1. Configure 32 kHz BLE low-power clock derived from 40 MHz main XTAL (40e6 / 1250 = 32e3).
    sigo_bt_lpcycle_us = (uint32_t)((1000000ULL << SIGO_BT_LP_CYCLE_US_FRAC) / 32000ULL);
    if (!btdm_lpclk_select_src(0U) || !btdm_lpclk_set_div(1250U)) {
        return -10;
    }

    // 2. Initialize BTDM ROM data & register OS adapter table.
    btdm_controller_rom_data_init();
    int32_t rc = btdm_osi_funcs_register(&sigo_btdm_osi_funcs);
    if (rc != 0) {
        return rc;
    }

    // 3. Initialize shared Wi-Fi/BLE coexistence and sync LP clock interval.
    rc = sigo_shared_coex_init();
    if (rc != 0) {
        return rc;
    }
    coex_update_lpclk_interval();

    // 4. Populate the BLE 5.0 controller configuration (must have static
    //    lifetime because btdm_controller_init retains the pointer).
    memset(&sigo_bt_cfg, 0, sizeof(sigo_bt_cfg));
    sigo_bt_cfg.version                         = ESP_BT_CTRL_CONFIG_VERSION;
    sigo_bt_cfg.controller_task_stack_size      = 8192;
    sigo_bt_cfg.controller_task_prio            = 23;
    sigo_bt_cfg.controller_task_run_cpu         = 0;
    sigo_bt_cfg.bluetooth_mode                  = ESP_BT_MODE_BLE;
    sigo_bt_cfg.ble_max_act                     = max_conn;
    sigo_bt_cfg.sleep_mode                      = ESP_BT_SLEEP_MODE_NONE;
    sigo_bt_cfg.sleep_clock                     = ESP_BT_SLEEP_CLOCK_NONE;
    sigo_bt_cfg.ble_st_acl_tx_buf_nb            = 0;
    sigo_bt_cfg.ble_hw_cca_check                = 0;
    sigo_bt_cfg.ble_adv_dup_filt_max            = 30;
    sigo_bt_cfg.coex_param_en                   = false;
    sigo_bt_cfg.ce_len_type                     = 0;
    sigo_bt_cfg.coex_use_hooks                  = false;
    sigo_bt_cfg.hci_tl_type                     = ESP_BT_CTRL_HCI_TL_VHCI;
    sigo_bt_cfg.hci_tl_funcs                    = NULL;
    sigo_bt_cfg.txant_dft                       = tx_ant;
    sigo_bt_cfg.rxant_dft                       = rx_ant;
    sigo_bt_cfg.txpwr_dft                       = tx_pwr_idx;
    sigo_bt_cfg.cfg_mask                        = CFG_MASK;
    sigo_bt_cfg.scan_duplicate_mode             = SCAN_DUPLICATE_MODE_NORMAL_ADV_ONLY;
    sigo_bt_cfg.scan_duplicate_type             = 0;
    sigo_bt_cfg.normal_adv_size                 = dup_list_sz;
    sigo_bt_cfg.mesh_adv_size                   = 0;
    sigo_bt_cfg.coex_phy_coded_tx_rx_time_limit = 0;
    sigo_bt_cfg.hw_target_code                  = BLE_HW_TARGET_CODE_CHIP_ECO0;
    sigo_bt_cfg.slave_ce_len_min                = SLAVE_CE_LEN_MIN_DEFAULT;
    sigo_bt_cfg.hw_recorrect_en                 = AGC_RECORRECT_EN;
    sigo_bt_cfg.cca_thresh                      = cca_thresh;
    sigo_bt_cfg.dup_list_refresh_period         = dup_refresh_s;
    sigo_bt_cfg.scan_backoff_upperlimitmax      = 0;
    sigo_bt_cfg.ble_50_feat_supp                = true;
    sigo_bt_cfg.ble_cca_mode                    = 0;
    sigo_bt_cfg.ble_chan_ass_en                 = 0;
    sigo_bt_cfg.ble_data_lenth_zero_aux         = 0;
    sigo_bt_cfg.ble_ping_en                     = 0;
    sigo_bt_cfg.ble_llcp_disc_flag              = 0;
    sigo_bt_cfg.run_in_flash                    = false;
    sigo_bt_cfg.dtm_en                          = true;
    sigo_bt_cfg.enc_en                          = true;
    sigo_bt_cfg.qa_test                         = false;
    sigo_bt_cfg.connect_en                      = true;
    sigo_bt_cfg.scan_en                         = true;
    sigo_bt_cfg.ble_aa_check                    = true;
    sigo_bt_cfg.adv_en                          = true;
    sigo_bt_cfg.magic                           = ESP_BT_CTRL_CONFIG_MAGIC_VAL;

    rc = btdm_controller_init(&sigo_bt_cfg);
    if (rc != 0) {
        return rc;
    }

    // 5. Enable coexistence, calibrate/enable shared 2.4 GHz PHY, configure
    //    BLE PTI table, enable BLE controller, and attach VHCI callbacks.
    coex_enable();
    sigo_shared_phy_enable();
    coex_pti_v2();
    btdm_controller_enable(ESP_BT_MODE_BLE);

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
