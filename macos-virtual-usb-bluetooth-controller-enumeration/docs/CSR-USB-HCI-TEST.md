# CSR USB HCI identity probe

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

This is a local discovery experiment for USB VID/PID `0A12:0001`. Its USB
device and configuration descriptors now follow a published CSR8510 A10
capture; `Read Local Version Information` reports manufacturer `0x000A` (CSR),
while other HCI data remain emulator values. It does not clone CSR firmware or
proprietary HCI behavior and must not be used as a product identity.

The focused checks available in the matrix are:

- `csr-e0-full-developer-control-explicit-1s`: keeps the physical host
  controller untouched and records whether the daemon scans/opens the CSR
  candidate.
- `csr-e0-full-developer-capture-first-explicit-restart-5s`: captures the
  physical controller's USB interface first (exclusive capture; this does not
  remove the physical device from USB enumeration), explicitly configures the
  virtual CSR candidate,
  restarts `bluetoothd`, and records ownership, daemon selection, and HCI
  requests.

Run both sequentially with:

```sh
bash tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh --csr-matrix
```

The capture-first case temporarily interrupts Bluetooth while the physical
controller interface is held. A successful USB/IP HCI round-trip only proves
the local emulator protocol path; a `bluetoothd` attach requires candidate
ownership and HCI requests attributable to the daemon in the saved report.

## First matrix attempt

The 2026-12-11 control and capture-first jobs both started the CSR server and
returned its `0A12:0001` device/configuration descriptors, but failed at the
explicit configuration step. The signed USB/IP diagnostic client still had an
older allowlist containing only `CAFE:4011` and `0A5C:21E8`; it rejected the CSR
ID before sending `SET_CONFIGURATION`. That guard now includes `0A12:0001` for
the configure and interface-pipe diagnostic operations. Rerun `--csr-matrix`
with a freshly rebuilt client before interpreting CSR adoption.

## Fresh-client rerun

The rebuilt-client rerun on 2026-12-11 completed both cases:

- **Control case:** explicit USB configuration succeeded. It produced no
  bluetoothd scan/open marker during the short observation window and no HCI
  traffic. This is inconclusive about adoption because the daemon was not
  restarted and the run lasted only one second.
- **Capture-first case:** USB configuration also succeeded. `bluetoothd` read
  the virtual candidate's product/vendor strings and IDs (`0A12:0001`, class
  `E0`) and logged `Use internal Bluetooth USB Host Controller`. It did not
  open the virtual interface: there were zero device-open/create and USB-HCI
  init markers, zero HCI control commands, zero interrupt-IN submits, and zero
  bulk or isochronous submits. The report attributes the daemon selection to
  the internal controller.
- During capture, the Intel device remained present in USB enumeration
  (`intel_present: true`); capture only removed exclusive ownership. The daemon
  continued to observe both the Intel and virtual CSR devices and selected the
  internal one. Therefore this run does **not** prove behavior when the internal
  USB device is absent from the bus.

The current evidence localizes the failure **before HCI initialization**. It
does not implicate CSR HCI response values, firmware behavior, or endpoint
transfer timing: `bluetoothd` never opened the virtual transport, so it never
asked for an HCI response. The CSR profile is also only an identity probe, not
a byte-accurate clone of a particular physical CSR dongle. The next decisive
comparison requires either a real CSR dongle's complete descriptors/strings and
attach trace, or a test where the internal controller is actually absent from
USB enumeration. Do not treat a changed `Read Local Version Information`
manufacturer value as a fix until the daemon emits HCI requests.

The capture-first summary is saved at
`.mac-toolchain/bluetooth-adoption-matrix/sequential-20261211-211051/summary.json`;
its detailed logs are under the sibling
`csr-e0-full-developer-capture-first-explicit-restart-5s.ozv0pwos/` directory.

## Descriptor correction from a public CSR8510 capture

A public `lsusb -v` capture for `0A12:0001` reports a two-interface, 177-byte
full-speed configuration, no manufacturer/product/serial strings, HCI
endpoints ordered `81, 02, 82`, and SCO alternate settings 0..5 with OUT/IN
endpoint order `03, 83` and packet sizes `0, 9, 17, 25, 33, 49` bytes. Its
configuration is bus-powered at 200 mA. The previous emulator profile did not
match this: it supplied identity strings, an additional HCI alternate setting,
SCO alternate 6, and a different configuration power mode. See the
[published CSR descriptor dump](https://gist.github.com/jbosboom/115fb7d9faac4b55bcf0546236e11d66).

The local CSR profile now follows the captured layout, including `bcdDevice`
raw value `0x344C` (shown in the dump as `52.76`), zero string indices, and
full-speed operation. A focused USB/IP test checks the returned 177-byte
configuration and endpoint topology. This is a more faithful descriptor
experiment, not a clone of CSR firmware or its proprietary HCI behavior. The
previous no-HCI result still points to controller selection before HCI
initialization; rerun the matrix with this build to see whether the corrected
descriptor changes that selection.
