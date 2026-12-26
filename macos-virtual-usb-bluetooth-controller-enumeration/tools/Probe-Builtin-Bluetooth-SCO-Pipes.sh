#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WORKSPACE_ROOT="$(cd "$PROJECT_ROOT/../.." && pwd)"
HELPER="$WORKSPACE_ROOT/.mac-toolchain/bluetooth-adoption-matrix/intel-bt-capture"
SOURCE="$SCRIPT_DIR/Probe-USB-Bluetooth-Interface.m"
OUT_ROOT="$WORKSPACE_ROOT/.mac-toolchain/bluetooth-adoption-matrix"

if [[ ! -x "$HELPER" ]]; then
  echo "Missing capture helper: $HELPER" >&2
  exit 1
fi
if [[ ! -f "$SOURCE" ]]; then
  echo "Missing IOUSBLib probe source: $SOURCE" >&2
  exit 1
fi

mkdir -p "$OUT_ROOT"
RUN_DIR="$(mktemp -d "$OUT_ROOT/builtin-sco-pipes.XXXXXX")"
CAPTURE_LOG="$RUN_DIR/capture.log"
PROBE_LOG="$RUN_DIR/physical-sco-pipes.txt"
PROBE_BIN="$RUN_DIR/probe-usb-bt-interface"
CAPTURE_PID=""

