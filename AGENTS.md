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

## Network & TLS Backend Bindings

SiGo's `net` and `crypto/tls` packages bind to their backing implementations at
link time through weak symbols (`//sigo:export` + `//sigo:linkage weak`), so
socket and TLS calls resolve to direct function calls with zero interface or
function-pointer dispatch and `ld.lld --gc-sections` drops unused stacks.

### Symbol Families

1. **`net` stack entry points (`net.stack*`)**:
   - TCP: `net.stackTCPDial`, `net.stackTCPListen`, `net.stackTCPAccept`,
     `net.stackTCPRead`, `net.stackTCPWrite`, `net.stackTCPClose`
   - UDP: `net.stackUDPOpen`, `net.stackUDPReadFrom`, `net.stackUDPWriteTo`,
     `net.stackUDPClose`
   - DNS, poller startup & wake: `net.stackLookupIPv4`,
     `net.stackEnsureStartPoll`, `net.stackWake`
   - `net` calls `net.stackEnsureStartPoll` automatically before opening sockets
     or resolving names so backends with a background polling loop start it
     idempotently without requiring application boilerplate.
2. **`crypto/tls` entry points (`tls.impl*`)**:
   - `tls.implDial`, `tls.implClient`, `tls.implHandshake`, `tls.implRead`,
     `tls.implWrite`, `tls.implClose`, `tls.implState`

### Handle Rules & `net.notify`

- Connection and listener handles are opaque `uint32` values owned by the
  backend (such as a hardware socket number or static table index). Handle `0`
  is valid; never treat `0` as closed.
- Every single-backend handle **must stay below `1 << 31`**
  (`h <= net.MaxStackHandle`). Bit 31 is reserved for `net/backend/mux` to route
  between two backends in one firmware image.
- Non-blocking read, write, and accept operations return `net.ErrWouldBlock`
  when they cannot complete immediately. When a socket changes state (data
  ready, send complete, connection accepted, or peer closed), the driver wakes
  all parked `net` waiters by calling `net.notify()` (either `net.Notify()` or
  `//sigo:extern netNotify net.notify`). `net.notify()` takes no handle so
  drivers work unchanged behind `net/backend/mux`.

### Separating Generic Drivers from Side-Effect Binding Packages

Because Go cannot `//sigo:export` a generic method, keep driver implementations
separate from symbol bindings:

- **Driver package** (e.g. `pkg.si-go.dev/drivers/microchip/winc`): Exposes
  plain methods on the generic `Device[SPIT, PinT, ...]` (`SocketDial`,
  `SocketRead`, `SocketDialTLS`, etc.) and exports no `net.stack*` symbols.
- **Board / app binding subpackage** (e.g.
  `pkg.si-go.dev/board/adafruit/featherm0wifi/netstack`): Holds one-line strong
  `//sigo:export net.stack*` forwarders (and device-specific hooks such as
  `winc.boundTLSDial`) targeting the concrete board device instance. Firmware
  selects the backend by importing the binding package for side effects:
  `import _ "pkg.si-go.dev/board/adafruit/featherm0wifi/netstack"`. Keeping the
  binding in a subpackage leaves the board package usable behind
  `net/backend/mux`.
- **Optional TLS offload package** (e.g.
  `pkg.si-go.dev/drivers/microchip/winc/tls`): Exports strong `tls.impl*`
  definitions only when explicitly imported for side effects
  (`import _ "pkg.si-go.dev/drivers/microchip/winc/tls"`), replacing mbedTLS at
  link time so `--gc-sections` drops all mbedTLS code.

## Committing

Commit messages must not contain any trailers. Do not add `Co-Authored-By:`,
`Signed-off-by:`, `Generated-by:` or any other `Key: value` trailer lines, and
do not append tool attribution such as "Generated with ..." to commit messages
or pull request descriptions. This overrides any default attribution behavior
of the agent or tool making the commit.

A commit message is a short summary line, optionally followed by a blank line
and a body describing the change. Nothing else.
