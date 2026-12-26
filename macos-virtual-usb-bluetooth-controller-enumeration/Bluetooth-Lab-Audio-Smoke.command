#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"

cat <<'TEXT'
Virtual Bluetooth Audio smoke run

This test briefly captures the built-in Bluetooth USB controller so bluetoothd
can select the virtual USB/IP controller. macOS will ask for your administrator
password in this Terminal. Pair “Cable 1 Input” and “Cable 1 Output” when asked.

At the bt-lab> prompt, run:
  probe 5
  record-input 5 1

Expected: probe reports increasing SBC bytes and decoded 440 Hz PCM;
record-input reports nonzero 440 Hz PCM RMS from the virtual HFP microphone.
Run “server stop” when finished to release USB/IP and the capture helper.
TEXT

exec /usr/bin/python3 "$ROOT/tools/Bluetooth-Lab.py" \
  --audio-cables 1 \
  --sco-input-test-tone \
  --adopt-seconds 120 \
  --connect-cable 1 \
  --pair-before-connect
