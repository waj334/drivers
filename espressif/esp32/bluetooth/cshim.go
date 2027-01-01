//go:build esp32c3 || esp32s3

package bluetooth

import (
	btc "C/./bt_headers.h"
	"unsafe"

	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

// 40 MHz main XTAL / 1250 = 32,000 Hz BLE LP clock -> (1_000_000 << 19) / 32_000 = 16,384,000.
const (
	sigoBtLpCycleUsFrac = 19
	sigoBtCritMax       = 8
)

var (
	sigoBtLpCycleUs uint32 = (1_000_000 << sigoBtLpCycleUsFrac) / 32_000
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

func sigoBtInterruptAlloc(_ int32, intrSource int32, handler, arg unsafe.Pointer, retHandle *unsafe.Pointer) int32 {
	if retHandle != nil {
		*retHandle = unsafe.Pointer(uintptr(intrSource))
	}
	sigoBtSetISR(intrSource, handler, arg)
	return 0
}

func sigoBtInterruptFree(_ unsafe.Pointer) int32 { return 0 }
func sigoBtInterruptOn(_ int32) int32            { return 0 }
func sigoBtInterruptOff(_ int32) int32           { return 0 }

//sigo:section .iram1
func sigoBtSemphrTakeFromISR(semphr unsafe.Pointer, hptw *bool) int32 {
	if hptw != nil {
		*hptw = false
	}
	return radio.OsiSemphrTakeFromISR(semphr)
}

//sigo:section .iram1
func sigoBtSemphrGiveFromISR(semphr unsafe.Pointer, hptw *bool) int32 {
	if hptw != nil {
		*hptw = false
	}
	return radio.OsiSemphrGiveFromISR(semphr)
}

//sigo:section .iram1
func sigoBtQueueSendFromISR(queue, item, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*bool)(hptw) = false
	}
	return radio.OsiQueueSendFromISR(queue, item)
}

//sigo:section .iram1
func sigoBtQueueRecvFromISR(queue, item, hptw unsafe.Pointer) int32 {
	if hptw != nil {
		*(*bool)(hptw) = false
	}
	return radio.OsiQueueRecvFromISR(queue, item)
}

//sigo:section .iram1
func sigoBtMalloc(size uint32) unsafe.Pointer {
	return radio.OsiMalloc(uintptr(size))
}

func sigoBtReadEfuseMac(mac unsafe.Pointer) int32 {
	return radio.OsiReadMac(mac, 2)
}

func sigoBtSrand(_ uint32) {}

//sigo:section .iram1
func sigoBtRand() int32 {
	return int32(radio.RandomU32())
}

//sigo:section .iram1
func sigoBtLpcycles2Hus(cycles, errorCorr uint32) uint32 {
	lp := sigoBtLpCycleUs
	if lp == 0 {
		lp = 1
	}
	corr := (*uint32)(unsafe.Pointer(uintptr(errorCorr)))
	var local uint64
	if corr != nil {
		local = uint64(*corr)
	}
	res := uint64(lp) * uint64(cycles) * 2
	local += res
	res = local >> sigoBtLpCycleUsFrac
	local -= res << sigoBtLpCycleUsFrac
	if corr != nil {
		*corr = uint32(local)
	}
	return uint32(res)
}

//sigo:section .iram1
func sigoBtHus2Lpcycles(hus uint32) uint32 {
	lp := uint64(sigoBtLpCycleUs)
	if lp == 0 {
		lp = 1
	}
	cycles := (uint64(hus) << sigoBtLpCycleUsFrac) / lp
	return uint32(cycles >> 1)
}

//sigo:section .iram1
func sigoBtSleepCheckDuration(_ int32) int32 { return 0 }

func sigoBtSleepEnterPhase1(_ int32) {}
func sigoBtNoopVoid()                {}
func sigoBtCoexWifiSleepSet(_ int32) {}

func sigoBtCoexRegBtdmCb(callback unsafe.Pointer) int32 {
	return btc.coex_schm_register_callback(btc.COEX_SCHM_CALLBACK_TYPE_BT, callback)
}

func sigoBtEtsBackupDmaCopy(reg, memAddr, num uint32, toMem int32) {
	btc.ets_backup_dma_copy(reg, memAddr, num, toMem != 0)
}

func sigoBtRomTableReady() {
	btc.ble_base_funcs_reset()
	btc.ble_42_adv_funcs_reset()
	btc.ble_ext_adv_funcs_reset()
	btc.ble_dtm_funcs_reset()
	btc.ble_scan_funcs_reset()
	btc.ble_ext_scan_funcs_reset()
	btc.ble_enc_funcs_reset()
	btc.ble_init_funcs_reset()
	btc.ble_con_funcs_reset()
}

