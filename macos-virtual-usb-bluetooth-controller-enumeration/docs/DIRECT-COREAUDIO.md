# Direct Core Audio routing

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

The server can route cable audio through Core Audio taps without USB
isochronous transfers. This mode publishes `Cable N Input` for playback and
`Cable N Output` for recording. PCM travels from the playback tap through the
route graph to the recording tap. Bluetooth HFP transport is not used by this
direct route.

Build the Go server and use the `CableSpeakerTap` and `CableTapInput` helpers
from the Virtual Cables macOS build. The helpers require macOS 14.2 or newer and
system audio recording permission. Supply a route file such as

```json
{"count":1,"routes":[{"mode":"pair","inputs":[1],"outputs":[1],"active":0}]}
```

Start the server with `--audio-cable-pairs 1 --cable-routes-file FILE
--cable-tap-helper PATH/To/CableTapInput --cable-speaker-helper
PATH/To/CableSpeakerTap --console`. Select the published devices in the source
and destination applications. The server also listens for USB/IP connections.
Route changes are picked up from the route file while it runs.

## Local measurement

On the development Mac, a three-second 440 Hz probe reported 164,864 captured
frames per channel, RMS 0.064411 and tone fraction 0.9986. The playback helper
reported peak 0.100000 and the recording helper peak 0.099976. No USB/IP client
was attached during this measurement.

The probe selected the highest matching device ID because stale devices with
duplicate names were present. This limits attribution to a specific endpoint.
One earlier startup also failed at `AudioDeviceStart` with status 1852797029.
The following run succeeded. Raw logs remain local.
