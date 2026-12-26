#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORKSPACE_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
HELPER="$WORKSPACE_ROOT/.mac-toolchain/bluetooth-adoption-matrix/intel-bt-capture"
SOURCE="$SCRIPT_DIR/Test-Intel-Bluetooth-Capture.m"
STAMP="$(date '+%Y%m%d-%H%M%S')"
OUTPUT="$HOME/Desktop/builtin-intel-fc05-$STAMP.txt"

mkdir -p "$(dirname "$HELPER")"
if [[ ! -x "$HELPER" || "$SOURCE" -nt "$HELPER" ]]; then
  xcrun clang -fobjc-arc -Wall -Wextra -Werror -framework Foundation \
    -framework IOUSBHost -framework IOKit "$SOURCE" -o "$HELPER"
fi

echo "Capturing the internal Intel controller's read-only FC05/FF version response."
echo "The script briefly captures USB; Bluetooth may disconnect for a few seconds."
echo "FC05 only reads firmware/version TLVs; no firmware upload or reset is sent."
echo "Output: $OUTPUT"
sudo "$HELPER" --capture --probe-intel-version >"$OUTPUT"
echo "Capture complete: $OUTPUT"
cat "$OUTPUT"
