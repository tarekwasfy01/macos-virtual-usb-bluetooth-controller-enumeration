#!/bin/bash
set -euo pipefail

if [[ $# != 6 ]]; then
  echo "Usage: $0 developer-client sandboxed-client standard-server composite-server legacy-server output-dir" >&2
  exit 2
fi

developer=$1 sandboxed=$2 standard=$3 composite=$4 legacy=$5 output=$6
port=${VBT_MATRIX_PORT:-43391}
mkdir -p "$output"

run_case() (
  local name=$1 client=$2 server=$3 speed=$4
  shift 4
  if [[ " ${VBT_MATRIX_CASES:-$name} " != *" $name "* ]]; then return; fi
  local dir="$output/$name" server_pid="" client_pid="" log_pid=""
  mkdir -p "$dir"
  cleanup() {
    local pid
    for pid in "$client_pid" "$server_pid" "$log_pid"; do
      if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; fi
    done
    for pid in "$client_pid" "$server_pid" "$log_pid"; do
      if [[ -n "$pid" ]]; then wait "$pid" 2>/dev/null || true; fi
    done
  }
  trap cleanup EXIT

  /usr/bin/log stream --style compact --level debug --predicate 'process == "bluetoothd"' \
    >"$dir/bluetoothd.log" 2>&1 & log_pid=$!
  "$server" --listen "127.0.0.1:$port" --console --verbose --usb-speed "$speed" \
    --output "$dir/server-output" "$@" >"$dir/server.log" 2>&1 & server_pid=$!
  local attempt
  for attempt in {1..40}; do
    if /usr/bin/grep -q 'listening on' "$dir/server.log"; then break; fi
    if ! kill -0 "$server_pid" 2>/dev/null; then cat "$dir/server.log" >&2; exit 1; fi
    sleep 0.1
  done
  /usr/bin/grep -q 'listening on' "$dir/server.log"
  "$client" --server "127.0.0.1:$port" --plan 1-1 >"$dir/plan.json" 2>"$dir/plan.err"
  VCOM_USBIP_TRACE_CI=1 "$client" --server "127.0.0.1:$port" --attach 1-1 \
    >"$dir/attach.log" 2>&1 & client_pid=$!
  sleep 3
  ioreg -r -c IOUSBHostDevice -w0 -l >"$dir/before.ioreg"
  cp "$dir/server.log" "$dir/auto-window.log"
  if /usr/bin/grep -q 'Virtual Bluetooth Device Radio A@' "$dir/before.ioreg"; then
    "$client" --configure-usb-device cafe:4011:1 >"$dir/configure.json" 2>"$dir/configure.err" || true
  fi
  sleep "${VBT_MATRIX_OBSERVE_SECONDS:-20}"
  ioreg -r -c IOUSBHostDevice -w0 -l >"$dir/after.ioreg"
  system_profiler SPBluetoothDataType -json >"$dir/bluetooth.json"
  system_profiler SPAudioDataType -json >"$dir/audio.json"
  {
    printf 'case=%s\n' "$name"
    printf 'usb_enumerated=%s\n' "$(grep -c 'Virtual Bluetooth Device Radio A@' "$dir/after.ioreg" || true)"
    printf 'bluetoothd_open_markers=%s\n' "$(grep -Ec 'BTDeviceOpen|Stack initialization complete' "$dir/bluetoothd.log" || true)"
    printf 'a2dp_markers=%s\n' "$(grep -Eic 'AVDTP.*(Open|Start)|A2DP.*(connected|stream)' "$dir/bluetoothd.log" || true)"
    printf 'hfp_markers=%s\n' "$(grep -Eic 'RFCOMM.*(service-level connection established|HFP.*connected)|HFP.*connected' "$dir/bluetoothd.log" || true)"
    printf 'audio_inventory_bytes=%s\n' "$(wc -c <"$dir/audio.json" | tr -d ' ')"
    printf 'audio_payload_verified=NO\n'
  } >"$dir/stages.txt"
  printf 'Recorded %s\n' "$name"
)

run_case full "$developer" "$standard" full
run_case high "$developer" "$standard" high
run_case full-omit-idle-sco "$developer" "$standard" full --usb-omit-idle-sco-endpoints
run_case full-composite "$developer" "$composite" full
run_case full-legacy "$developer" "$legacy" full
run_case full-sandbox "$sandboxed" "$standard" full
run_case audio-default "$developer" "$standard" full --audio-cable-pairs 1 --audio-only --auto-connect
run_case audio-csr "$developer" "$standard" full --audio-cable-pairs 1 --audio-only --auto-connect --csr-usb-hci-test-profile
run_case audio-broadcom "$developer" "$standard" full --audio-cable-pairs 1 --audio-only --auto-connect --broadcom-bcm20702-test-profile --broadcom-standard-device-class --broadcom-minimal-e0-hci
run_case audio-intel-reference "$developer" "$standard" full --audio-cable-pairs 1 --audio-only --auto-connect --intel-reference-descriptors-test-profile --intel-hci-response-test-profile --usb-internal-bt-product-name-test-profile
if [[ -n "${VBT_MATRIX_USB_CLIENT:-}" ]]; then
  run_case full-sandbox-usb "$VBT_MATRIX_USB_CLIENT" "$standard" full
fi
if [[ -n "${VBT_MATRIX_PROJECT_CLIENT:-}" ]]; then
  run_case full-project-sandbox "$VBT_MATRIX_PROJECT_CLIENT" "$standard" full
  run_case full-composite-project-sandbox "$VBT_MATRIX_PROJECT_CLIENT" "$composite" full
fi
