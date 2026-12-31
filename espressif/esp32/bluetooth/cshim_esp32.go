//go:build esp32

package bluetooth

import (
	btc "c/./bt_headers.h"
	"unsafe"

	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

// 40 MHz main XTAL / 80 (div = 40*2 - 1 = 79) = 500 kHz LP clock (2 us/cycle).
const (
	sigoBtLpCycleUsFrac = 19
	sigoBtLpCycleUs     = uint32(2 << sigoBtLpCycleUsFrac)
	sigoBtCritMax       = 8
)

var (
	sigoBtCritDepth uint32
	sigoBtCritState [sigoBtCritMax]uint32

	sigoBtdmOsiFuncs btc.sigo_btdm_osi_funcs_t
	sigoBtVhciCb     btc.sigo_bt_vhci_host_cb_t
	sigoBtCfg        btc.esp_bt_controller_config_t
)

//sigo:section .iram1
func sigoBtIntDisable() {
	st := radio.Lock()
	d := sigoBtCritDepth
	if d >= sigoBtCritMax {
		d = sigoBtCritMax - 1
	} else {
		sigoBtCritState[d] = st
	}
	sigoBtCritDepth++
}

//sigo:section .iram1
func sigoBtIntRestore() {
	if sigoBtCritDepth > 0 {
		sigoBtCritDepth--
		d := sigoBtCritDepth
		if d >= sigoBtCritMax {
			d = sigoBtCritMax - 1
		}
		radio.Unlock(sigoBtCritState[d])
	}
}

func sigoBtSetISRWrap(n int32, f, arg unsafe.Pointer) unsafe.Pointer {
	sigoBtSetISR(n, f, arg)
	return nil
}

func sigoBtIntsOn(_ uint32) {}

//sigo:section .iram1
func sigoBtSemphrTakeFromISR(semphr, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return radio.OsiSemphrTakeFromISR(semphr)
}

//sigo:section .iram1
func sigoBtSemphrGiveFromISR(semphr, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return radio.OsiSemphrGiveFromISR(semphr)
}

//sigo:section .iram1
func sigoBtQueueSendFromISR(queue, item, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return radio.OsiQueueSendFromISR(queue, item)
}

//sigo:section .iram1
func sigoBtQueueRecvFromISR(queue, item, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*int32)(hptw) = 0
	}
	return radio.OsiQueueRecvFromISR(queue, item)
}

func sigoBtReadEfuseMac(mac *uint8) int32 {
	return radio.OsiReadMac(unsafe.Pointer(mac), 2)
}

func sigoBtSrand(_ uint32) {}

//sigo:section .iram1
func sigoBtRand() int32 {
	return int32(radio.RandomU32())
}

//sigo:section .iram1
func sigoBtLpcycles2Us(cycles, _ uint32) uint32 {
	us := uint64(cycles) * uint64(sigoBtLpCycleUs)
	return uint32((us + (1 << (sigoBtLpCycleUsFrac - 1))) >> sigoBtLpCycleUsFrac)
}

//sigo:section .iram1
func sigoBtUs2Lpcycles(us uint32) uint32 {
	return uint32((uint64(us) << sigoBtLpCycleUsFrac) / uint64(sigoBtLpCycleUs))
}

//sigo:section .iram1
func sigoBtSleepCheckDuration(_ *uint32) bool { return false }

func sigoBtSleepEnterPhase1(_ uint32) {}
func sigoBtNoopVoid()                 {}
func sigoBtCoexWakeupReq() bool       { return false }

func sigoBtCoexRegBtdmCb(callback unsafe.Pointer) int32 {
	return btc.coex_schm_register_callback(btc.COEX_SCHM_CALLBACK_TYPE_BT, callback)
}

func sigoBtCoexRegWifiChCb(cb unsafe.Pointer) int32 {
	return btc.coex_register_wifi_channel_change_callback(cb)
}

func sigoBtCoexVersionGet(major, minor, patch *uint32) int32 {
	var ver btc.coex_version_t
	rc := btc.coex_version_get_value(&ver)
	if major != nil {
		*major = uint32(ver.major)
	}
	if minor != nil {
		*minor = uint32(ver.minor)
	}
	if patch != nil {
		*patch = uint32(ver.patch)
	}
	return rc
}

func sigoBtPatchApply() {
	btc.config_btdm_funcs_reset()
	btc.config_ble_funcs_reset()
}

