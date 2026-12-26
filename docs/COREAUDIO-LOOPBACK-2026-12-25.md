# Local CoreAudio loopback check

The device named Virtual Cables Local Loopback was selected explicitly for
both input and output. System defaults were unchanged.

An initial run timed out after the input-start marker. A subsequent process
sample showed active AudioQueue output callbacks and the main thread sleeping
in the test interval. The next run and three sequential repetitions passed.
The three repetitions measured approximately -23.01 dBFS, 440 Hz, with
tone fraction at least 0.99999 and no enqueue errors.

This verifies the local virtual device only. The current CoreAudio inventory
contained no Bluetooth audio device. HFP transport and a physical headset
remain unverified. A sporadic startup timeout was observed and its cause is
unknown. The probe watchdog bounds its runtime.
