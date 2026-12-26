#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="$ROOT/.mac-toolchain/Bluetooth-Connect"
"$ROOT/tools/Build-Bluetooth-Connect.sh" "$BIN"
exec "$BIN" "$@"
