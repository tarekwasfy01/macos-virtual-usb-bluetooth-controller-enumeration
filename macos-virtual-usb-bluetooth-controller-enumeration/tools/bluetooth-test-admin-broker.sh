#!/bin/bash
# One bounded local diagnostic capture. No persistent service is installed.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SESSION="${1:?session directory required}"
SECONDS_LIMIT="${2:?duration required}"
[[ "$SESSION" =~ ^/private/tmp/virtual-cables-admin-[A-Za-z0-9_]+$ && -d "$SESSION" ]]
[[ "$SECONDS_LIMIT" =~ ^(30|60|90|120)$ ]]
CAPTURE="$ROOT/.mac-toolchain/intel-bt-capture"
# Authorization can arrive after the caller has timed out. Never open the
# controller once the caller has cancelled the session.
[[ ! -e "$SESSION/release.request" ]] || exit 0
"$CAPTURE" --capture --seconds "$SECONDS_LIMIT" >"$SESSION/capture.log" 2>&1 &
capture_pid=$!
restart_pid=''
cleanup() {
  if [[ -n "$restart_pid" ]]; then kill -TERM "$restart_pid" 2>/dev/null || true; fi
  kill -TERM "$capture_pid" 2>/dev/null || true
  # The capture helper may be blocked in its USB run loop. Bound cleanup
  # independently of the capture timeout so the physical controller returns.
  for _ in {1..20}; do
    kill -0 "$capture_pid" 2>/dev/null || break
    sleep 0.1
  done
  if kill -0 "$capture_pid" 2>/dev/null; then
    kill -KILL "$capture_pid" 2>/dev/null || true
  fi
  wait "$capture_pid" 2>/dev/null || true
  /bin/launchctl kickstart -k system/com.apple.bluetoothd >"$SESSION/recovery.log" 2>&1 &
  local recovery_pid=$!
  for _ in {1..50}; do
    kill -0 "$recovery_pid" 2>/dev/null || break
    sleep 0.1
  done
  kill -TERM "$recovery_pid" 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 0' INT TERM
restarted=0
while kill -0 "$capture_pid" 2>/dev/null; do
  [[ ! -e "$SESSION/release.request" ]] || break
  if [[ "$restarted" == 0 && -e "$SESSION/restart.request" ]]; then
    restarted=1
    # Keep watching for release even if launchctl takes a long time.
    /bin/launchctl kickstart -k system/com.apple.bluetoothd >"$SESSION/restart.log" 2>&1 &
    restart_pid=$!
  fi
  sleep 0.25
done
