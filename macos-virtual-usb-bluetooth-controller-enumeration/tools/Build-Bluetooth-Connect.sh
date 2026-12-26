#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/.mac-toolchain/Bluetooth-Connect}"
mkdir -p "$(dirname "$OUT")"
SDK="$(xcrun --sdk macosx --show-sdk-path)"
xcrun --sdk macosx clang -fobjc-arc -isysroot "$SDK" -mmacosx-version-min=12.0 \
  "$ROOT/tools/Bluetooth-Connect.m" -framework Foundation -framework IOBluetooth -framework CoreAudio -o "$OUT"
printf 'Built %s\n' "$OUT"
