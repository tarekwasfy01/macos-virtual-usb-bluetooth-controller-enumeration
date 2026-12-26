# Bluetooth controller profile matrix

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

This focused native matrix compares the currently best generic attach profile
with alternate generic and third-party identities. It runs one virtual USB
device at a time and records per-case logs and JSON reports under the ignored
`.mac-toolchain/bluetooth-adoption-matrix/` directory.

Run only on a dedicated development Mac where temporarily capturing the
built-in USB Bluetooth controller and restarting `bluetoothd` during the
capture window is acceptable. Capture-first tests briefly make the built-in
controller unavailable; the runner attempts to restore it after each case.
Keep a wired keyboard/mouse available and do not interrupt a case during its
recovery phase. These are local compatibility experiments, not evidence that
spoofed IDs represent real hardware.

## Cases


- **Order** 1 · **Profile** `CAFE:4011`, Intel-reference descriptors, internal product name, Intel HCI replies · **What it isolates** Best-known generic attach path/control
- **Order** 2–4 · **Profile** `0A5C:21E8`, `0B05:17CB`, `0A12:0001`, each using the exact same descriptors/product name/HCI replies as case 1, with configuration explicitly set to 1 · **What it isolates** Identity-only A/B; prevents “not configured” from being mistaken for controller rejection
- **Order** 5 · **Profile** Same generic identity and descriptors, neutral product name; explicitly configured · **What it isolates** Product-string classification after configuration
- **Order** 6 · **Profile** Same generic identity, internal name, generic HCI replies; explicitly configured · **What it isolates** HCI response profile effect after configuration
- **Order** 7 · **Profile** Actual Broadcom reference descriptor fixture · **What it isolates** Four-interface composite topology with the reference HCI/SCO endpoints
- **Order** 8–10 · **Profile** Broadcom minimal E0, 64-byte event endpoint, and internal-like metadata variants · **What it isolates** Removes IAD, diagnostic and DFU interfaces, then varies endpoint size and USB metadata
- **Order** 11–12 · **Profile** ASUS/Broadcom ID-only and CSR descriptor fixtures; explicitly configured · **What it isolates** Separate descriptor-plus-ID probes; not exact chip firmware emulation


The next matrix adds three minimal Broadcom topology cases because the latest
identity-only runs opened the virtual device when using Intel-reference
descriptors and the internal product string, while the full Broadcom reference
descriptor returned `FoundBluetoothInterfaces() == false`. Those paired cases
will show whether the extra composite interfaces or endpoint metadata caused
that rejection. They still use synthetic BCM20702 HCI responses, not captured
firmware from those identities.

The first attached identity-only run did not explicitly set configuration on
its Intel-reference descriptor variants, so all three stayed unconfigured and
never reached a meaningful `bluetoothd` interface-scan decision. Its report
also incorrectly labeled those three requested identities as `CAFE:4011`;
the analyzer now shares the same identity map as the runner. Repeat those cases
before drawing any conclusion about vendor matching.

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
The runner restarts `bluetoothd` after attaching/configuring the virtual device
while the internal Intel device is still captured. This forces a fresh
enumeration/selection pass before the test releases the built-in controller.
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
The identity-only A/B cases retain the control's descriptor layout and HCI
implementation so a failed scan can be attributed to identity matching more
cleanly than in the older chipset-shaped cases.

This matrix is sequential because macOS selects a system Bluetooth host
controller; simultaneous virtual candidates would confound attribution rather
than establish that macOS runs several primary controllers at once.
