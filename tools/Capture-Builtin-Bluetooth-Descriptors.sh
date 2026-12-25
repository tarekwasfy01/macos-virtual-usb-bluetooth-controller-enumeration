#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORKSPACE_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
HELPER="$WORKSPACE_ROOT/.mac-toolchain/bluetooth-adoption-matrix/intel-bt-capture"
SOURCE="$SCRIPT_DIR/Test-Intel-Bluetooth-Capture.m"
STAMP="$(date '+%Y%m%d-%H%M%S')"
OUTPUT="$HOME/Desktop/builtin-usb-descriptors-$STAMP.txt"

mkdir -p "$(dirname "$HELPER")"
if [[ ! -x "$HELPER" || "$SOURCE" -nt "$HELPER" ]]; then
  xcrun clang -fobjc-arc -Wall -Wextra -Werror -framework Foundation \
    -framework IOUSBHost -framework IOKit "$SOURCE" -o "$HELPER"
fi

echo "Capturing the built-in controller's cached USB descriptors for 3 seconds."
echo "Bluetooth may briefly disconnect; no HCI commands are sent by this probe."
echo "Output: $OUTPUT"
sudo "$HELPER" --capture --dump-descriptors --seconds 3 >"$OUTPUT"
echo "Descriptor capture complete: $OUTPUT"
grep -E '^(device|configuration|bos) length=|^interface |^endpoint ' "$OUTPUT" || true