func sigoBtCoexWakeupReq() bool { return false }

//sigo:section .iram1
func sigoBtGetTimeUs() uint64 {
	return uint64(radio.TimerGetTimeUs())
}

func initBtdmOsiFuncs() {
	f := &sigoBtdmOsiFuncs
	f.magic = 0xfadebead
	f.version = 0x0001000B
	f.interrupt_alloc = sigoBtInterruptAlloc
	f.interrupt_free = sigoBtInterruptFree
	f.interrupt_handler_set = sigoBtSetISR
	f.interrupt_disable = sigoBtIntDisable
	f.interrupt_restore = sigoBtIntRestore
	f.task_yield = radio.OsiTaskYield
	f.task_yield_from_isr = radio.OsiTaskYieldFromISR
	f.semphr_create = radio.OsiSemphrCreate
	f.semphr_delete = radio.OsiSemphrDelete
	f.semphr_take_from_isr = sigoBtSemphrTakeFromISR
	f.semphr_give_from_isr = sigoBtSemphrGiveFromISR
	f.semphr_take = radio.OsiSemphrTake
	f.semphr_give = radio.OsiSemphrGive
	f.mutex_create = radio.OsiMutexCreate
	f.mutex_delete = radio.OsiMutexDelete
	f.mutex_lock = radio.OsiMutexLock
	f.mutex_unlock = radio.OsiMutexUnlock
	f.queue_create = radio.OsiQueueCreate
	f.queue_delete = radio.OsiQueueDelete
	f.queue_send = radio.OsiQueueSend
	f.queue_send_from_isr = sigoBtQueueSendFromISR
	f.queue_recv = radio.OsiQueueRecv
	f.queue_recv_from_isr = sigoBtQueueRecvFromISR
	f.task_create = radio.OsiTaskCreatePinned
	f.task_delete = radio.OsiTaskDelete
	f.is_in_isr = radio.OsiIsInISR
	f.cause_sw_intr_to_core = nil
	f.malloc = sigoBtMalloc
	f.malloc_internal = sigoBtMalloc
	f.free = radio.OsiFree
	f.read_efuse_mac = sigoBtReadEfuseMac
	f.srand = sigoBtSrand
	f.rand = sigoBtRand
	f.btdm_lpcycles_2_hus = sigoBtLpcycles2Hus
	f.btdm_hus_2_lpcycles = sigoBtHus2Lpcycles
	f.btdm_sleep_check_duration = sigoBtSleepCheckDuration
	f.btdm_sleep_enter_phase1 = sigoBtSleepEnterPhase1
	f.btdm_sleep_enter_phase2 = sigoBtNoopVoid
	f.btdm_sleep_exit_phase1 = sigoBtNoopVoid
	f.btdm_sleep_exit_phase2 = sigoBtNoopVoid
	f.btdm_sleep_exit_phase3 = sigoBtNoopVoid
	f.coex_wifi_sleep_set = sigoBtCoexWifiSleepSet
	f.coex_core_ble_conn_dyn_prio_get = btc.coex_core_ble_conn_dyn_prio_get
	f.coex_schm_register_btdm_callback = sigoBtCoexRegBtdmCb
	f.coex_schm_status_bit_set = btc.coex_schm_status_bit_set
	f.coex_schm_status_bit_clear = btc.coex_schm_status_bit_clear
	f.coex_schm_interval_get = btc.coex_schm_interval_get
	f.coex_schm_curr_period_get = btc.coex_schm_curr_period_get
	f.coex_schm_curr_phase_get = btc.coex_schm_curr_phase_get
	f.interrupt_on = sigoBtInterruptOn
	f.interrupt_off = sigoBtInterruptOff
	f.esp_hw_power_down = sigoBtNoopVoid
	f.esp_hw_power_up = sigoBtNoopVoid
	f.ets_backup_dma_copy = sigoBtEtsBackupDmaCopy
	f.malloc_retention = sigoBtMalloc
	f.ets_delay_us = btc.ets_delay_us
	f.btdm_rom_table_ready = sigoBtRomTableReady
	f.coex_bt_wakeup_request = sigoBtCoexWakeupReq
	f.coex_bt_wakeup_request_end = sigoBtNoopVoid
	f.get_time_us = sigoBtGetTimeUs
	f.assert_fn = sigoBtAssertFail

	sigoBtVhciCb.notify_host_send_available = sigoBtVhciSendAvail
	sigoBtVhciCb.notify_host_recv = sigoBtVhciRecv
}