cleanup() {
  if [[ -n "$CAPTURE_PID" ]] && kill -0 "$CAPTURE_PID" 2>/dev/null; then
    wait "$CAPTURE_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT INT TERM

echo "Building a descriptor/pipe-only IOUSBLib probe…"
clang -Wall -Wextra "$SOURCE" -framework IOKit -framework CoreFoundation -o "$PROBE_BIN"

echo "Authenticate sudo once; Bluetooth will briefly disconnect while the internal USB device is captured."
sudo -v

echo "Capturing the internal 8087:0032 device for 20 seconds…"
sudo -n "$HELPER" --capture --seconds 20 >"$CAPTURE_LOG" 2>&1 &
CAPTURE_PID=$!

opened=0
for _ in $(seq 1 100); do
  if /usr/bin/grep -q "Capture opened" "$CAPTURE_LOG"; then
    opened=1
    break
  fi
  if ! kill -0 "$CAPTURE_PID" 2>/dev/null; then
    break
  fi
  sleep 0.1
done

if [[ "$opened" != 1 ]]; then
  echo "Capture did not open. Helper output:" >&2
  /bin/cat "$CAPTURE_LOG" >&2
  exit 1
fi

echo "Reading interface 0 HCI pipes and interface 1 SCO alternate settings 0–6; no HCI command or audio data is sent."
set +e
sudo -n "$PROBE_BIN" --vendor 0x8087 --product 0x0032 --exact-check --sco-alt-matrix >"$PROBE_LOG" 2>&1
PROBE_STATUS=$?
set -e

wait "$CAPTURE_PID" || true
CAPTURE_PID=""
trap - EXIT INT TERM

cat >"$RUN_DIR/meta.txt" <<EOF
host_os=$(/usr/bin/sw_vers -productVersion)
capture_helper=$HELPER
probe_mode=physical 8087:0032 interface 0 HCI pipes plus interface 1 SCO alternate settings
hci_commands_sent=0
probe_exit_status=$PROBE_STATUS
captured_at=$(/bin/date '+%Y-%m-%d %H:%M:%S %z')
EOF

echo
echo "Physical Bluetooth interface pipe probe complete. Logs: $RUN_DIR"
echo "Capture helper: $CAPTURE_LOG"
echo "IOUSBLib results: $PROBE_LOG"
echo "Relevant results:"
/usr/bin/grep -E 'INTERFACE registry=.*vidpid=8087:0032 if=[01]|exact-check (open=|result=|suggested-endpoint-addresses=|close=)|exact-pipe |exact-sco-check open=|exact-sco-alt=[0-6] (pipe=[12] status=|select=)|exact-sco-check result=|exact-sco-check close=|endpoint alt=' "$PROBE_LOG" || true

python3 - "$PROBE_LOG" "$RUN_DIR/summary.json" <<'PY'
import json
import re
import sys
from pathlib import Path

source = Path(sys.argv[1]).read_text(errors="replace")
target = Path(sys.argv[2])
pipe_queries = [
    {
        "alternate_setting": int(alt),
        "pipe_ref": int(pipe),
        "ior_return": f"0x{status.lower()}",
        "description": description,
        "direction": int(direction),
        "endpoint_number": int(number),
        "transfer_type": int(transfer_type),
        "max_packet_size": int(packet),
        "interval": int(interval),
    }
    for alt, pipe, status, description, direction, number, transfer_type, packet, interval in re.findall(
        r"exact-sco-alt=(\d+) pipe=(\d+) status=0x([0-9a-fA-F]{8}) \((.*)\) direction=(\d+) number=(\d+) type=(\d+) packet=(\d+) interval=(\d+)",
        source,
    )
]
failures = [row for row in pipe_queries if row["ior_return"] != "0x00000000"]
selected = [
    {
        "alternate_setting": int(alt),
        "select_ior_return": f"0x{status.lower()}",
        "selected_alternate": int(current),
        "current_alternate_ior_return": f"0x{current_status.lower()}",
        "endpoint_count": int(endpoints),
        "endpoint_count_ior_return": f"0x{endpoint_status.lower()}",
        "bluetooth_conformance_result": result,
    }
    for alt, status, current, current_status, endpoints, endpoint_status, result in re.findall(
        r"exact-sco-alt=(\d+) select=0x([0-9a-fA-F]{8}) current=(\d+)\(0x([0-9a-fA-F]{8})\) endpoints=(\d+)\(0x([0-9a-fA-F]{8})\) result=(PASS|FAIL)", source,
    )
]
exact_pipe_rows = [
    {
        "pipe_ref": int(pipe),
        "ior_return": f"0x{status.lower()}",
        "description": description,
        "direction": int(direction),
        "endpoint_number": int(number),
        "transfer_type": int(transfer_type),
        "max_packet_size": int(packet),
        "interval": int(interval),
    }
    for pipe, status, description, direction, number, transfer_type, packet, interval in re.findall(
        r"exact-pipe pipe=(\d+) status=0x([0-9a-fA-F]{8}) \((.*)\) direction=(\d+) number=(\d+) type=(\d+) packet=(\d+) interval=(\d+)",
        source,
    )
]
descriptor_endpoints = [
    {
        "alternate_setting": int(alt),
        "endpoint_address": f"0x{address.upper()}",
        "transfer_type": int(transfer_type),
        "max_packet_size": int(packet),
        "interval": int(interval),
    }
    for alt, address, transfer_type, packet, interval in re.findall(
        r"endpoint alt=(\d+) address=([0-9a-fA-F]{2}) transferType=(\d+) maxPacket=(\d+) interval=(\d+)",
        source,
    )
]
hci_open = re.search(r"exact-check open=0x([0-9a-fA-F]{8})", source)
hci_result = re.search(r"exact-check result=(PASS|FAIL)", source)
sco_open = re.search(r"exact-sco-check open=0x([0-9a-fA-F]{8})", source)
active_queries = [row for row in pipe_queries if row["alternate_setting"] > 0]
active_failures = [row for row in active_queries if row["ior_return"] != "0x00000000"]
active_non_iso = sorted({row["alternate_setting"] for row in active_queries
                         if row["ior_return"] == "0x00000000" and row["transfer_type"] != 1})
selected_ok = [row["alternate_setting"] for row in selected if row["select_ior_return"] == "0x00000000"]
active_alts = sorted({row["alternate_setting"] for row in active_queries})
def active_alt_pipe_pair_passes(alt):
    rows = [row for row in active_queries if row["alternate_setting"] == alt]
    good = [row for row in rows if row["ior_return"] == "0x00000000"]
    return (len(good) == 2 and len({row["pipe_ref"] for row in good}) == 2
            and {row["direction"] for row in good} == {0, 1}
            and {row["endpoint_number"] for row in good} == {3}
            and all(row["max_packet_size"] > 0 for row in good))
active_pipe_pairs_passed = bool(active_alts) and all(active_alt_pipe_pair_passes(alt) for alt in active_alts)
active_iso_pairs_passed = active_pipe_pairs_passed and all(
    row["transfer_type"] == 1 for row in active_queries if row["ior_return"] == "0x00000000"
)
if any(row["ior_return"] == "0xe0004061" for row in active_failures):
    status = "pipe-ref-not-recognized"
elif active_non_iso:
    status = "active-pipes-present-but-not-isochronous"
elif active_failures:
    status = "active-pipe-query-failed"
elif "exact-sco-check result=PASS" in source:
    status = "active-isochronous-pipe-properties-pass"
elif "exact-sco-check open=0x" in source:
    status = "probe-incomplete-or-conformance-failed"
else:
    status = "probe-output-unrecognized"
result = {
    "reference_device": "8087:0032",
    "interfaces_probed": [0, 1],
    "transfer_data_sent": False,
    "hci_commands_sent": False,
    "status": status,
    "hci_interface": {
        "open_ior_return": f"0x{hci_open.group(1).lower()}" if hci_open else None,
        "result": hci_result.group(1) if hci_result else "not-measured",
        "pipe_properties": exact_pipe_rows,
    },
    "sco_interface": {
        "open_ior_return": f"0x{sco_open.group(1).lower()}" if sco_open else None,
        "pipe_queries": pipe_queries,
        "pipe_failures": failures,
        "active_pipe_queries": active_queries,
        "active_pipe_failures": active_failures,
        "active_alternates_with_non_isochronous_pipes": active_non_iso,
        "active_alternate_pipe_queries_succeeded": active_pipe_pairs_passed,
        "active_alternate_isochronous_pipe_properties_passed": active_iso_pairs_passed,
        "bluetooth_conformance_check_passed": "exact-sco-check result=PASS" in source,
        "selected_alternates": selected_ok,
        "alternate_setting_select_results": selected,
    },
    "descriptor_endpoints": descriptor_endpoints,
    "pipe_failures": failures,
    "alternate_setting_select_results": selected,
}
target.write_text(json.dumps(result, indent=2) + "\n")
PY

echo
echo "Probe exit status: $PROBE_STATUS"
echo "Machine-readable summary: $RUN_DIR/summary.json"
exit "$PROBE_STATUS"
