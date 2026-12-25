# Bumble HCI differential probe

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

## Update 2026-12-07: Intel USB/IP trace

The latest capture is no longer at the zero-HCI stage: after configuration,
the virtual Intel-identity USB device receives `FC05 FF` and then `FC52` with
`87 0C 00 00 00 00 00 00`. IORegistry and the device owner show
`IntelBluetoothFirmware` handling this virtual interface. Separately,
`bluetoothd` reports `FoundBluetoothInterfaces() = false` for the virtual
candidate and does not own it. The capture helper owns the physical device by
location ID only. Thus the observed Intel vendor HCI commands are not proof
that `bluetoothd` adopted the virtual controller.

The Go emulator now answers the captured Intel `FC52` event-mask command in
its local test profile, validates the 8-byte parameter length, stores the
mask, and keeps this vendor command disabled in generic profiles. A replay
test covers the observed `FC05` -> `FC52` sequence and a standard Reset only
as a possible next command, not as traffic seen in the live capture.

Bumble is useful as an independent HCI Controller oracle and transport
reference, but cannot supply USB descriptors, `AppleUSBUserHCI` pipes, or
macOS controller selection. This checkout has Python 3.9.6 and no Bumble
package; the current Bumble release requires Python 3.11+, so its optional
probe could not be run locally in this environment. No Bumble code was copied.
Its upstream repository is Apache-2.0; if bundled later, ship its license and
applicable notices. See [Bumble overview](https://google.github.io/bumble/),
[controller/bridge documentation](https://google.github.io/bumble/apps_and_tools/hci_bridge.html),
[license](https://github.com/google/bumble/blob/main/LICENSE), and the
[Linux Intel HCI implementation](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btintel.c).

Google's Bumble is now represented by an optional, offline HCI command probe in
`tools/Bumble-HCI-Probe.py`. It runs Bumble's virtual `Controller` against HCI
command bytes and emits the resulting HCI events as JSONL. It lets us compare
the response to a command such as `HCI_Reset` or `Read Local Version` without
changing the USB device or the macOS Bluetooth stack.

## Run it

Use a project-local Python environment; this keeps the app and system Python
untouched:

```sh
cd Virtual-Bluetooth-Audio/VirtualBluetoothDevices
python3.11 -m venv .venv-bumble
. .venv-bumble/bin/activate
python -m pip install --upgrade pip bumble
python tools/Bumble-HCI-Probe.py
```

Then enter one command per line (without the HCI packet-type byte):

```json
{"command":"030c00"}
{"command":"011000"}
```

The first is HCI Reset; the second is Read Local Version Information. Each
response reports raw event bytes. EOF exits the probe. Bumble errors and debug
messages go to stderr so stdout remains machine-readable.

## Scope and limits

- This probe is deliberately **not connected to the USB/IP server yet**. It is
  a differential tool for checking whether our HCI command semantics disagree
  with Bumble after a host has actually sent a command.
- Earlier generic-identity captures recorded no HCI traffic. The 22:46 Intel
  clone capture does receive `FC05` and `FC52` from
  `IntelBluetoothFirmware`, but still has no standard HCI Reset and no proof
  of `bluetoothd` ownership. Bumble can compare HCI behavior after a command
  arrives; it cannot change the host's provider selection or USB matching.
- Bumble's `Controller` currently dispatches HCI command and ACL packets in
  its base controller path; SCO handling differs from our existing HCI
  implementation. Do not replace the Go SCO/audio path based on this probe.
- Bumble's USB transport is a host transport for a local physical USB dongle;
  it does not create a virtual macOS USB HCI device. Its Android Netsim
  controller mode is a separate virtual-controller transport and is not a
  substitute for USB/IP enumeration on macOS.
- Bumble is Apache-2.0 licensed. If we later bundle it, include its license and
  notices and review its transitive dependencies before shipping.
- Current Bumble `main` declares Python 3.11 or newer. The system Python on the
  test iMac is older, so use an installed Python 3.11+ interpreter for this
  isolated probe; do not install packages into the system interpreter.

Sources: [Google Bumble repository](https://github.com/google/bumble),
[Controller API](https://github.com/google/bumble/blob/main/bumble/controller.py),
[USB transport docs](https://google.github.io/bumble/transports/usb.html), and
[Android Netsim transport docs](https://google.github.io/bumble/transports/android_emulator.html).
