# App and controller flow

## Attach and enumeration

The macOS GUI starts the local controller service and host bridge. The host
imports the emulated USB Bluetooth controller over USB/IP, then presents its
USB descriptors and HCI endpoints to macOS. The native Bluetooth stack owns
the radio session, pairing UI, and profile selection. The emulator supplies
the controller-side HCI responses and virtual Bluetooth peer profiles.

The original controller implementation and its diagnostic scripts live under
[`../macos-virtual-usb-bluetooth-controller-enumeration/`](../macos-virtual-usb-bluetooth-controller-enumeration/).
The app's native host bridge and GUI sources remain at the repository root.

## Verified speaker path

1. macOS attaches to the enumerated virtual USB Bluetooth controller.
2. The GUI connects the emulated A2DP speaker peer.
3. macOS encodes the selected audio output as A2DP media.
4. The peer receives the media packets and decodes SBC into PCM.

One live Test Audio run captured 315 A2DP media packets. Decoded PCM measured
about 440.6 Hz at −23.1 dBFS. This is the current verified audio result for
the development Mac. It does not establish a stable cable on other hardware.

## HFP boundary

HFP service negotiation and synchronous link setup have been observed. In the
latest isolated microphone probe, the captured input remained digital silence
and macOS submitted no USB/IP reads to the emulated SCO endpoint. HFP
microphone audio therefore remains unverified and is not included in the
speaker experiment's feature claim. Detailed observations are in
[`HFP-TRANSPORT-STATUS.md`](HFP-TRANSPORT-STATUS.md).

The test package does not embed an AudioDriverKit extension. Bluetooth
signaling and HFP/SCO transport are handled by the virtual Bluetooth
controller path; an audio device driver does not create missing SCO USB
transfers.

## Session diagnostics

Runtime logs are written below
`~/Library/Caches/BluetoothCableSessions/<UUID>/`. They include controller
startup, USB/IP requests, HCI commands and events, profile negotiation, and
the audio probe result. A connected state or visible Core Audio device is not
counted as proof of audio; the probe must receive measurable samples.
