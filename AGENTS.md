# Agent Guidelines

## Generic Core HAL Parameterization (Zero Interface Dispatch)

Drivers in `pkg.si-go.dev/drivers` must **ALWAYS** use Go generics (type
parameters) when consuming standardized `pkg.si-go.dev/chip/core/hal/*`
interfaces (`i2c.I2C`, `spi.SPI`, `uart.UART`, `pin.Pin[PinT]`,
`usb.DeviceController`, `sdio.Host`, `crc.CRC`, `hash.Hash`, `ipc.Doorbell`,
etc.) or internal transport/link interfaces.

Never store a `core/hal` interface directly as a struct field or function
parameter (e.g. `bus i2c.I2C`), and never box a generic bus into `any` for
runtime interface type assertions. Instead, parameterize the driver type and
constructor on the interface constraint (e.g. `type Device[BusT i2c.I2C] struct`
with `bus BusT`, and `func New[BusT i2c.I2C](bus BusT, ...) *Device[BusT]`) so
the compiler monomorphizes every HAL call into a direct static call with zero
interface dispatch or heap boxing.

## Core HAL Contracts for Drivers

Write drivers against the documented `core/hal` contracts, not a particular
platform:

- I2C addresses are **7-bit** (`0x6A`, not `0xD4`). Read registers with one
  `bus.Tx(addr, []byte{reg}, dst)` call, which uses a repeated START.
- SPI chip select belongs to the driver: take a `CS PinT` alongside the
  `SPIT` bus, drive it low around each transaction, and configure it with
  `pin.Output`.
- `uart.UART.Read` blocks until data arrives. A driver that must not block
  checks `Buffered()` first.
- Configure pins with the standard `core/hal/pin` constants (`pin.Input`,
  `pin.Output`, `pin.PullUp`, `pin.FallingEdge`, ...). Do not add config
  fields for platform pin modes.
- ADC and DAC values are 16-bit left-justified on every platform.

## Committing

Commit messages must not contain any trailers. Do not add `Co-Authored-By:`,
`Signed-off-by:`, `Generated-by:` or any other `Key: value` trailer lines, and
do not append tool attribution such as "Generated with ..." to commit messages
or pull request descriptions. This overrides any default attribution behavior
of the agent or tool making the commit.

A commit message is a short summary line, optionally followed by a blank line
and a body describing the change. Nothing else.
