//go:build esp32 || esp32c3 || esp32s2 || esp32s3

package wifi

import (
	wific "c/./wifi_headers.h"
	"runtime/cgo"
	"unsafe"

	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

// ---------------------------------------------------------------------------
// Wi-Fi Global Symbols Exported to Vendor Blobs (libnet80211, libpp, etc.)
// ---------------------------------------------------------------------------

var (
	wifiEventName = [...]byte{'W', 'I', 'F', 'I', '_', 'E', 'V', 'E', 'N', 'T', 0}
	scEventName   = [...]byte{'S', 'C', '_', 'E', 'V', 'E', 'N', 'T', 0}
)

//sigo:export wifiEventBase WIFI_EVENT
var wifiEventBase = &wifiEventName[0]

//sigo:export scEventBase SC_EVENT
var scEventBase = &scEventName[0]

// WPA3-SAE (bit 0) | Enterprise (bit 7), matching esp-radio defaults.
//
//sigo:export gWifiFeatureCaps g_wifi_feature_caps
var gWifiFeatureCaps uint64 = (1 << 0) | (1 << 7)

//sigo:export gWifiOsiFuncs g_wifi_osi_funcs
var gWifiOsiFuncs wific.wifi_osi_funcs_t

var sigoWifiCfg wific.wifi_init_config_t

// ---------------------------------------------------------------------------
// Go-Implemented C ABI Variadic Printf/Log Hooks & Linker Overrides
// ---------------------------------------------------------------------------

//sigo:export net80211Printf net80211_printf
func net80211Printf(fmt *byte, args cgo.VarArgs) int32 {
	radio.SharedVprint(fmt, args.VAList())
	return 0
}

//sigo:export ppPrintf pp_printf
func ppPrintf(fmt *byte, args cgo.VarArgs) int32 {
	radio.SharedVprint(fmt, args.VAList())
	return 0
}

//sigo:export meshPrintf mesh_printf
func meshPrintf(fmt *byte, args cgo.VarArgs) int32 {
	radio.SharedVprint(fmt, args.VAList())
	return 0
}

//sigo:export scPrintf sc_printf
func scPrintf(fmt *byte, args cgo.VarArgs) int32 {
	radio.SharedVprint(fmt, args.VAList())
	return 0
}

func sigoWifiLogWriteV(_ uint32, _ *byte, fmt *byte, ap cgo.VAList) {
	radio.SharedVprint(fmt, ap)
}

func sigoWifiLogWrite(_ uint32, _ *byte, fmt *byte, args cgo.VarArgs) {
	radio.SharedVprint(fmt, args.VAList())
}

//sigo:export espWifiConnect esp_wifi_connect
func espWifiConnect() int32 {
	return wific.esp_wifi_connect_internal()
}

//sigo:export espWifiDisconnect esp_wifi_disconnect
func espWifiDisconnect() int32 {
	return wific.esp_wifi_disconnect_internal()
}

// Strong overrides disabling unused FTM & beacon-offset blob features (saves flash/RAM).

//sigo:export pmBeaconOffsetFuncsInit pm_beacon_offset_funcs_init
func pmBeaconOffsetFuncsInit() {
	wific.pm_beacon_offset_funcs_empty_init()
}

//sigo:export ieee80211FtmAttach ieee80211_ftm_attach
func ieee80211FtmAttach() int32 {
	return wific.ESP_OK
}

//sigo:export ftmInitiatorCleanup ftm_initiator_cleanup
func ftmInitiatorCleanup() {}

// ---------------------------------------------------------------------------
// Wi-Fi OS Adapter Callbacks (g_wifi_osi_funcs)
// ---------------------------------------------------------------------------

func sigoWifiPhyEnable() {
	radio.PhyEnable()
	wifiPhyEnableChip(true)
}

func sigoWifiPhyDisable() {
	wifiPhyEnableChip(false)
	radio.PhyDisable()
}

func sigoEnvIsChip() bool                    { return true }
func sigoNoopVoid()                          {}
func sigoPhyUpdateCountryInfo(_ *byte) int32 { return 0 }

//sigo:section .iram1
func sigoWifiQueueSendFromISR(queue, item, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return radio.OsiQueueSendFromISR(queue, item)
}

func sigoGetFreeHeapSize() uint32 {
	return radio.OsiFreeInternalHeapSize()
}

func sigoGetRandom(buf *uint8, n uintptr) int32 {
	radio.FillRandom(unsafe.Pointer(buf), uint32(n))
	return 0
}

func sigoRandomUlong() uint32 {
	return radio.RandomU32()
}

func sigoGetTime(t unsafe.Pointer) int32 {
	return radio.GetTimeOfDay(t)
}

// NVS stubs (nvs_enable = 0 in wifi_init_config_t).
func sigoNvsSetI8(_ uint32, _ *byte, _ int8) int32                  { return -1 }
func sigoNvsGetI8(_ uint32, _ *byte, _ *int8) int32                 { return -1 }
func sigoNvsSetU8(_ uint32, _ *byte, _ uint8) int32                 { return -1 }
func sigoNvsGetU8(_ uint32, _ *byte, _ *uint8) int32                { return -1 }
func sigoNvsSetU16(_ uint32, _ *byte, _ uint16) int32               { return -1 }
func sigoNvsGetU16(_ uint32, _ *byte, _ *uint16) int32              { return -1 }
func sigoNvsOpen(_ *byte, _ uint32, _ *uint32) int32                { return -1 }
func sigoNvsClose(_ uint32)                                         {}
func sigoNvsCommit(_ uint32) int32                                  { return 0 }
func sigoNvsSetBlob(_ uint32, _ *byte, _ unsafe.Pointer, _ uintptr) int32 {
	return -1
}
func sigoNvsGetBlob(_ uint32, _ *byte, _ unsafe.Pointer, _ *uintptr) int32 {
	return -1
}
func sigoNvsEraseKey(_ uint32, _ *byte) int32 { return -1 }

// Coexistence wrappers (libcoexist.a via internal/radio).
func sigoCoexInitWrap() int32           { return radio.CoexInit() }
func sigoCoexConditionSet(_ uint32, _ bool) {}
func sigoCoexEnableWrap() int32         { return radio.CoexEnable() }
func sigoCoexStatusGetWrap() uint32     { return wific.coex_status_get(1) }
func sigoCoexSchmRegisterCbWrap(typ int32, cb unsafe.Pointer) int32 {
	return wific.coex_schm_register_callback(wific.coex_schm_callback_type_t(typ), cb)
}

func initWifiOsiFuncs() {
	f := &gWifiOsiFuncs
	f._version = wific.ESP_WIFI_OS_ADAPTER_VERSION
	f._env_is_chip = sigoEnvIsChip
	f._set_intr = sigoWifiSetIntr
	f._clear_intr = sigoWifiClearIntr
	f._set_isr = sigoWifiSetISR
	f._ints_on = sigoWifiIntsOn
	f._ints_off = sigoWifiIntsOff
	f._is_from_isr = radio.OsiIsFromISR
	f._spin_lock_create = radio.OsiSpinLockCreate
	f._spin_lock_delete = radio.OsiSpinLockDelete
	f._wifi_int_disable = radio.OsiWifiIntDisable
	f._wifi_int_restore = radio.OsiWifiIntRestore
	f._task_yield_from_isr = radio.OsiTaskYieldFromISR
	f._semphr_create = radio.OsiSemphrCreate
	f._semphr_delete = radio.OsiSemphrDelete
	f._semphr_take = radio.OsiSemphrTake
	f._semphr_give = radio.OsiSemphrGive
	f._wifi_thread_semphr_get = radio.OsiWifiThreadSemphrGet
	f._mutex_create = radio.OsiMutexCreate
	f._recursive_mutex_create = radio.OsiRecursiveMutexCreate
	f._mutex_delete = radio.OsiMutexDelete
	f._mutex_lock = radio.OsiMutexLock
	f._mutex_unlock = radio.OsiMutexUnlock
	f._queue_create = radio.OsiQueueCreate
	f._queue_delete = radio.OsiQueueDelete
	f._queue_send = radio.OsiQueueSend
	f._queue_send_from_isr = sigoWifiQueueSendFromISR
	f._queue_send_to_back = radio.OsiQueueSendToBack
	f._queue_send_to_front = radio.OsiQueueSendToFront
	f._queue_recv = radio.OsiQueueRecv
	f._queue_msg_waiting = radio.OsiQueueMsgWaiting
	f._event_group_create = radio.OsiEventGroupCreate
	f._event_group_delete = radio.OsiEventGroupDelete
	f._event_group_set_bits = radio.OsiEventGroupSetBits
	f._event_group_clear_bits = radio.OsiEventGroupClearBits
	f._event_group_wait_bits = radio.OsiEventGroupWaitBits
	f._task_create_pinned_to_core = radio.OsiTaskCreatePinned
	f._task_create = radio.OsiTaskCreate
	f._task_delete = radio.OsiTaskDelete
	f._task_delay = radio.OsiTaskDelay
	f._task_ms_to_tick = radio.OsiTaskMsToTick
	f._task_get_current_task = radio.OsiTaskGetCurrent
	f._task_get_max_priority = radio.OsiTaskGetMaxPrio
	f._malloc = radio.OsiMalloc
	f._free = radio.OsiFree
	f._event_post = radio.OsiEventPost
	f._get_free_heap_size = sigoGetFreeHeapSize
	f._rand = radio.RandomU32
	f._dport_access_stall_other_cpu_start_wrap = sigoNoopVoid
	f._dport_access_stall_other_cpu_end_wrap = sigoNoopVoid
	f._wifi_pm_sleep_lock_acquire = sigoNoopVoid
	f._wifi_pm_sleep_lock_release = sigoNoopVoid
	f._phy_disable = sigoWifiPhyDisable
	f._phy_enable = sigoWifiPhyEnable
	f._phy_update_country_info = sigoPhyUpdateCountryInfo
	f._read_mac = radio.OsiReadMac
	f._timer_arm = radio.OsiTimerArm
	f._timer_disarm = radio.OsiTimerDisarm
	f._timer_done = radio.OsiTimerDone
	f._timer_setfn = radio.OsiTimerSetfn
	f._timer_arm_us = radio.OsiTimerArmUs
	f._wifi_reset_mac = radio.OsiWifiResetMac
	f._wifi_clock_enable = radio.OsiWifiClockEnable
	f._wifi_clock_disable = radio.OsiWifiClockDisable
	f._wifi_rtc_enable_iso = sigoNoopVoid
	f._wifi_rtc_disable_iso = sigoNoopVoid
	f._esp_timer_get_time = radio.TimerGetTimeUs
	f._nvs_set_i8 = sigoNvsSetI8
	f._nvs_get_i8 = sigoNvsGetI8
	f._nvs_set_u8 = sigoNvsSetU8
	f._nvs_get_u8 = sigoNvsGetU8
	f._nvs_set_u16 = sigoNvsSetU16
	f._nvs_get_u16 = sigoNvsGetU16
	f._nvs_open = sigoNvsOpen
	f._nvs_close = sigoNvsClose
	f._nvs_commit = sigoNvsCommit
	f._nvs_set_blob = sigoNvsSetBlob
	f._nvs_get_blob = sigoNvsGetBlob
	f._nvs_erase_key = sigoNvsEraseKey
	f._get_random = sigoGetRandom
	f._get_time = sigoGetTime
	f._random = sigoRandomUlong
	f._log_write = sigoWifiLogWrite
	f._log_writev = sigoWifiLogWriteV
	f._log_timestamp = radio.OsiLogTimestamp
	f._malloc_internal = radio.OsiMallocInternal
	f._realloc_internal = radio.OsiReallocInternal
	f._calloc_internal = radio.OsiCallocInternal
	f._zalloc_internal = radio.OsiZallocInternal
	f._wifi_malloc = radio.OsiMallocInternal
	f._wifi_realloc = radio.OsiReallocInternal
	f._wifi_calloc = radio.OsiCallocInternal
	f._wifi_zalloc = radio.OsiZallocInternal
	f._wifi_create_queue = radio.OsiWifiCreateQueue
	f._wifi_delete_queue = radio.OsiWifiDeleteQueue
	f._coex_init = sigoCoexInitWrap
	f._coex_deinit = wific.coex_deinit
	f._coex_enable = sigoCoexEnableWrap
	f._coex_disable = wific.coex_disable
	f._coex_status_get = sigoCoexStatusGetWrap
	f._coex_condition_set = sigoCoexConditionSet
	f._coex_wifi_request = wific.coex_wifi_request
	f._coex_wifi_release = wific.coex_wifi_release
	f._coex_wifi_channel_set = wific.coex_wifi_channel_set
	f._coex_event_duration_get = wific.coex_event_duration_get
	f._coex_schm_status_bit_clear = wific.coex_schm_status_bit_clear
	f._coex_schm_status_bit_set = wific.coex_schm_status_bit_set
	f._coex_schm_interval_set = wific.coex_schm_interval_set
	f._coex_schm_interval_get = wific.coex_schm_interval_get
	f._coex_schm_curr_period_get = wific.coex_schm_curr_period_get
	f._coex_schm_curr_phase_get = wific.coex_schm_curr_phase_get
	f._coex_schm_process_restart = wific.coex_schm_process_restart
	f._coex_schm_register_cb = sigoCoexSchmRegisterCbWrap
	f._coex_register_start_cb = wific.coex_register_start_cb
	f._coex_schm_flexible_period_set = wific.coex_schm_flexible_period_set
	f._coex_schm_flexible_period_get = wific.coex_schm_flexible_period_get
	f._coex_schm_get_phase_by_idx = wific.coex_schm_get_phase_by_idx
	initWifiOsiFuncsChip(f)
	magic := uint32(wific.ESP_WIFI_OS_ADAPTER_MAGIC)
	f._magic = int32(magic)
}

func cWifiInitAll(staticRx, dynamicRx, dynamicTx, rxBaWin, debug int32) int32 {
	if debug != 0 {
		wific.esp_wifi_internal_set_log_level(wific.WIFI_LOG_INFO)
	}

	if rc := radio.CoexInit(); rc != 0 {
		return rc
	}

	initWifiOsiFuncs()

	sigoWifiCfg = wific.wifi_init_config_t{}
	sigoWifiCfg.osi_funcs = &gWifiOsiFuncs
	sigoWifiCfg.wpa_crypto_funcs = wific.g_wifi_default_wpa_crypto_funcs
	sigoWifiCfg.static_rx_buf_num = staticRx
	sigoWifiCfg.dynamic_rx_buf_num = dynamicRx
	sigoWifiCfg.tx_buf_type = wific.CONFIG_ESP_WIFI_TX_BUFFER_TYPE
	sigoWifiCfg.static_tx_buf_num = 0
	sigoWifiCfg.dynamic_tx_buf_num = dynamicTx
	sigoWifiCfg.rx_mgmt_buf_type = wific.CONFIG_ESP_WIFI_DYNAMIC_RX_MGMT_BUF
	sigoWifiCfg.rx_mgmt_buf_num = wific.CONFIG_ESP_WIFI_RX_MGMT_BUF_NUM_DEF
	sigoWifiCfg.cache_tx_buf_num = wific.WIFI_CACHE_TX_BUFFER_NUM
	sigoWifiCfg.csi_enable = 0
	sigoWifiCfg.ampdu_rx_enable = 1
	sigoWifiCfg.ampdu_tx_enable = 1
	sigoWifiCfg.amsdu_tx_enable = 0
	sigoWifiCfg.nvs_enable = 0
	sigoWifiCfg.nano_enable = 0
	sigoWifiCfg.rx_ba_win = rxBaWin
	sigoWifiCfg.wifi_task_core_id = 0
	sigoWifiCfg.beacon_max_len = wific.WIFI_SOFTAP_BEACON_MAX_LEN
	sigoWifiCfg.mgmt_sbuf_num = wific.WIFI_MGMT_SBUF_NUM
	sigoWifiCfg.feature_caps = gWifiFeatureCaps &^ uint64(wific.CONFIG_FEATURE_FTM_INITIATOR_BIT|wific.CONFIG_FEATURE_FTM_RESPONDER_BIT)
	sigoWifiCfg.sta_disconnected_pm = false
	sigoWifiCfg.espnow_max_encrypt_num = wific.CONFIG_ESP_WIFI_ESPNOW_MAX_ENCRYPT_NUM
	sigoWifiCfg.tx_hetb_queue_num = 3
	sigoWifiCfg.dump_hesigb_enable = false
	sigoWifiCfg.privacy_enhancements = false
	sigoWifiCfg.rmac_auto_reset_int = 0
	sigoWifiCfg.magic = wific.WIFI_INIT_CONFIG_MAGIC

	if err := wific.esp_wifi_init_internal(&sigoWifiCfg); err != wific.ESP_OK {
		return err
	}
	if err := wific.esp_wifi_set_mode(wific.WIFI_MODE_NULL); err != wific.ESP_OK {
		return err
	}
	if err := wific.esp_supplicant_init(); err != wific.ESP_OK {
		return err
	}
	if err := wific.esp_wifi_set_tx_done_cb(sigoWifiTxDone); err != wific.ESP_OK {
		return err
	}
	if err := wific.esp_wifi_internal_reg_rxcb(wific.WIFI_IF_STA, sigoWifiRxSta); err != wific.ESP_OK {
		return err
	}
	if err := wific.esp_wifi_internal_reg_rxcb(wific.WIFI_IF_AP, sigoWifiRxAp); err != wific.ESP_OK {
		return err
	}
	return 0
}

func cWifiDeinitAll() int32 {
	wific.esp_wifi_stop()
	wific.esp_wifi_deinit_internal()
	wific.esp_supplicant_deinit()
	return 0
}

func cWifiSetMode(mode int32) int32 {
	return wific.esp_wifi_set_mode(wific.wifi_mode_t(mode))
}

func cWifiGetMode() (int32, int32) {
	var m wific.wifi_mode_t
	rc := wific.esp_wifi_get_mode(&m)
	return int32(m), rc
}

func cWifiRegRxcbs(sta, ap bool) int32 {
	if sta {
		if rc := wific.esp_wifi_internal_reg_rxcb(wific.WIFI_IF_STA, sigoWifiRxSta); rc != wific.ESP_OK {
			return rc
		}
	}
	if ap {
		if rc := wific.esp_wifi_internal_reg_rxcb(wific.WIFI_IF_AP, sigoWifiRxAp); rc != wific.ESP_OK {
			return rc
		}
	}
	return 0
}

func cWifiStart() int32 {
	return wific.esp_wifi_start()
}

func cWifiStop() int32 {
	return wific.esp_wifi_stop()
}

func cWifiSetCountry(cc *[4]byte, ieee80211d bool) int32 {
	return wific.esp_wifi_set_country_code(unsafe.Pointer(&cc[0]), ieee80211d)
}

func cWifiSetPS(ps int32) int32 {
	return wific.esp_wifi_set_ps(wific.wifi_ps_type_t(ps))
}

func cWifiSetMaxTxPower(power int8) int32 {
	return wific.esp_wifi_set_max_tx_power(power)
}

func cWifiGetMaxTxPower() (int8, int32) {
	var p int8
	rc := wific.esp_wifi_get_max_tx_power(&p)
	return p, rc
}

func cWifiStaGetRSSI() (int, int32) {
	var r int32
	rc := wific.esp_wifi_sta_get_rssi(&r)
	return int(r), rc
}

func cWifiApplyScanDefaults() int32 {
	var params wific.wifi_scan_default_params_t
	params.scan_time.passive = 120
	return wific.esp_wifi_set_scan_parameters(&params)
}

func cWifiScanStart(ssid, bssid *uint8, channel uint8, showHidden, passive bool, minMs, maxMs uint32) int32 {
	var cfg wific.wifi_scan_config_t
	cfg.ssid = ssid
	cfg.bssid = bssid
	cfg.channel = channel
	cfg.show_hidden = showHidden
	if passive {
		cfg.scan_type = wific.WIFI_SCAN_TYPE_PASSIVE
		cfg.scan_time.passive = maxMs
	} else {
		cfg.scan_type = wific.WIFI_SCAN_TYPE_ACTIVE
		cfg.scan_time.active.min = minMs
		cfg.scan_time.active.max = maxMs
	}
	return wific.esp_wifi_scan_start(&cfg, false)
}

func cWifiScanStop() int32 {
	return wific.esp_wifi_scan_stop()
}

func cWifiScanGetNum() (uint16, int32) {
	var n uint16
	rc := wific.esp_wifi_scan_get_ap_num(&n)
	return n, rc
}

func cWifiScanPopRecord() (ssid [33]byte, bssid [6]byte, channel, secChan uint8, rssi int8, auth uint32, cc [2]byte, rc int32) {
	var rec wific.wifi_ap_record_t
	rc = wific.esp_wifi_scan_get_ap_record(&rec)
	if rc != wific.ESP_OK {
		return ssid, bssid, channel, secChan, rssi, auth, cc, rc
	}
	ssid = rec.ssid
	bssid = rec.bssid
	channel = rec.primary
	secChan = uint8(rec.second)
	rssi = rec.rssi
	auth = uint32(rec.authmode)
	cc[0] = byte(rec.country.cc[0])
	cc[1] = byte(rec.country.cc[1])
	return ssid, bssid, channel, secChan, rssi, auth, cc, 0
}

func cWifiScanClear() {
	wific.esp_wifi_clear_ap_list()
}

func cWifiSetStaConfig(ssid []byte, pass []byte, bssid *[6]byte, channel uint8, authmode uint32, listenInterval uint16, retryCnt uint8) int32 {
	var cfg wific.wifi_config_t
	for i := 0; i < len(ssid) && i < 32; i++ {
		cfg.sta.ssid[i] = ssid[i]
	}
	for i := 0; i < len(pass) && i < 64; i++ {
		cfg.sta.password[i] = pass[i]
	}
	cfg.sta.scan_method = wific.WIFI_ALL_CHANNEL_SCAN
	if bssid != nil {
		cfg.sta.bssid_set = true
		cfg.sta.bssid = *bssid
	}
	cfg.sta.channel = channel
	cfg.sta.listen_interval = listenInterval
	cfg.sta.sort_method = wific.WIFI_CONNECT_AP_BY_SIGNAL
	cfg.sta.threshold.rssi = -99
	cfg.sta.threshold.authmode = wific.wifi_auth_mode_t(authmode)
	cfg.sta.pmf_cfg.capable = true
	cfg.sta.pmf_cfg.required = false
	cfg.sta.sae_pwe_h2e = wific.WPA3_SAE_PWE_BOTH
	cfg.sta.failure_retry_cnt = retryCnt

	if rc := wific.esp_wifi_set_config(wific.WIFI_IF_STA, &cfg); rc != wific.ESP_OK {
		return rc
	}

	var protos wific.wifi_protocols_t
	protos.ghz_2g = uint16(wific.WIFI_PROTOCOL_11B | wific.WIFI_PROTOCOL_11G | wific.WIFI_PROTOCOL_11N)
	protos.ghz_5g = 0
	wific.esp_wifi_set_protocols(wific.WIFI_IF_STA, &protos)
	return 0
}

func cWifiConnectNow() int32 {
	return wific.esp_wifi_connect_internal()
}

func cWifiDisconnectNow() int32 {
	return wific.esp_wifi_disconnect_internal()
}

func cWifiSetApConfig(ssid []byte, pass []byte, channel uint8, authmode uint32, hidden bool, maxConn uint8, beaconInterval uint16, dtimPeriod uint8) int32 {
	var cfg wific.wifi_config_t
	if len(ssid) > 0 {
		n := len(ssid)
		if n > 32 {
			n = 32
		}
		for i := 0; i < n; i++ {
			cfg.ap.ssid[i] = ssid[i]
		}
		cfg.ap.ssid_len = uint8(n)
	}
	for i := 0; i < len(pass) && i < 64; i++ {
		cfg.ap.password[i] = pass[i]
	}
	cfg.ap.channel = channel
	cfg.ap.authmode = wific.wifi_auth_mode_t(authmode)
	if hidden {
		cfg.ap.ssid_hidden = 1
	}
	cfg.ap.max_connection = maxConn
	cfg.ap.beacon_interval = beaconInterval
	cfg.ap.pairwise_cipher = wific.WIFI_CIPHER_TYPE_CCMP
	cfg.ap.ftm_responder = false
	cfg.ap.pmf_cfg.capable = true
	cfg.ap.pmf_cfg.required = authmode == uint32(wific.WIFI_AUTH_WPA3_PSK)
	cfg.ap.csa_count = 3
	cfg.ap.dtim_period = dtimPeriod

	if rc := wific.esp_wifi_set_config(wific.WIFI_IF_AP, &cfg); rc != wific.ESP_OK {
		return rc
	}

	var protos wific.wifi_protocols_t
	protos.ghz_2g = uint16(wific.WIFI_PROTOCOL_11B | wific.WIFI_PROTOCOL_11G | wific.WIFI_PROTOCOL_11N)
	protos.ghz_5g = 0
	wific.esp_wifi_set_protocols(wific.WIFI_IF_AP, &protos)
	return 0
}

func cWifiTx(ifx int32, buf unsafe.Pointer, n uint16) int32 {
	return wific.esp_wifi_internal_tx(wific.wifi_interface_t(ifx), buf, n)
}

func cWifiFreeRxBuf(eb unsafe.Pointer) {
	if eb != nil {
		wific.esp_wifi_internal_free_rx_buffer(eb)
	}
}

func cUnpackStaConnected(data unsafe.Pointer) (ssid string, bssid [6]byte, channel uint8, auth AuthMode, aid uint16) {
	ev := (*wific.wifi_event_sta_connected_t)(data)
	n := int(ev.ssid_len)
	if n > 32 {
		n = 32
	}
	rawSSID := ev.ssid
	return string(rawSSID[:n]), ev.bssid, ev.channel, AuthMode(ev.authmode), ev.aid
}

func cUnpackStaDisconnected(data unsafe.Pointer) (ssid string, bssid [6]byte, reason uint8, rssi int8) {
	ev := (*wific.wifi_event_sta_disconnected_t)(data)
	n := int(ev.ssid_len)
	if n > 32 {
		n = 32
	}
	rawSSID := ev.ssid
	return string(rawSSID[:n]), ev.bssid, ev.reason, ev.rssi
}

func cUnpackApStaConnected(data unsafe.Pointer) (mac [6]byte, aid uint8) {
	ev := (*wific.wifi_event_ap_staconnected_t)(data)
	return ev.mac, ev.aid
}

func cUnpackApStaDisconnected(data unsafe.Pointer) (mac [6]byte, aid uint8, reason uint16) {
	ev := (*wific.wifi_event_ap_stadisconnected_t)(data)
	return ev.mac, ev.aid, ev.reason
}
