#ifndef SIGO_ESP32_RADIO_HEADERS_H
#define SIGO_ESP32_RADIO_HEADERS_H

#include <stdarg.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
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

#if !CONFIG_IDF_TARGET_ESP32 && !CONFIG_IDF_TARGET_ESP32S2
extern void phy_bbpll_en_usb(bool en);
extern void phy_init_flag(void);
#endif

#endif
