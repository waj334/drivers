#ifndef SIGO_ESP32_BT_HEADERS_H
#define SIGO_ESP32_BT_HEADERS_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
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
#include "esp_coexist_internal.h"

typedef struct {
    void    (*notify_host_send_available)(void);
    int32_t (*notify_host_recv)(uint8_t *data, uint16_t len);
} sigo_bt_vhci_host_cb_t;

extern bool    API_vhci_host_check_send_available(void);
extern void    API_vhci_host_send_packet(const uint8_t *data, uint16_t len);
extern int32_t API_vhci_host_register_callback(const sigo_bt_vhci_host_cb_t *cb);

extern bool    btdm_lpclk_select_src(uint32_t sel);
extern bool    btdm_lpclk_set_div(uint32_t div);
extern void    coex_update_lpclk_interval(void);

#if CONFIG_IDF_TARGET_ESP32
#include "phy.h"

typedef void (*sigo_xt_handler)(void *arg);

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

extern uint32_t _data_start_btdm_rom;
extern int32_t  btdm_osi_funcs_register(const sigo_btdm_osi_funcs_t *osi_funcs);
extern int32_t  btdm_controller_init(uint32_t config_mask, esp_bt_controller_config_t *config_opts);
extern int32_t  btdm_controller_enable(esp_bt_mode_t mode);
extern void     btdm_controller_disable(void);
extern void     btdm_controller_deinit(void);
extern void     btdm_controller_set_sleep_mode(uint8_t mode);
extern void     sdk_config_set_bt_pll_track_enable(bool enable);
extern void     btdm_rf_bb_init_phase2(void);
extern void     config_btdm_funcs_reset(void);
extern void     config_ble_funcs_reset(void);

#else
#include "btbb.h"

extern void ets_delay_us(uint32_t us);
extern void ets_backup_dma_copy(uint32_t reg, uint32_t mem_addr, uint32_t num, bool to_mem);
extern int  coex_core_ble_conn_dyn_prio_get(int32_t *low, int32_t *high);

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

extern int32_t btdm_controller_rom_data_init(void);
extern int32_t btdm_osi_funcs_register(const sigo_btdm_osi_funcs_t *osi_funcs);
extern int32_t btdm_controller_init(esp_bt_controller_config_t *config_opts);
extern void    btdm_controller_enable(esp_bt_mode_t mode);
extern void    btdm_controller_disable(void);
extern int32_t btdm_controller_deinit(void);
extern void    coex_pti_v2(void);

extern void ble_base_funcs_reset(void);
extern void ble_42_adv_funcs_reset(void);
extern void ble_ext_adv_funcs_reset(void);
extern void ble_dtm_funcs_reset(void);
extern void ble_scan_funcs_reset(void);
extern void ble_ext_scan_funcs_reset(void);
extern void ble_enc_funcs_reset(void);
extern void ble_init_funcs_reset(void);
extern void ble_con_funcs_reset(void);
#endif

#endif
