# Bluetooth audio device lifetime diagnosis

## Latest probe

The latest live probe reported 275 output callbacks, three output enqueue
errors (`-66632`), 216,864 captured input samples, and zero input energy.
Apple identifies `-66632` as `kAudioQueueErr_EnqueueDuringReset`. This is a
Core Audio queue/routing reset error; the zero microphone level remains
consistent with the missing SCO payloads already documented in
`HFP-TRANSPORT-STATUS.md`.

The GUI, USB/IP server, and privileged controller-capture process were still
running when CoreAudio stopped listing the Bluetooth cable peers. The probe
had exited after stopping and disposing its own AudioQueues. It did not stop
the app, server, or controller capture. The route helper verified SDP and
CoreAudio, then exited. It did not explicitly call `closeConnection`, but its
IOBluetooth device reference ended with the helper process.

## Source changes

The GUI now retains one successful IOBluetooth helper per cable direction for
the active Bluetooth session. The helper stays in its run loop after the
verification step and reports `CONNECTION held open=yes`; the GUI owns the
child process and terminates it only when the Bluetooth session stops or the
app exits. Diagnostics include the number of retained helpers.

The audio probe now starts HFP input first, waits briefly for its first input
callback, and starts output after that route transition can settle. It labels
`-66632` as `kAudioQueueErr_EnqueueDuringReset` in its JSON output.

Both changes type-check and a universal app was built and signed with the
local Apple Development profile. The installed app has not yet been replaced,
so live persistence is not verified. A forced-pair attempt did not receive a
pairing callback on this host and is not part of this fix. The latest probe
still measured silence, and bidirectional HFP audio remains unverified.
