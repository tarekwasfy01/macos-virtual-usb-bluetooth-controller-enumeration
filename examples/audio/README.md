# Optional Bluetooth audio accessory example

> Controller status — The Intel-reference virtual USB Bluetooth controller initialized on the tested Mac and connected virtual audio profiles. Live HFP PCM remains unverified. See [findings](../../docs/FINDINGS.md).

This example shows optional virtual accessories exported by the USB Bluetooth
controller. It is not required for controller enumeration or HCI operation.

The split cable profile generator lives in
[`src/config.go`](../../src/config.go). It creates:

- `Cable 1 Input`: an A2DP sink peer, which appears as a macOS audio output.
- `Cable 1 Output`: an HFP hands-free peer, which appears as a macOS audio
  input.

The Go server enables the profile only when started with
`--audio-cable-pairs 1` (up to 32 pairs). The project-level macOS lab runner
also exposes it with `--audio-cables 1`.

For a reproducible local smoke test, from the repository root run:

```sh
./Bluetooth-Lab-Audio-Smoke.command
```

That diagnostic launcher temporarily captures the built-in controller and
asks for local administrator authentication. Pair both peers when prompted.
At `bt-lab>`, `probe 5` checks A2DP SBC/PCM transfer, and `record-input 5 1`
checks whether the HFP test tone reaches a CoreAudio input recording. This is
test-fixture audio; it does not represent a production microphone source.

The JSON file beside this README is a sample device configuration for the
server's normal config location (`~/Library/Application
Support/VirtualBluetoothDeviceStudio/devices.json`). `--audio-cable-pairs`
generates equivalent fresh peer addresses at runtime and is preferred for
repeatable lab runs.

The SBC decoder contains Google-derived code under Apache-2.0. Its notice is
preserved in [`LICENSES/`](../../LICENSES/README.md); the project BSD license
does not replace that third-party license.
