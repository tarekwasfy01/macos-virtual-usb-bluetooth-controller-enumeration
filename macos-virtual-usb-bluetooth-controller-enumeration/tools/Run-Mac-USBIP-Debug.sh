#!/bin/bash
set -euo pipefail

VBT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PROJECT_ROOT="$(cd "$VBT_ROOT/../.." && pwd)"
APP="${VBT_DEBUG_APP:-$VBT_ROOT/.mac-toolchain/debug-results/Local Bluetooth HCI Debug.app}"
PORT="${VBT_DEBUG_PORT:-43246}"
DURATION="${VBT_DEBUG_DURATION:-8}"
USB_SPEED="${VBT_USB_SPEED:-high}"
RUN_DIR="$VBT_ROOT/.mac-toolchain/debug-results/run-$(date -u +%Y%m%dT%H%M%SZ)"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "Run this diagnostic on macOS." >&2
  exit 2
fi
if [[ ! -x "$APP/Contents/MacOS/usbip-client-host" ]]; then
  echo "Missing signed local debug app: $APP" >&2
  echo "Set VBT_DEBUG_APP to a profile-backed app containing usbip-client-host." >&2
  exit 2
fi
if [[ ! -f "$PROJECT_ROOT/.mac-toolchain/env.sh" ]]; then
  echo "Missing project Go toolchain: $PROJECT_ROOT/.mac-toolchain/env.sh" >&2
  exit 2
fi

source "$PROJECT_ROOT/.mac-toolchain/env.sh"
cd "$VBT_ROOT"
mkdir -p "$RUN_DIR/server-output"
go test -race ./src/...
go build -o "$RUN_DIR/vbt-emulator" ./src
codesign --verify --deep --strict "$APP"

CLIENT_PID=0
SERVER_PID=0
LOG_PID=0
BULK_SERIALIZED_SMOKE_OK=0
cleanup() {
  if [[ "$CLIENT_PID" -gt 0 ]]; then kill -INT "$CLIENT_PID" 2>/dev/null || true; fi
  if [[ "$SERVER_PID" -gt 0 ]]; then kill "$SERVER_PID" 2>/dev/null || true; fi
  if [[ "$LOG_PID" -gt 0 ]]; then kill "$LOG_PID" 2>/dev/null || true; fi
}
trap cleanup EXIT INT TERM

SERVER_ARGS=(--listen "127.0.0.1:$PORT" --console --verbose --usb-speed "$USB_SPEED")
if [[ "${VBT_SCO_TEST_TONE:-0}" == 1 ]]; then SERVER_ARGS+=(--sco-test-tone); fi

log stream --style compact --level debug \
  --predicate '(senderImagePath CONTAINS "AppleUSBUserHCI" OR senderImagePath CONTAINS "IOUSBHost" OR process == "bluetoothd" OR subsystem == "com.apple.bluetooth")' \
  >"$RUN_DIR/macos-system.log" 2>&1 & LOG_PID=$!

"$RUN_DIR/vbt-emulator" "${SERVER_ARGS[@]}" \
  --output "$RUN_DIR/server-output" >"$RUN_DIR/server.log" 2>&1 & SERVER_PID=$!

ready=0
for _ in $(seq 1 80); do
  if nc -z 127.0.0.1 "$PORT" 2>/dev/null; then ready=1; break; fi
  sleep 0.1
done
if [[ "$ready" != 1 ]]; then
  echo "USB/IP server failed to listen; see $RUN_DIR/server.log" >&2
  exit 1
fi

VCOM_USBIP_TRACE_CI=1 \
VCOM_USBIP_TRACE_RAW_HCI=1 \
VCOM_USBIP_TRACE_AUDIO=1 \
VCOM_USBIP_PERF=1 \
  "$APP/Contents/MacOS/usbip-client-host" --server "127.0.0.1:$PORT" --attach 1-1 \
  >"$RUN_DIR/client.log" 2>&1 & CLIENT_PID=$!

sleep 2
DIAGNOSTIC="$APP/Contents/MacOS/usbip-client-host"
if "$DIAGNOSTIC" --configure-usb-device cafe:4011:1 \
  >"$RUN_DIR/configure-device.json" 2>"$RUN_DIR/configure-device.err"; then
  if ! "$DIAGNOSTIC" --probe-usb-interface cafe:4011:1:0:0 \
    >"$RUN_DIR/hci-transport.json" 2>"$RUN_DIR/hci-transport.err"; then
    echo "HCI transport smoke failed; see hci-transport.json/.err" >&2
  fi
  if ! "$DIAGNOSTIC" --probe-usb-interface cafe:4011:1:0:1 \
    >"$RUN_DIR/bulk-serialized.json" 2>"$RUN_DIR/bulk-serialized.err"; then
    echo "Bulk Serialization smoke failed; see bulk-serialized.json/.err" >&2
  elif python3 - "$RUN_DIR/bulk-serialized.json" <<'PY'
