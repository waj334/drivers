# SiGo Drivers (`pkg.si-go.dev/drivers`)

Peripheral, radio, display, security, USB, and inter-processor communication drivers for [SiGo](https://github.com/waj334/sigo), built on the portable HAL interfaces in [`pkg.si-go.dev/chip`](https://github.com/waj334/chip).

## Supported Drivers

### Wireless (Wi-Fi, Bluetooth, 802.15.4, Thread, Zigbee, ANT, ESB & NFC-A)

| Package | Device | Bus / Target | Description |
| --- | --- | --- | --- |
| [`cypress/cyw4343w/wifi`](cypress/cyw4343w/wifi) | Infineon / Cypress CYW4343W & CYW43439 (RM2) | SDIO (`SDIOBus`) or PIO half-duplex gSPI (`SPIBus`) | 2.4 GHz 802.11b/g/n Wi-Fi station & AP driver implementing `device.NetDevice`, plus zero-alloc `BluetoothBus` shared-bus H4 HCI transport for CYW43439 (Pico W, Pico 2 W, Plasma 2350 W, Arduino GIGA R1 WiFi) |
| [`cypress/cyw4343w/bluetooth`](cypress/cyw4343w/bluetooth) | Infineon / Cypress CYW4343W & CYW43439 | UART or shared gSPI/SDIO (`wifi.BluetoothBus`) | Bluetooth core power-up, `.hcd` firmware patch download, and standard H4 HCI packet transport |
| [`espressif/esp32/wifi`](espressif/esp32/wifi) | Espressif ESP32-C3 / ESP32-S2 / ESP32-S3 integrated radio | On-chip RF/MAC (`esp32c3`, `esp32s2`, `esp32s3`) | 2.4 GHz 802.11b/g/n Wi-Fi driver (Station WPA/WPA2/WPA3, SoftAP, AP+STA, active/passive scan, power save, concurrent BLE coexistence, and `device.NetDevice` lwIP integration) |
| [`espressif/esp32/bluetooth`](espressif/esp32/bluetooth) | Espressif ESP32-C3 / ESP32-S3 integrated radio | On-chip VHCI / RF (`esp32c3`, `esp32s3`) | Bluetooth Low Energy 5.0 H4 HCI controller driver with BLE advertising/scanning helpers and concurrent 2.4 GHz Wi-Fi coexistence |
| [`microchip/winc`](microchip/winc) | Microchip ATWINC1500 | SPI | 2.4 GHz 802.11b/g/n Wi-Fi controller driver supporting both on-chip TCP/UDP/DNS sockets (`ModeNormal`, with optional `microchip/winc/tls` hardware TLS 1.2 offload) and raw 802.3 Ethernet bypass (`ModeEthernet`, `device.NetDevice`) |
| [`nordic/nrf52840/bluetooth`](nordic/nrf52840/bluetooth) | Nordic nRF52840 2.4 GHz radio | On-chip `NRF_RADIO` + `ECB`/`CCM`/`AAR` (`nrf52840`) | Pure-Go Bluetooth Low Energy 5.4 Link Layer & H4 HCI controller (1M, 2M, Coded S=8/S=2 Long Range PHYs, Legacy/Extended/Periodic Advertising, CSA #2, AoA/AoD CTE, RPA privacy, scanning, and peripheral connections) |
| [`nordic/nrf52840/mesh`](nordic/nrf52840/mesh) | Nordic nRF52840 2.4 GHz radio | On-chip `NRF_RADIO` + `ECB` (`nrf52840`) | BLE advertising bearer (ADV/PB-ADV) for the portable [`protocol/bluetooth/mesh`](protocol/bluetooth/mesh) stack, run on the `ECB` AES engine |
| [`nordic/nrf52840/ieee802154`](nordic/nrf52840/ieee802154) | Nordic nRF52840 2.4 GHz radio | On-chip `NRF_RADIO` + `ECB` (`nrf52840`) | IEEE 802.15.4 250 kbps O-QPSK PHY & MAC (channels 11–26, unslotted CSMA-CA, CCA, Energy Detection scan, address filtering, Immediate-ACK) implementing [`protocol/ieee802154`](protocol/ieee802154)`.Link` |
| [`nordic/nrf52840/thread`](nordic/nrf52840/thread) | Nordic nRF52840 2.4 GHz radio | `nordic/nrf52840/ieee802154` (`nrf52840`) | Runs the portable [`protocol/thread`](protocol/thread) stack on the nRF52840 MAC with `ECB` AES |
| [`nordic/nrf52840/zigbee`](nordic/nrf52840/zigbee) | Nordic nRF52840 2.4 GHz radio | `nordic/nrf52840/ieee802154` (`nrf52840`) | Runs the portable [`protocol/zigbee`](protocol/zigbee) stack on the nRF52840 MAC with `ECB` AES |
| [`nordic/nrf52840/ant`](nordic/nrf52840/ant) | Nordic nRF52840 2.4 GHz radio | On-chip `NRF_RADIO` (`nrf52840`) | Pure-Go 2.4 GHz ANT 1 Mbps GFSK driver (8 logical channels, Master/Slave channel periods, wildcard Slave Channel ID pairing, Broadcast, Acknowledged, and multi-packet Burst transfers) |
| [`nordic/nrf52840/esb`](nordic/nrf52840/esb) | Nordic nRF52840 2.4 GHz radio | On-chip `NRF_RADIO` (`nrf52840`) | Pure-Go Nordic Enhanced ShockBurst (1M/2M GFSK, 8 address pipes, 1–252 B dynamic payloads, PTX auto-retransmit, PRX auto-ACK with piggybacked payloads) and raw 2360–2500 MHz proprietary GFSK transceiver |
| [`nordic/nrf52840/nfca`](nordic/nrf52840/nfca) | Nordic nRF52840 13.56 MHz NFCT | On-chip `NRF_NFCT` (`nrf52840`) | NFC-A tag front end for the portable [`protocol/nfc/type2`](protocol/nfc/type2) and [`type4`](protocol/nfc/type4) emulators; implements `ndef.Publisher` |
| [`digi/xbee`](digi/xbee) | Digi XBee 3 (Zigbee, 802.15.4, Thread firmware) | `hal/uart` or `hal/spi` + `hal/pin` | API frame transport (API mode 1/2 over UART, mode 1 over SPI with nATTN) and API layer (frame IDs, status matching, bounded indication queue); [`digi/xbee/zigbee`](digi/xbee/zigbee) implements `protocol/zigbee.APSData` |

### Protocol stacks

Portable, radio-independent stacks. AES runs on a `chip/core/hal/aes.Block`
type parameter (`aes.Software{}` or a hardware engine such as the nRF52840
`crypto.ECB{}`).

| Package | Runs over | Description |
| --- | --- | --- |
| [`protocol/ieee802154`](protocol/ieee802154) | — | IEEE 802.15.4 frame codec, CCM* MAC security, the frame-level `Link` contract and the payload-level `Data` contract (`DataOverLink`) |
| [`protocol/thread`](protocol/thread) | `ieee802154.Link` | Thread 1.3 6LoWPAN (RFC 6282 IPHC/NHC-UDP, RFC 4944 fragmentation) and MLE with OpenThread-compatible key derivation; `UDP` service contract |
| [`protocol/zigbee`](protocol/zigbee) | `ieee802154.Link` | Zigbee PRO / 3.0 beacons, AES-MMO, NWK Security Level 5, APS and ZCL; `APSData` and `EndpointRegistrar` contracts and a generic ZCL `Client` |
| [`protocol/bluetooth/mesh`](protocol/bluetooth/mesh) | `mesh.Bearer` | Bluetooth Mesh Profile 1.0/1.1 network, transport and access layers; `Access` contract and `GenericOnOff` client |
| [`protocol/nfc/ndef`](protocol/nfc/ndef), [`type2`](protocol/nfc/type2), [`type4`](protocol/nfc/type4) | — | NDEF codec and `Publisher` contract; Type 2 tag `Image`/`Tag`; Type 4 tag with ISO-DEP framing and a direct `HandleAPDU` entry |

### Sensors & Inertial Measurement Units

| Package | Device | Bus / Interface | Description |
| --- | --- | --- | --- |
| [`st/lsm6ds3`](st/lsm6ds3) | STMicroelectronics LSM6DS3 & LSM6DS3TR-C | `hal/i2c` | 6-axis inertial measurement unit driver (3-axis ±2/4/8/16 g accelerometer, 3-axis ±125–2000 dps gyroscope, and die temperature sensor in milli-g / mdps / milli-°C) |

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
| [`sitronix/st7735`](sitronix/st7735) | Sitronix ST7735 / ST7735R / ST7735S | `hal/spi` + `hal/pin` (+ optional `hal/pwm`) | Zero-allocation 4-wire SPI TFT/IPS LCD driver (`0.96"` 80×160 IPS, `1.44"` 128×128, `1.8"` 128×160) implementing `core/display.FlushDisplay` with 4 rotations and PWM backlight dimming |
| [`goodix/gt911`](goodix/gt911) | Goodix GT911 | `hal/i2c` + `hal/pin` | Capacitive multi-touch controller driver with configuration verification and touch-point readout |
| [`core/display`](core/display) | Generic framebuffer | Software / DMA2D / LTDC | Framebuffer surface descriptors and pixel-format metadata |
| [`core/primitives`](core/primitives) | Generic 2D geometry | Pure Go | Generic `Point`, `Size`, and `Rect` primitives over integer and floating-point coordinates |
| [`core/primitives/color`](core/primitives/color) | Packed pixel colors | Pure Go (ISR-safe) | Allocation-free RGBA color type and conversions for `ARGB8888`, `RGB888`, `RGB565`, `ARGB1555`, and `ARGB4444`, plus an `RGBW` type for white-channel emitters (white extraction, integer `Scale8`) |

### LEDs

| Package | Device | Bus / Peripheral | Description |
| --- | --- | --- | --- |
| [`worldsemi/ws2812`](worldsemi/ws2812) | WorldSemi WS2812 / WS2812B / WS2813, SK6812 RGB & RGBW | `ws2812.Transport` (built-in `hal/spi` transport) | Zero-allocation addressable LED strip driver with configurable color order, RGBW, brightness scaling, and latch timing, generic over a transport that produces the 800 kHz waveform |
| [`worldsemi/ws2812/pio`](worldsemi/ws2812/pio) | WS2812-family strips | PIO (`rp2350`, optional DMA) | `ws2812.Transport` on an RP2350 PIO state machine |

### USB, Bootloaders & Inter-Processor Communication

| Package | Function | Interface | Description |
| --- | --- | --- | --- |
| [`usb/cdc`](usb/cdc) | USB CDC-ACM serial | `hal/usb` | USB Communications Device Class virtual COM port (`io.ReadWriter`) |
| [`arduino/bootloader`](arduino/bootloader) | 1200-baud touch reset | `usb/cdc` | Host-triggered 1200-baud DTR touch handler to enter SAM-BA (BOSSA), DFU, or Adafruit UF2 bootloaders |
| [`ipc`](ipc) | Asymmetric multiprocessing (AMP) IPC | Shared SRAM + `hal/ipc` doorbell | Lock-free single-producer/single-consumer shared-memory `Channel` and `DuplexChannel` across heterogeneous or homogeneous MCU cores |
