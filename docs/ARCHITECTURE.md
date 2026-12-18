# Architecture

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
- `src/audio_profiles.go`, `src/avdtp.go`, `src/sco_audio.go`: optional audio
  accessory/profile example and related diagnostic path.
- `tools/`: macOS-specific attach, capture, and analysis programs.

The system controller and accessory emulation are separate layers. A test may
prove USB enumeration or `BTDeviceOpen` without proving a paired peer, and a
connected A2DP/HFP profile does not by itself prove media transfer. The
[findings ledger](FINDINGS.md) labels each observation and its limits.

## Current validation boundary

The development iMac has demonstrated a live attach of the virtual controller
and connection of emulated Bluetooth audio devices. The maintainer's latest
successful session is summarized in the [findings ledger](FINDINGS.md); its
sanitized run artifacts have not yet been added. Earlier A2DP probes decoded
SBC media, with output quality varying between runs. Device/profile connection
does not alone prove audible playback, and the host-recorded HFP/SCO
microphone path remains a separate test. The successful host used OpenCore
Bluetooth components, so results must not be generalized to stock macOS.
