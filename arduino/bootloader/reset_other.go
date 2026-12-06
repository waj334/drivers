//go:build !cortexm && !rp2350

package bootloader

func clearBootloaderMagic(_ uint32) {}

// ResetToBootloader is a no-op stub on non-Cortex-M targets unless overridden via Config.ResetFunc.
func ResetToBootloader(_ uint32) {}