func initBtdmOsiFuncs() {
	f := &sigoBtdmOsiFuncs
	f._version = 0x00010005
	f._set_isr = sigoBtSetISRWrap
	f._ints_on = sigoBtIntsOn
	f._interrupt_disable = sigoBtIntDisable
	f._interrupt_restore = sigoBtIntRestore
	f._task_yield = radio.OsiTaskYield
	f._task_yield_from_isr = radio.OsiTaskYieldFromISR
	f._semphr_create = radio.OsiSemphrCreate
	f._semphr_delete = radio.OsiSemphrDelete
	f._semphr_take_from_isr = sigoBtSemphrTakeFromISR
	f._semphr_give_from_isr = sigoBtSemphrGiveFromISR
	f._semphr_take = radio.OsiSemphrTake
	f._semphr_give = radio.OsiSemphrGive
	f._mutex_create = radio.OsiMutexCreate
	f._mutex_delete = radio.OsiMutexDelete
	f._mutex_lock = radio.OsiMutexLock
	f._mutex_unlock = radio.OsiMutexUnlock
	f._queue_create = radio.OsiQueueCreate
	f._queue_delete = radio.OsiQueueDelete
	f._queue_send = radio.OsiQueueSend
	f._queue_send_from_isr = sigoBtQueueSendFromISR
	f._queue_recv = radio.OsiQueueRecv
	f._queue_recv_from_isr = sigoBtQueueRecvFromISR
	f._task_create = radio.OsiTaskCreatePinned
	f._task_delete = radio.OsiTaskDelete
	f._is_in_isr = radio.OsiIsFromISR
	f._cause_sw_intr_to_core = sigoBtCauseSwIntr
	f._malloc = radio.OsiMalloc
	f._malloc_internal = radio.OsiMallocInternal
	f._free = radio.OsiFree
	f._read_efuse_mac = sigoBtReadEfuseMac
	f._srand = sigoBtSrand
	f._rand = sigoBtRand
	f._btdm_lpcycles_2_us = sigoBtLpcycles2Us
	f._btdm_us_2_lpcycles = sigoBtUs2Lpcycles
	f._btdm_sleep_check_duration = sigoBtSleepCheckDuration
	f._btdm_sleep_enter_phase1 = sigoBtSleepEnterPhase1
	f._btdm_sleep_enter_phase2 = sigoBtNoopVoid
	f._btdm_sleep_exit_phase1 = sigoBtNoopVoid
	f._btdm_sleep_exit_phase2 = sigoBtNoopVoid
	f._btdm_sleep_exit_phase3 = sigoBtNoopVoid
	f._coex_bt_wakeup_request = sigoBtCoexWakeupReq
	f._coex_bt_wakeup_request_end = sigoBtNoopVoid
	f._coex_bt_request = btc.coex_bt_request
	f._coex_bt_release = btc.coex_bt_release
	f._coex_register_bt_cb = btc.coex_register_bt_cb
	f._coex_bb_reset_lock = btc.coex_bb_reset_lock
	f._coex_bb_reset_unlock = btc.coex_bb_reset_unlock
	f._coex_schm_register_btdm_callback = sigoBtCoexRegBtdmCb
	f._coex_schm_status_bit_clear = btc.coex_schm_status_bit_clear
	f._coex_schm_status_bit_set = btc.coex_schm_status_bit_set
	f._coex_schm_interval_get = btc.coex_schm_interval_get
	f._coex_schm_curr_period_get = btc.coex_schm_curr_period_get
	f._coex_schm_curr_phase_get = btc.coex_schm_curr_phase_get
	f._coex_wifi_channel_get = btc.coex_wifi_channel_get
	f._coex_register_wifi_channel_change_callback = sigoBtCoexRegWifiChCb
	f._set_isr_l3 = sigoBtSetISRWrap
	f._interrupt_l3_disable = sigoBtIntDisable
	f._interrupt_l3_restore = sigoBtIntRestore
	f._customer_queue_create = nil
	f._coex_version_get = sigoBtCoexVersionGet
	f._patch_apply = sigoBtPatchApply
	f._magic = 0xFADEBEAD

	sigoBtVhciCb.notify_host_send_available = sigoBtVhciSendAvail
	sigoBtVhciCb.notify_host_recv = sigoBtVhciRecv
}

func sigoBtdmMemInit() {
	// Copy BTDM ROM initialized .data section into reserved SRAM2.
	btc.memcpy(
		unsafe.Pointer(uintptr(btc.SOC_MEM_BT_DATA_START)),
		unsafe.Pointer(uintptr(btc._data_start_btdm_rom)),
		uintptr(btc.SOC_MEM_BT_DATA_END-btc.SOC_MEM_BT_DATA_START),
	)
	// Clear BLE + BTDM0/1 exchange memory, BTDM .bss, and misc BTDM regions.
	// We run ESP_BT_MODE_BLE only; 0x3FFB_2730..0x3FFB_8000 (unused BR/EDR EM)
	// holds BOOTSTACK on ESP32 and must not be zeroed.
	btc.memset(unsafe.Pointer(uintptr(btc.SOC_MEM_BT_EM_START)), 0, uintptr(btc.SOC_MEM_BT_EM_BTDM1_END-btc.SOC_MEM_BT_EM_START))
	btc.memset(unsafe.Pointer(uintptr(btc.SOC_MEM_BT_BSS_START)), 0, uintptr(btc.SOC_MEM_BT_BSS_END-btc.SOC_MEM_BT_BSS_START))
	btc.memset(unsafe.Pointer(uintptr(btc.SOC_MEM_BT_MISC_START)), 0, uintptr(btc.SOC_MEM_BT_MISC_END-btc.SOC_MEM_BT_MISC_START))
}

