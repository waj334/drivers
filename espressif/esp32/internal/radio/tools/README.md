# ESP32-S3 archive relocation normalization

The checked-in ESP32-S3 archives have been normalized for the unmodified
Espressif LLVM 23 linker at `f569a1cc015130bf8d3f2a9a24a71b1dba653f70`.
This replaces SiGo's linker patch `01ab3a129600b3e8bc787c8b401b2c3875e4b200`.
The ESP32-C3 archives are unchanged.

GNU Xtensa's legacy `R_XTENSA_32` relocations compute `S + A + *loc`, even
though they are in ELF RELA sections. The older Espressif LLD fork instead
computes `S + A`. The Go tool in this directory folds the existing 32-bit word into
the explicit addend and clears that word. It also removes relaxation hints
(`ASM_EXPAND`, `DIFF`, `PDIFF`, `NDIFF`, and `NONE` records), because this
linker does not relax instructions and its handling of these markers can
crash. Their target bytes remain unchanged. These converted archives are
only for static linking without relaxation.

All object sizes, section offsets, symbol indices, archive member offsets,
and archive symbol indices are preserved. Relocation records are compacted
within their existing sections. Conversion is idempotent, uses only Go's
standard library, rejects unsupported object formats, and replaces output
files atomically after validating the entire input.

## Reproduce

From the drivers repository root, patch all affected ESP32-S3 Wi-Fi, Bluetooth,
and shared PHY/coexistence archives in place:

```sh
make patch-esp32s3-blobs
```

The target builds the Go converter once in a temporary directory and runs it
on all 13 archives. It is safe to rerun after updating the vendor blobs.

`normalization.json` records each original and converted SHA-256, relocation
counts, and the driver commit containing the unmodified inputs. From the
drivers repository root, for each archive path in that file:

```sh
git show ae05de8596e3004b9660daae68c61d49b6fafba4:espressif/esp32/wifi/lib/esp32s3/libnet80211.a > /tmp/libnet80211-original.a
go run ./espressif/esp32/internal/radio/tools /tmp/libnet80211-original.a /tmp/libnet80211-normalized.a
sha256sum /tmp/libnet80211-normalized.a
```

The default retains relocation number 1, which this LLVM 23 fork already
interprets as a true RELA absolute relocation. This is deliberately different
from the new Xtensa ABI's `R_XTENSA_32_ABS` (64): this older linker does not
recognize 64. `--abs32` emits 64 for a future toolchain that supports the new
ABI. It can also convert these already-normalized archives. A future toolchain
must also emit the new relocation from its compiler/assembler; changing the
blobs alone does not update compiler-produced objects.

The approach follows the [LLVM discussion about patching existing blobs](https://discourse.llvm.org/t/rfc-add-xtensa-support-to-lld-elf-static-linking-for-embedded-targets/91608/15).
The [LLD proposal](https://github.com/llvm/llvm-project/pull/202926) describes
the new relocation and rejection of the legacy encoding.

## Validation

```sh
go test ./espressif/esp32/internal/radio/tools
# Include an actual linked-address assertion using the unpatched Xtensa linker:
XTENSA_LLD=/path/to/ld.lld go test ./espressif/esp32/internal/radio/tools
# Also reproduce all 13 archives from original blobs saved under their repository paths:
XTENSA_ORIGINAL_ARCHIVES=/path/to/originals go test ./espressif/esp32/internal/radio/tools
```

The converted archives contain 357 objects. Conversion folds 121,352 nonzero
addends out of 179,082 absolute relocations and removes 74,545 markers. All
13 archives pass a second conversion without changing any bytes.

The combined Nano ESP32 Wi-Fi/BLE test links with the unpatched linker.
Using identical compiled objects and linker scripts, all six firmware load
segments are byte-for-byte identical to the original archives linked with
SiGo's patched linker, including segment addresses, memory sizes, and flags.
The original archives still crash the unpatched linker, providing a control.

On the Arduino Nano ESP32 paired with the Pimoroni Plasma 2350 W, the converted
firmware also passes WPA2 association, DHCP, 30 TCP and 30 UDP echo round trips
with zero failures, and BLE discovery while advertising remains active.

When publishing this change, update the consuming application's drivers module
version along with removing the SiGo linker patch. An application still pinned
to the original archives needs the patched linker; the local drivers workspace
already uses the converted copies.
