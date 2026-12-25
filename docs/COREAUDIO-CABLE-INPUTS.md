# Cable inputs without USB isochronous transfers

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

The Virtual Cables preview uses the existing virtual Bluetooth A2DP playback
peer for Cable N Input. Decoded PCM follows the cable routing graph into a
per-destination process. A Core Audio process tap of that process is exposed
through a public aggregate device named Cable N Output. Applications can
select it as an audio input. The tap is muted at the hardware output.

This is a Core Audio aggregate input. It is not a Bluetooth HFP microphone.
It does not transport microphone samples through SCO/eSCO and does not
provide a Bluetooth microphone profile to other computers. The A2DP side
still requires successful Bluetooth controller attachment and connection.
A physical Bluetooth headset or separate microphone normally uses HFP
SCO/eSCO on Bluetooth Classic. A separate device does not remove that
requirement. LE Audio uses isochronous streams and depends on host support.

Apple documents process taps as aggregate inputs from macOS 14.2 onward.
The app declares NSAudioCaptureUsageDescription. macOS may request system
audio recording permission. App Store review and distribution entitlement
approval have not been established by the development build.

## Verification

Run the signed preview's isolated system-input test with

    bash "Virtual Cables/Mac/Tests/Smoke-CoreAudio-Tap.sh"

The test creates a short-lived input, feeds a 440 Hz tone into the signed
app's helper and reads it from an independent process. It leaves system
default routes unchanged. It fails on an ambiguous Cable 1 Output device.
The app's --bluetooth-multi-smoke 1 additionally requires a successful
macOS Bluetooth controller initialization and a working A2DP route.

The CoreAudio Preview passed the isolated input test at 440 Hz, RMS 0.173
and tone fraction 1.0. The full Bluetooth smoke on this Mac failed before
HCI initialization. End-to-end Bluetooth audio and App Store deployment
remain unverified.

## Output experiment

A local Core Audio experiment creates a public aggregate output backed by
the current default output hardware. A device-scoped global process tap
captures audio routed to this aggregate and mutes its hardware playback.
A second, private aggregate reads the tap. The experiment received a
440 Hz test signal at peak 0.1 on the test Mac. It destroys all temporary
objects on normal exit.

The experiment is in `Virtual Cables/Mac/Tests/CoreAudioSpeakerProbe.m`.
It demonstrates the HAL mechanism. The production speaker routing, multi-app
isolation, clock handling, cleanup on crashes, and sandbox/App Store behavior
still need integration and verification. The aggregate needs an available
output subdevice.

## USB-backed aggregate experiment

The UAC2 fixture was renamed `Cable Backend 1 (Internal)` and used as the
output subdevice for an aggregate named `Cable 1 Input`. The aggregate and
its device-scoped tap could be created. Starting output failed with
AudioQueue status 35 (an earlier run returned -66680), and no native ISO
requests were observed. One start attempt timed out. Temporary aggregates
were removed after the tests.

Run the bounded experiment with

    python3 "Virtual Cables/Mac/Tests/Smoke-USB-Aggregate.py"

It requires the existing signed USB/IP host client in
`.mac-toolchain/mac-prototype`. The script saves USB traces under
`.mac-toolchain/usb-aggregate-probe`. The USB-backed aggregate is not
enabled in the app because its audio stream did not start. Naming a USB
device Internal does not hide it from macOS sound settings. A private
aggregate can be hidden from other clients, but this does not hide the
underlying public USB device.

Two simultaneous device-scoped aggregate taps using the same default physical
output were tested locally. Both output queues and both tap readers started.
The first measured 440 Hz with negligible 660 Hz, the second measured 660 Hz
with negligible 440 Hz. The taps used CATapMuted. This is a two-device
experiment, not a guarantee for every device or arbitrary cable counts.