import json
import sys

try:
    result = json.load(open(sys.argv[1], encoding="utf-8"))
except (OSError, json.JSONDecodeError):
    raise SystemExit(1)

required = (
    "bulkSerializedHCIResetAccepted",
    "bulkSerializedHCIEventReceived",
    "bulkSerializedACLCreateCommandAccepted",
    "bulkSerializedACLCommandStatusReceived",
    "bulkSerializedACLConnectionComplete",
    "bulkSerializedSCOSetupCommandAccepted",
    "bulkSerializedSCOCommandStatusReceived",
    "bulkSerializedSCOConnectionComplete",
    "bulkSerializedSCOStreamReceived",
    "bulkSerializedSCOStreamToneDetected",
    "bulkSerializedSCOStreamPayloadNonzero",
    "bulkSerializedSCOPacketAccepted",
)
if not all(result.get(key) is True for key in required):
    print("Missing successful bulk HCI/SCO fields; the signed probe may be stale or did not run the Bulk Serialization path.", file=sys.stderr)
    raise SystemExit(1)
if result.get("bulkSerializedSCOStreamPackets") != 80:
    print("The signed probe did not receive all 80 consecutive SCO packets.", file=sys.stderr)
    raise SystemExit(1)
frequency = result.get("bulkSerializedSCOStreamDecodedFrequencyHz")
if not isinstance(frequency, (int, float)) or not 350 <= frequency <= 530:
    print(f"Decoded SCO tone frequency is invalid: {frequency!r}", file=sys.stderr)
    raise SystemExit(1)
PY
  then
    BULK_SERIALIZED_SMOKE_OK=1
  else
    echo "Bulk Serialization is NOT verified by this run; inspect bulk-serialized.json and rebuild the signed probe if its fields are missing." >&2
  fi
  for ALT in 1 2 3 4 5; do
    if ! "$DIAGNOSTIC" --probe-usb-interface "cafe:4011:1:1:$ALT" \
      >"$RUN_DIR/sco-alt-$ALT.json" 2>"$RUN_DIR/sco-alt-$ALT.err"; then
      echo "SCO alternate $ALT probe did not complete; see sco-alt-$ALT.json/.err" >&2
    fi
  done
else
  echo "USB configuration diagnostic failed; see configure-device.json/.err" >&2
fi
ioreg -p IOUSB -l -w0 >"$RUN_DIR/ioreg-usb.txt" 2>&1 || true
ioreg -r -c IOUSBHostInterface -l -w0 >"$RUN_DIR/ioreg-interfaces.txt" 2>&1 || true
system_profiler SPUSBDataType >"$RUN_DIR/system-profiler-usb.txt" 2>&1 || true
system_profiler SPBluetoothDataType >"$RUN_DIR/system-profiler-bluetooth.txt" 2>&1 || true
sleep "$DURATION"
cleanup
wait "$CLIENT_PID" 2>/dev/null || true
wait "$SERVER_PID" 2>/dev/null || true
wait "$LOG_PID" 2>/dev/null || true
CLIENT_PID=0; SERVER_PID=0; LOG_PID=0
trap - EXIT INT TERM

printf 'Diagnostic files: %s\n' "$RUN_DIR"
printf '\nUSB/IP controls and replies:\n'
rg 'USB CONTROL DONE|USB SET_CONFIGURATION|USB SET_INTERFACE|HCI COMMAND RX' "$RUN_DIR/server.log" || true
printf '\nNative HCI lifecycle:\n'
rg 'HCI CMD RAW|device-created|endpoint-created' "$RUN_DIR/client.log" || true
printf '\nPublic USB host API diagnostics:\n'
cat "$RUN_DIR/configure-device.json" 2>/dev/null || true
cat "$RUN_DIR/hci-transport.json" 2>/dev/null || true
cat "$RUN_DIR/bulk-serialized.json" 2>/dev/null || true
for ALT in 1 2 3 4 5; do cat "$RUN_DIR/sco-alt-$ALT.json" 2>/dev/null || true; done

if [[ "$BULK_SERIALIZED_SMOKE_OK" != 1 ]]; then
  echo "Native macOS Bulk HCI/SCO smoke test did not pass; Go-side USB/IP tests are separate." >&2
  exit 1
fi
printf '\nVirtual USB registry match:\n'
rg -n -i -C 3 'Virtual Bluetooth|cafe|4011|4012' "$RUN_DIR/ioreg-usb.txt" "$RUN_DIR/system-profiler-usb.txt" || true
printf '\nVirtual interface match:\n'
rg -n -i -C 2 'Virtual Bluetooth|cafe|4011|4012' "$RUN_DIR/ioreg-interfaces.txt" || true
