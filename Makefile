GO ?= go

ESP32S3_RADIO_BLOBS := $(wildcard \
	espressif/esp32/wifi/lib/esp32s3/*.a \
	espressif/esp32/bluetooth/lib/esp32s3/*.a \
	espressif/esp32/internal/radio/lib/esp32s3/*.a)

# Normalize Wi-Fi, Bluetooth and shared PHY/coexistence archives in place.
# The conversion is idempotent and retains the LLVM 23 relocation encoding.
.PHONY: patch-esp32s3-blobs
patch-esp32s3-blobs:
	@set -eu; \
	patcher_dir=$$(mktemp -d); \
	trap 'rm -rf "$$patcher_dir"' EXIT; \
	$(GO) build -o "$$patcher_dir/normalize-xtensa" ./espressif/esp32/internal/radio/tools; \
	for blob in $(ESP32S3_RADIO_BLOBS); do \
		"$$patcher_dir/normalize-xtensa" "$$blob" "$$blob"; \
	done