func cBtInitAll(maxConn, txPwrIdx, txAnt, rxAnt uint8, dupListSz, dupRefreshS uint16, ccaThresh uint8) int32 {
	_ = txPwrIdx
	_ = txAnt
	_ = rxAnt
	_ = ccaThresh

	// 1. Initialize BTDM ROM .data and zero BTDM .bss/EM regions in SRAM2.
	sigoBtdmMemInit()

	// 2. Register ESP32 BTDM OS adapter table.
	initBtdmOsiFuncs()
	if rc := btc.btdm_osi_funcs_register(&sigoBtdmOsiFuncs); rc != 0 {
		return rc
	}

	// 3. Initialize shared Wi-Fi/BLE coexistence and program BTDM LP clock
	//    (40 MHz main XTAL / 80 = 500 kHz, matching ESP-IDF esp32/bt.c).
	if rc := radio.CoexInit(); rc != 0 {
		return rc
	}
	btc.btdm_lpclk_select_src(0)
	btc.btdm_lpclk_set_div(79)
	btc.coex_update_lpclk_interval()
	btc.btdm_controller_set_sleep_mode(0)

	// 4. Populate ESP32 BLE controller configuration (package-level lifetime).
	if maxConn < 1 {
		maxConn = 1
	} else if maxConn > btc.BTDM_CONTROLLER_BLE_MAX_CONN_LIMIT {
		maxConn = btc.BTDM_CONTROLLER_BLE_MAX_CONN_LIMIT
	}
	sigoBtCfg = btc.esp_bt_controller_config_t{}
	sigoBtCfg.controller_task_stack_size = 8192
	sigoBtCfg.controller_task_prio = 23
	sigoBtCfg.hci_uart_no = btc.BT_HCI_UART_NO_DEFAULT
	sigoBtCfg.hci_uart_baudrate = btc.BT_HCI_UART_BAUDRATE_DEFAULT
	sigoBtCfg.scan_duplicate_mode = btc.SCAN_DUPLICATE_MODE_NORMAL_ADV_ONLY
	sigoBtCfg.scan_duplicate_type = 0
	sigoBtCfg.normal_adv_size = dupListSz
	sigoBtCfg.mesh_adv_size = 0
	sigoBtCfg.send_adv_reserved_size = btc.SCAN_SEND_ADV_RESERVED_SIZE
	sigoBtCfg.controller_debug_flag = 0
	sigoBtCfg.mode = uint8(btc.ESP_BT_MODE_BLE)
	sigoBtCfg.ble_max_conn = maxConn
	sigoBtCfg.bt_max_acl_conn = 0
	sigoBtCfg.bt_sco_datapath = 0
	sigoBtCfg.auto_latency = false
	sigoBtCfg.bt_legacy_auth_vs_evt = false
	sigoBtCfg.bt_max_sync_conn = 0
	sigoBtCfg.ble_sca = btc.ESP_BLE_SCA_250PPM
	sigoBtCfg.pcm_role = 0
	sigoBtCfg.pcm_polar = 0
	sigoBtCfg.pcm_fsyncshp = 0
	sigoBtCfg.hli = false
	sigoBtCfg.enc_key_sz_min = 7
	sigoBtCfg.dup_list_refresh_period = dupRefreshS
	sigoBtCfg.ble_scan_backoff = false
	sigoBtCfg.ble_llcp_disc_flag = 0
	sigoBtCfg.ble_aa_check = false
	sigoBtCfg.ble_chan_ass_en = 1
	sigoBtCfg.ble_ping_en = 1
	sigoBtCfg.magic = btc.ESP_BT_CONTROLLER_CONFIG_MAGIC_VAL

	// 5. Initialize BTDM controller (VHCI + BLE-only config mask), enable
	//    coexistence & RF PHY, run phase-2 RF/BB init, and enable BLE.
	const cfgMask uint32 = (1 << 3) | (1 << 4)
	if rc := btc.btdm_controller_init(cfgMask, &sigoBtCfg); rc != 0 {
		return rc
	}

	radio.CoexEnable()
	radio.PhyEnable()
	btc.sdk_config_set_bt_pll_track_enable(true)
	btc.btdm_rf_bb_init_phase2()
	btc.coex_bt_high_prio()
	if rc := btc.btdm_controller_enable(btc.ESP_BT_MODE_BLE); rc != 0 {
		btc.btdm_controller_deinit()
		radio.PhyDisable()
		return rc
	}

	if rc := btc.API_vhci_host_register_callback(&sigoBtVhciCb); rc != 0 {
		btc.btdm_controller_disable()
		btc.btdm_controller_deinit()
		radio.PhyDisable()
		return rc
	}

	return 0
}

func cBtDeinitAll() {
	btc.btdm_controller_disable()
	btc.btdm_controller_deinit()
	radio.PhyDisable()
}

func cBtVhciCanSend() bool {
	return btc.API_vhci_host_check_send_available()
}

func cBtVhciSend(pkt []byte) {
	if len(pkt) == 0 {
		return
	}
	btc.API_vhci_host_send_packet(&pkt[0], uint16(len(pkt)))
}
