# Virtual speaker test experiment

## Scope

This test build presents an emulated USB Bluetooth controller and a virtual
A2DP speaker to the native macOS Bluetooth stack. The only verified live audio
result is A2DP playback to the virtual speaker. It is an experiment for the
development Mac, not a general-purpose Bluetooth audio driver.

## Evidence

- macOS imported and initialized the virtual controller in the test setup.
- The A2DP peer received 315 media packets in a live Test Audio run. Decoded
  PCM measured about 440.6 Hz at −23.1 dBFS.
- HFP service negotiation and synchronous link setup have been observed.
- HFP microphone audio is not verified. The latest isolated input probe
  measured digital silence while the controller queued SCO input packets;
  macOS did not submit USB/IP reads to the SCO endpoint.

The packet counts and PCM measurement show the A2DP data path in that run.
They do not prove that HFP audio works or that the speaker path is stable on
other Macs. The run-correlated details are in
[`HFP-TRANSPORT-STATUS.md`](HFP-TRANSPORT-STATUS.md) and the original
controller project's audio matrix.

## Package and install

The 0.1.0 package is Developer ID signed, accepted by Apple's notary service,
stapled, and accepted by Gatekeeper on this Mac. It contains no AudioDriverKit
extension, private TCC helper, credentials, raw Bluetooth captures, or local
build logs. Notarization validates the package signature and security checks;
it does not validate the HFP microphone path.

The final notarized ZIP has SHA-256
`0604b3cf17290a939b2ccc595aab3c2b9fca0a80aa3133f1cb303902d324f016`.

## Next audio milestone

Keep the speaker result and the HFP microphone result separate. A future HFP
release needs a live input probe with nonzero PCM and run-correlated USB/SCO
transport evidence before it can claim a working Bluetooth microphone.
