# Virtual Bluetooth Audio Cables test experiment

This build is a virtual Bluetooth speaker experiment. Add a cable and select
**Attach Bluetooth**. macOS may request Bluetooth permission. The app starts
the virtual USB Bluetooth controller and connects its A2DP speaker peer.
Choose **Cable N Input** as the playback device to send audio to the virtual
speaker.

The live A2DP speaker path has been measured on the development Mac. HFP
service and SCO setup are implemented, but HFP microphone audio has not been
verified. Do not select **Cable N Output** as a working microphone yet. The
latest findings are in [`RELEASE-EXPERIMENT.md`](RELEASE-EXPERIMENT.md).

Select **Detach Bluetooth** to end a session. Attach can capture and restart
the macOS Bluetooth service; use it only on the designated test Mac. The
package does not represent a production Bluetooth driver.
## Microphone permission

The microphone button first requests permission through AVFoundation. If macOS
denies the request, the local compatibility build can invoke a separate helper
restricted to this app's microphone service. The helper uses the private
`TCCAccessSetForBundle` API and the private TCC manager entitlement. This is
unsupported by Apple and may only work on systems where that entitlement is
honored. The app checks the resulting authorization state before showing success.

The helper runs only after the microphone button is pressed. It does not change
other permissions or boot settings. Builds containing this helper are intended
for local testing and are unsuitable for App Store distribution.
