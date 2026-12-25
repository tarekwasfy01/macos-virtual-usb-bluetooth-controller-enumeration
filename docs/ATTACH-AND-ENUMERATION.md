# USB enumeration and Bluetooth attach

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

A USB device can enumerate successfully without being selected as the active Bluetooth controller. Treat these as separate layers:

1. USB/IP bus/device registration and descriptor reads.
2. Configuration selection and interface/endpoint matching.
3. Bluetooth transport discovery and candidate registration.
4. `BTDeviceOpen` / transport open.
5. HCI command/event exchange and controller initialization.
6. Active-controller selection in `bluetoothd` and system Bluetooth APIs.
7. Pairing, profiles, audio routing, and CoreAudio visibility.

The 2026-12-13 experiment below is a historical intermediate result: it reached
layer 5 far enough to complete Reset, then failed at the next observed vendor
command. Later work reached controller attach and audio-device/profile
connection on the development iMac; see the [latest findings](FINDINGS.md).
The latest successful session is maintainer-reported and still needs its
sanitized run artifacts added here before it is independently reproducible.

## Observed reset flow

For the logged run, the USB/IP server received the three-byte HCI command `03 0C 00` via a class/interface EP0 request and returned the six-byte Command Complete event `0E 04 01 03 0C 00` on event endpoint `0x81`. The transfer completed successfully. `bluetoothd` then sent opcode `0xFC79`; the emulator's initial status response was rejected by the daemon. See the sanitized excerpt and source code.

## Avoid inferring undocumented gates

A missing HCI request can have multiple causes: device candidate selection, transport open, endpoint setup, pending transfer behavior, control recipient/format handling, controller arbitration, or earlier initialization state. Use daemon logs and USB/IP trace correlation for each run. Private Apple implementation details should be labeled as hypotheses unless source or a reproducible trace confirms them.
