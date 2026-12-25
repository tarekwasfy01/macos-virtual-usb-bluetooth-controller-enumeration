#!/bin/bash
set -euo pipefail

tools_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$tools_dir/../../.." && pwd)"
output="$root/.mac-toolchain/bluetooth-adoption-matrix"
helper="$output/intel-bt-capture"
report="$tools_dir/Report-Bluetooth-Controllers.py"
mkdir -p "$output"
run="$(mktemp -d "$output/intel-capture.XXXXXX")"
printf 'Logs: %s\n' "$run"

if [[ ! -x "$helper" || "$tools_dir/Test-Intel-Bluetooth-Capture.m" -nt "$helper" ]]; then
  xcrun clang -fobjc-arc -Wall -Wextra -Werror -framework Foundation \
    -framework IOUSBHost -framework IOKit "$tools_dir/Test-Intel-Bluetooth-Capture.m" -o "$helper"
fi

snapshot() {
  date '+%Y-%m-%dT%H:%M:%S%z' >"$run/$1.time"
  /usr/sbin/ioreg -r -n AppleUSB20XHCIPort@14c00000 -l -w0 -d 5 >"$run/$1.ioreg"
  /usr/bin/python3 "$report" >"$run/$1.json" 2>"$run/$1.err"
}

if [[ "${1:-}" == "--baseline" ]]; then
  snapshot before
  cat "$run/before.json"
  exit
fi
if [[ $# != 0 ]]; then
  echo "Usage: $0 [--baseline]" >&2
  exit 2
fi

sudo -v
/usr/bin/log stream --style compact --level debug --predicate 'process == "bluetoothd"' \
  >"$run/bluetoothd.log" 2>"$run/bluetoothd.err" &
logger=$!
trap 'kill "$logger" 2>/dev/null || true' EXIT
snapshot before
sudo -n "$helper" --capture --seconds 20 >"$run/capture.log" 2>&1 &
child=$!
for i in {1..40}; do
  if /usr/bin/grep -q 'Capture opened' "$run/capture.log"; then
    snapshot during
    break
  fi
  if ! kill -0 "$child" 2>/dev/null; then break; fi
  sleep 0.1
done
status=0
wait "$child" || status=$?
snapshot after
sleep 5
snapshot recovered
cat "$run/capture.log"
/usr/bin/python3 - "$run" <<'PY'
import json
import sys
from pathlib import Path

folder = Path(sys.argv[1])
print("Phase        Intel on bus   bluetoothd owns Intel   Active controller token")
for phase in ("before", "during", "after", "recovered"):
    path = folder / (phase + ".json")
    if not path.is_file():
        print(f"{phase:<12} no sample")
        continue
    state = json.loads(path.read_text())
    intel = next((d for d in state["usb_bluetooth_class_devices"] if d["id"] == "8087:0032"), None)
    owner = intel["bluetoothd_exclusive_owner"] if intel else False
    token = (state["system_controller"] or {}).get("token") or "unavailable"
    print(f"{phase:<12} {str(bool(intel)):<14} {str(owner):<25} {token}")
PY
exit "$status"
