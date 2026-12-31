#ifndef SIGO_ESP32_WIFI_HEADERS_H
#define SIGO_ESP32_WIFI_HEADERS_H

#include <stdarg.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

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
#include "esp_wifi.h"
#include "esp_private/wifi.h"
#include "esp_private/wifi_os_adapter.h"
#include "esp_wpa.h"
#include "esp_event.h"
#include "esp_phy_init.h"
#include "phy.h"
#include "esp_coexist_internal.h"
#include "esp_coexist_adapter.h"

void pm_beacon_offset_funcs_empty_init(void);

extern int     coex_schm_flexible_period_set(uint8_t period);
extern uint8_t coex_schm_flexible_period_get(void);
#if !CONFIG_IDF_TARGET_ESP32
extern int     coex_pti_get(uint32_t event, uint8_t *pti);
#endif

#endif
