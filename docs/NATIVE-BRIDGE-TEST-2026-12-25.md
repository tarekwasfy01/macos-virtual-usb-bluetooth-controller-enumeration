# Native bridge virtual-device test

The bridge started on both virtual endpoints. A one-way test injected 440 Hz
into Virtual Cables Local Loopback and routed its input to MacUSBIP Audio.
Bridge counters showed a peak of 0.1 and approximately 48,000 rendered samples
per second. The receiving MacUSBIP input remained silent.

The reverse test showed callbacks and rendered samples but no source signal.
A separate direct MacUSBIP Audio self-loopback test also produced silence.
Consequently MacUSBIP Audio is not a suitable proven loopback endpoint for
this measurement. The test verifies signal arrival and rendering in the
forward bridge queue, with end-to-end delivery still unverified.

No Bluetooth device was available for a physical HFP test. All test processes
were stopped. The bridge now supports `--one-way` for isolated diagnostics and
logs per-second sample counts and peak levels.
