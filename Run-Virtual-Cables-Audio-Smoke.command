#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
exec /usr/bin/python3 "$ROOT/tools/Run-Virtual-Cables-Bluetooth-Handoff.py" --developer --direct-audio-test "$@"
