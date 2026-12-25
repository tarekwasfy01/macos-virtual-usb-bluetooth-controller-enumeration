# Architecture

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

The project emulates a USB Bluetooth Host Controller Interface (HCI) device and
exports it through USB/IP. On macOS, the separately entitled host-side client
connects the USB/IP device to Apple's UserHCI path. The system Bluetooth stack
then communicates with the emulated controller using USB endpoints and HCI
commands/events.

```text
Bluetooth host stack (bluetoothd)
              │ HCI commands/events
       macOS USB host stack
              │ virtual USB device
       USB/IP host client
              │ TCP / USB/IP
       Go USB/IP Bluetooth emulator
              │
       optional virtual peers
```

## Code areas

- `src/usb.go`, `src/usbip.go`: USB descriptors, endpoint handling, and USB/IP
  protocol.
- `src/hci*.go`: controller state, HCI commands/events, and link management.
- `src/l2cap.go`, `src/sdp.go`, `src/rfcomm.go`: Bluetooth profile transport
  and service discovery.
- `src/hid.go`: optional HID accessories.
- `src/config.go`, `src/avdtp.go`, `src/rfcomm.go`, and `src/sco_audio*.go`:
  audio peer configuration, A2DP/HFP signaling, SCO transport, and PCM path.
- `tools/`: macOS-specific attach, capture, and analysis programs.

The system controller and accessory emulation are separate layers. A test may
prove USB enumeration or `BTDeviceOpen` without proving a paired peer, and a
connected A2DP/HFP profile does not by itself prove media transfer. The
[findings ledger](FINDINGS.md) labels each observation and its limits.

## Current validation boundary

The development iMac has demonstrated live virtual-controller initialization,
HFP service-level signaling, CVSD selection, and SCO link setup. The USB/IP
Bulk Serialization implementation also passes a two-way synthetic SCO audio
smoke test. The live macOS HFP run still selects legacy SCO alternate 2 and
returns to alternate 0 before creating SCO endpoints, so live host playback
and microphone PCM are not yet verified. See the [December 25 audio matrix](AUDIO-MATRIX-2026-12-25.md)
and [findings ledger](FINDINGS.md). The host used OpenCore Bluetooth
components; results do not establish stock-macOS support.
