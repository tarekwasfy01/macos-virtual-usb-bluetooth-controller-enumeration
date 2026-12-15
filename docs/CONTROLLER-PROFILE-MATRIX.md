# Bluetooth controller profile matrix

This focused native matrix compares the currently best generic attach profile
with alternate generic and third-party identities. It runs one virtual USB
device at a time and records per-case logs and JSON reports under the ignored
`.mac-toolchain/bluetooth-adoption-matrix/` directory.

Run only on a dedicated development Mac where temporarily capturing the
built-in USB Bluetooth controller is acceptable. Capture-first tests briefly
make the built-in controller unavailable; the runner attempts to restore it
after each case. Keep a wired keyboard/mouse available and do not interrupt a
case during its recovery phase. These are local compatibility experiments,
not evidence that spoofed IDs represent real hardware.

## Cases

| Order | Profile | What it isolates |
| --- | --- | --- |
| 1 | `CAFE:4011`, Intel-reference descriptors, internal product name, Intel HCI replies | Best-known generic attach path/control |
| 2 | Same generic identity and descriptors, neutral product name; explicitly configured | Product-string classification after configuration |
| 3 | Same generic identity, internal name, generic HCI replies; explicitly configured | HCI response profile effect after configuration |
| 4 | `0A5C:21E8` Broadcom reference; explicitly configured | Known BCM20702-family identity and descriptor fixture |
| 5 | `0B05:17CB` ASUS BT-400 identity; explicitly configured | Alternate published Broadcom-family VID/PID |
| 6 | `0A12:0001` CSR-style identity; explicitly configured | Generic CSR-style transport comparison |

The Broadcom/CSR cases reuse emulator logic and are **not exact chipset or
firmware emulations**. Apple-community Broadcom support packages commonly add
firmware and Bluetooth-stack patches; USB identity by itself does not make a
controller native-supported.

## Prerequisites

- macOS and the Apple-authorized USB host-controller development entitlement
  with a matching development profile.
- The local USB/IP host-client source and entitlement file. By default the
  runner expects the companion project at `../cmd/usbip-client` and
  `../Package/mac/USBHostController.entitlements`; set
  `VCOM_CLIENT_SOURCE` and `VCOM_CLIENT_ENTITLEMENTS` if they live elsewhere.
- Go in `PATH` or an explicit `VBT_GO` path.
- Local development signing materials and an unlocked user session. The
  runner prompts for an ephemeral keychain password in Terminal; never put it
  in an argument or save it in this repository.

## Run

From the repository root in Terminal:

```sh
./tools/Run-Intel-Clone-Attach-Once.command --controller-profile-matrix
```

The summary index points to each case's console log and structured report.
Unmatched third-party/generic profiles are explicitly set to configuration 1;
the initial known-good generic case keeps automatic configuration as its
control. Read outcomes in this order: virtual USB present/configured, `bluetoothd`
candidate seen, `BTDeviceOpen`/exclusive ownership attributed to the virtual
LocationID, HCI Reset and command/event traffic, then stack initialization.
USB enumeration or `SET_CONFIGURATION` alone does not count as controller
adoption. A host-level crash/exception or failed recovery invalidates later
cases; stop the matrix and restore the built-in controller before continuing.

Close any browser page using Web Bluetooth before capture-first tests. Reports
can identify Chrome or ChatGPT holding the virtual USB user client; that
exclusive open prevents attribution to `bluetoothd` and invalidates the case.

This matrix is sequential because macOS selects a system Bluetooth host
controller; simultaneous virtual candidates would confound attribution rather
than establish that macOS runs several primary controllers at once.
