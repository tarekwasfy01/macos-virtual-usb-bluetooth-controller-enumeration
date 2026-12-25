# Bluetooth cable live smoke test

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

## 2026-12-15, local Intel Mac

The signed Bluetooth Preview was tested with two cable pairs. The test starts
output before input and measures the selected CoreAudio devices without changing
the system default routes. Run it with

```sh
python3 tools/Run-Virtual-Cables-Admin-Audio-Test.py
```

The local administrator prompt temporarily captures the physical controller.
Capture has a 120-second upper bound. The test requests release on exit.
Logs are in `.mac-toolchain/bluetooth-handoff/audio-*`.

The live result is **not a passing cable smoke test**. Cable 1 reached A2DP,
HFP service-level connection and an SCO connection-complete event. Its decoded
A2DP signal contained the 440 Hz test tone at approximately -23 dBFS.
The CoreAudio microphone measurement was silent (-160 dBFS). The host selected
USB interface 1 alternate 2, then immediately alternate 0. No SCO isochronous
USB/IP submissions or native SCO endpoint-create messages were observed.
`bluetoothd` logged `OI_HCI_Send failed to write SCO data (status=1205)`.
Cable 2 did not complete its input connection in the test window.

The software regression tests exercise SBC decoding, routing and SCO packet
construction, and USB/IP fixture tests exercise isochronous framing. These
tests do not establish that macOS schedules SCO through the virtual controller.
The remaining live blocker is between macOS's Bluetooth USB transport and
the virtual host's SCO endpoint scheduling. Its precise internal cause is
unconfirmed.

The runner writes `a2dp-quality.json` with decoded playback measurements.
The separate `direct-audio-smoke-cable-*.log` files contain CoreAudio microphone
measurements. Passing playback alone never counts as a passing duplex test.
# Bluetooth-only microphone follow-up

The local HFP smoke with the optional USB Bulk Serialization alternate advertised
established the HFP SCO link and published the CoreAudio input. The host selected
interface 1 alternate 2, then immediately returned to alternate 0. No isochronous
SCO request or selection of interface 0 alternate 1 was observed. The microphone
probe measured silence, while the independent A2DP playback probe measured
440 Hz at approximately -23 dBFS.

The alternate is optional. USB Bulk Serialization requires the host to select it.
Advertising it alone does not move SCO traffic onto bulk endpoints. The tested
macOS host remained in legacy mode. The local CoreAudio plug-in experiment has
been removed and is excluded from the Bluetooth-only app.

This leaves native HFP microphone streaming unresolved on the tested
AppleUSBUserHCI backend. A working endpoint listing or SCO connection event is
insufficient evidence of audio. The live test must measure the expected tone
through the actual Bluetooth input.
