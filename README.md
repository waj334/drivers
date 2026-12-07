# SiGo Drivers (`pkg.si-go.dev/drivers`)

Peripheral, radio, display, security, USB, and inter-processor communication drivers for [SiGo](https://github.com/waj334/sigo), built on the portable HAL interfaces in [`pkg.si-go.dev/chip`](https://github.com/waj334/chip).

## Supported Drivers

### Wireless (Wi-Fi & Bluetooth)

| Package | Device | Bus / Target | Description |
| --- | --- | --- | --- |
| [`cypress/cyw4343w/wifi`](cypress/cyw4343w/wifi) | Infineon / Cypress CYW4343W & CYW43439 (RM2) | SDIO (`SDIOBus`) or PIO half-duplex gSPI (`SPIBus`) | 2.4 GHz 802.11b/g/n Wi-Fi station & AP driver implementing `net.NetDevice` (Pico W, Pico 2 W, Plasma 2350 W, Arduino GIGA R1 WiFi) |
| [`cypress/cyw4343w/bluetooth`](cypress/cyw4343w/bluetooth) | Infineon / Cypress CYW4343W & CYW43439 | UART (H4 HCI) | Bluetooth core power-up, `.hcd` firmware patch download, and standard H4 HCI packet transport |
| [`espressif/esp32/wifi`](espressif/esp32/wifi) | Espressif ESP32-C3 integrated radio | On-chip RF/MAC (`esp32c3`) | 2.4 GHz 802.11b/g/n Wi-Fi driver (Station WPA/WPA2/WPA3, SoftAP, AP+STA, active/passive scan, power save, and `net.NetDevice` lwIP integration) |
| [`microchip/winc`](microchip/winc) | Microchip ATWINC1500 | SPI | 2.4 GHz 802.11b/g/n Wi-Fi controller driver with raw 802.3 Ethernet bypass mode (`net.NetDevice`) |

### Security & Cryptographic Elements

| Package | Device | Bus / Interface | Description |
| --- | --- | --- | --- |
| [`microchip/cryptoauth`](microchip/cryptoauth) | Microchip CryptoAuthentication family | Transport-agnostic | Command/response framing, status codes, and CRC-16 (`SoftwareCRC` or hardware `hal/crc`) |
| [`microchip/cryptoauth/atecc608`](microchip/cryptoauth/atecc608) | Microchip ATECC608A / ATECC608B / ATECC608C | `cryptoauth.Transport` | P-256 key generation, ECDSA sign/verify, ECDH, SHA-256, AES, hardware RNG, and config/data zone management |
| [`microchip/cryptoauth/i2c`](microchip/cryptoauth/i2c) | CryptoAuthentication I2C devices | `hal/i2c` | I2C wake, command transmit, polling, and idle/sleep transport |
| [`microchip/cryptoauth/host`](microchip/cryptoauth/host) | CryptoAuthentication host helpers | Generic over `hal/hash` | Host-side `TempKey` tracking (`Nonce`, `GenDig`), write/priv-write authorization MACs, and encrypted IO helpers |
| [`microchip/cryptoauth/jwt`](microchip/cryptoauth/jwt) | ATECC608A/B/C | `atecc608` | Allocation-free ES256 JSON Web Token (JWT / JWS) formatting, signing, and verification |
| [`microchip/cryptoauth/tlsadapter`](microchip/cryptoauth/tlsadapter) | ATECC608A/B/C | `crypto/tls` (`baremetal`) | Hardware mTLS client key (`tls.Signer`), P-256 ECDSA/ECDH offload (`tls.CryptoProvider`), and TRNG entropy adapter |

### Displays, Touch & Graphics

| Package | Device | Bus / Peripheral | Description |
| --- | --- | --- | --- |
| [`arduino/giga/display`](arduino/giga/display) | Arduino GIGA Display Shield (480×800 IVO panel) | MIPI-DSI & LTDC (`stm32h7x7`) | 480×800 60 Hz DSI/LTDC panel initialization, timing, and framebuffer scanout |
| [`goodix/gt911`](goodix/gt911) | Goodix GT911 | `hal/i2c` + `hal/pin` | Capacitive multi-touch controller driver with configuration verification and touch-point readout |
| [`core/display`](core/display) | Generic framebuffer | Software / DMA2D / LTDC | Framebuffer surface descriptors and pixel-format metadata |
| [`core/primitives`](core/primitives) | Generic 2D geometry | Pure Go | Generic `Point`, `Size`, and `Rect` primitives over integer and floating-point coordinates |
| [`core/primitives/color`](core/primitives/color) | Packed pixel colors | Pure Go (ISR-safe) | Allocation-free RGBA color type and conversions for `ARGB8888`, `RGB888`, `RGB565`, `ARGB1555`, and `ARGB4444` |

### USB, Bootloaders & Inter-Processor Communication

| Package | Function | Interface | Description |
| --- | --- | --- | --- |
| [`usb/cdc`](usb/cdc) | USB CDC-ACM serial | `hal/usb` | USB Communications Device Class virtual COM port (`io.ReadWriter`) |
| [`arduino/bootloader`](arduino/bootloader) | 1200-baud touch reset | `usb/cdc` | Host-triggered 1200-baud DTR touch handler to enter SAM-BA (BOSSA), DFU, or Adafruit UF2 bootloaders |
| [`ipc`](ipc) | Asymmetric multiprocessing (AMP) IPC | Shared SRAM + `hal/ipc` doorbell | Lock-free single-producer/single-consumer shared-memory `Channel` and `DuplexChannel` across heterogeneous or homogeneous MCU cores |
