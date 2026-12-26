#!/bin/bash
set -euo pipefail
session="${1:?session}"
helper="${2:?helper}"
owner="${3:?owner pid}"
[[ "$owner" =~ ^[0-9]+$ && "$owner" -gt 1 ]] || exit 2
kill -0 "$owner" 2>/dev/null || exit 1
if [[ ! "$session" =~ ^/private/tmp/virtual-cables-(admin|capture)-[A-Za-z0-9_]+$ &&
      ! "$session" =~ ^/var/folders/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+/T/virtual-cables-(admin|capture)-[A-Za-z0-9_]+$ &&
      ! "$session" =~ ^/Users/[A-Za-z0-9._-]+/Library/Containers/com\.tarekwasfy\.virtualaudiocables\.bluetooth/Data/tmp/virtual-cables-(admin|capture)-[A-Za-z0-9_]+$ ]]; then
  echo "Rejected capture session path." >&2
  exit 2
fi
[[ -d "$session" ]]
[[ ! -e "$session/release.request" ]] || exit 0
"$helper" --capture --until-released > "$session/capture.log" 2>&1 &
capture_pid=$!
cleanup() {
  touch "$session/capture.ended"
  kill -TERM "$capture_pid" 2>/dev/null || true
  for _ in {1..20}; do
    kill -0 "$capture_pid" 2>/dev/null || break
    sleep 0.1
  done
  kill -KILL "$capture_pid" 2>/dev/null || true
  wait "$capture_pid" 2>/dev/null || true
  /bin/launchctl kickstart -k system/com.apple.bluetoothd > "$session/recovery.log" 2>&1 || true
}
trap cleanup EXIT
trap 'exit 0' INT TERM
while kill -0 "$capture_pid" 2>/dev/null; do
  [[ ! -e "$session/release.request" ]] || break
  kill -0 "$owner" 2>/dev/null || break
  if [[ -e "$session/restart.request" && ! -e "$session/restart.log" ]]; then
    /bin/launchctl kickstart -k system/com.apple.bluetoothd > "$session/restart.log" 2>&1 || true
  fi
  sleep 0.25
done
