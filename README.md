# macOS Virtual USB Bluetooth Controller Dongle

Research prototype and USB/IP Bluetooth HCI device emulator for macOS experiments. This repository is a source-only sibling project to **Virtual Cables Audio**. It is not a shipping driver, does not install a DriverKit extension or kernel extension, and does not yet provide a proven macOS system Bluetooth controller or audio device.

## Current evidence

The strongest positive result so far is that, with a generic test VID/PID (`CAFE:4011`), captured Intel USB interface descriptors, and a product string used in the test, macOS `bluetoothd` opened the virtual candidate and sent `HCI_Reset` (`03 0C 00`). The emulator returned a successful Command Complete on interrupt IN. In the same run, the next Broadcom vendor command (`0xFC79`) failed; a compatibility response was added and unit-tested, but has **not yet been verified by a subsequent live attach run**. This is progress toward attach, not proof of complete controller adoption.

See [the findings and evidence levels](docs/FINDINGS.md), [attach notes](docs/ATTACH-AND-ENUMERATION.md), and the [sanitized capture excerpt](docs/captures/README.md).

## Contents

- `src/`: Go USB/IP Bluetooth device and HCI/L2CAP/audio emulation.
- `tools/`: selected matrix, reporting, and log-analysis utilities. Hardware-changing scripts are intentionally not included in this public-prep tree.
- `docs/`: research notes, test interpretation, and sanitized capture material.
- `LICENSES/`: project and bundled dependency notices.

## Build and local tests

Requires Go 1.23.2 or newer and the dependencies declared in `go.mod`.

```sh
go test ./src
```

The runtime USB/IP server and macOS controller-adoption matrix need a separately configured host and are not exercised by this unit-test command. The experiment matrix can modify controller ownership when run on a Mac; review its source and documentation before running it.

## Scope and safety

VID/PID values and product strings resembling Intel, Apple, Broadcom, or CSR devices are test fixtures for isolated local experiments. Do not deploy identity impersonation on shared networks or distribute it as a real hardware identity. No credentials, signing identities, raw PacketLogger sessions, host logs, private addresses, app bundles, or build caches belong in this repository. Do not treat log absence as proof of a specific undocumented `bluetoothd` policy.

## Project status

Experimental and incomplete. The known milestones and open questions are recorded in [FINDINGS.md](docs/FINDINGS.md). Publication and any installer/notarized package remain future work.
