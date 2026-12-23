//go:build esp32 && !psram

package radio

// On ESP32 without PSRAM, the main sbrk heap in SRAM1 is also internal
// DMA-capable DRAM, so internal allocations can safely fall back to it if the
// dedicated SRAM2 internal-heap arena is full.
const internalFallbackToMainHeap = true