func cBtInitAll(maxConn, txPwrIdx, txAnt, rxAnt uint8, dupListSz, dupRefreshS uint16, ccaThresh uint8) int32 {
	// 1. Configure 32 kHz BLE low-power clock derived from 40 MHz main XTAL (40e6 / 1250 = 32e3).
	sigoBtLpCycleUs = (1_000_000 << sigoBtLpCycleUsFrac) / 32_000
	if !btc.btdm_lpclk_select_src(0) || !btc.btdm_lpclk_set_div(1250) {
		return -10
	}

	// 2. Initialize BTDM ROM data & register OS adapter table.
	initBtdmOsiFuncs()
	btc.btdm_controller_rom_data_init()
	if rc := btc.btdm_osi_funcs_register(&sigoBtdmOsiFuncs); rc != 0 {
		return rc
	}

	// 3. Initialize shared Wi-Fi/BLE coexistence and sync LP clock interval.
	if rc := radio.CoexInit(); rc != 0 {
		return rc
	}
	btc.coex_update_lpclk_interval()

	// 4. Populate the BLE 5.0 controller configuration (package-level storage
	//    because btdm_controller_init retains the pointer).
	sigoBtCfg = btc.esp_bt_controller_config_t{}
	sigoBtCfg.version = btc.ESP_BT_CTRL_CONFIG_VERSION
	sigoBtCfg.controller_task_stack_size = 8192
	sigoBtCfg.controller_task_prio = 23
	sigoBtCfg.controller_task_run_cpu = 0
	sigoBtCfg.bluetooth_mode = uint8(btc.ESP_BT_MODE_BLE)
	sigoBtCfg.ble_max_act = maxConn
	sigoBtCfg.sleep_mode = btc.ESP_BT_SLEEP_MODE_NONE
	sigoBtCfg.sleep_clock = btc.ESP_BT_SLEEP_CLOCK_NONE
	sigoBtCfg.ble_st_acl_tx_buf_nb = 0
	sigoBtCfg.ble_hw_cca_check = 0
	sigoBtCfg.ble_adv_dup_filt_max = 30
	sigoBtCfg.coex_param_en = false
	sigoBtCfg.ce_len_type = 0
	sigoBtCfg.coex_use_hooks = false
	sigoBtCfg.hci_tl_type = btc.ESP_BT_CTRL_HCI_TL_VHCI
	sigoBtCfg.hci_tl_funcs = nil
	sigoBtCfg.txant_dft = txAnt
	sigoBtCfg.rxant_dft = rxAnt
	sigoBtCfg.txpwr_dft = txPwrIdx
	sigoBtCfg.cfg_mask = btc.CFG_MASK
	sigoBtCfg.scan_duplicate_mode = btc.SCAN_DUPLICATE_MODE_NORMAL_ADV_ONLY
	sigoBtCfg.scan_duplicate_type = 0
	sigoBtCfg.normal_adv_size = dupListSz
	sigoBtCfg.mesh_adv_size = 0
	sigoBtCfg.coex_phy_coded_tx_rx_time_limit = 0
	sigoBtCfg.hw_target_code = btc.BLE_HW_TARGET_CODE_CHIP_ECO0
	sigoBtCfg.slave_ce_len_min = btc.SLAVE_CE_LEN_MIN_DEFAULT
	sigoBtCfg.hw_recorrect_en = btc.AGC_RECORRECT_EN
	sigoBtCfg.cca_thresh = ccaThresh
	sigoBtCfg.dup_list_refresh_period = dupRefreshS
	sigoBtCfg.scan_backoff_upperlimitmax = 0
	sigoBtCfg.ble_50_feat_supp = true
	sigoBtCfg.ble_cca_mode = 0
	sigoBtCfg.ble_chan_ass_en = 0
	sigoBtCfg.ble_data_lenth_zero_aux = 0
	sigoBtCfg.ble_ping_en = 0
	sigoBtCfg.ble_llcp_disc_flag = 0
	sigoBtCfg.run_in_flash = false
	sigoBtCfg.dtm_en = true
	sigoBtCfg.enc_en = true
	sigoBtCfg.qa_test = false
	sigoBtCfg.connect_en = true
	sigoBtCfg.scan_en = true
	sigoBtCfg.ble_aa_check = true
	sigoBtCfg.adv_en = true
	sigoBtCfg.magic = btc.ESP_BT_CTRL_CONFIG_MAGIC_VAL

	if rc := btc.btdm_controller_init(&sigoBtCfg); rc != 0 {
		return rc
	}

	// 5. Enable coexistence, calibrate/enable shared 2.4 GHz PHY, configure
	//    BLE PTI table, enable BLE controller, and attach VHCI callbacks.
	radio.CoexEnable()
	radio.PhyEnable()
	btc.coex_pti_v2()
	btc.btdm_controller_enable(btc.ESP_BT_MODE_BLE)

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
