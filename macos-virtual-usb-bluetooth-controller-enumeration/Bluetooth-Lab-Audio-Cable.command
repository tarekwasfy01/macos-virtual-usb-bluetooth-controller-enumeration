#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"

# One-cable end-to-end session:
#   Cable 1 Input  = Bluetooth A2DP speaker / macOS audio output
#   Cable 1 Output = Bluetooth HFP microphone / macOS audio input
# The attach step uses a local sudo prompt in this Terminal. No password is
# stored by this launcher.
exec /usr/bin/python3 "$ROOT/tools/Bluetooth-Lab.py" \
  --audio-cables 1 \
  --adopt-seconds 120 \
  --connect-cable 1 \
  --pair-before-connect
