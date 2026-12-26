#!/bin/bash
set -euo pipefail

# Capture the built-in Intel controller: enable temporary HCI diagnostics,
# attach PacketLogger, record USB descriptors and system state, capture/release
# the physical USB device, then observe its automatic reattach. Existing
# Bluetooth connections can briefly drop during Device Capture.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
WORKSPACE_ROOT="$PROJECT_DIR"
PACKETLOGGER="/Applications/PacketLogger.app/Contents/Resources/packetlogger"
HELPER="$WORKSPACE_ROOT/.mac-toolchain/bluetooth-adoption-matrix/intel-bt-capture"
HELPER_SOURCE="$SCRIPT_DIR/Test-Intel-Bluetooth-Capture.m"
REPORT="$SCRIPT_DIR/Report-Bluetooth-Controllers.py"
ANALYZER="$SCRIPT_DIR/Analyze-Builtin-Bluetooth-Capture.py"
CAPTURE_ROOT="$PROJECT_DIR/.mac-toolchain/builtin-controller-captures"
CAPTURE_SECONDS="${1:-12}"

if [[ ! -x "$PACKETLOGGER" ]]; then
  echo "PacketLogger CLI not found: $PACKETLOGGER" >&2
  exit 1
fi
if [[ ! "$CAPTURE_SECONDS" =~ ^[0-9]+$ ]] || (( CAPTURE_SECONDS < 5 || CAPTURE_SECONDS > 60 )); then
  echo "Usage: $0 [physical-capture-seconds: 5..60]" >&2
  exit 2
fi
if [[ ! -f "$HELPER_SOURCE" || ! -f "$REPORT" ]]; then
  echo "Bluetooth capture helper source or report tool is missing." >&2
  exit 1
fi

mkdir -p "$(dirname "$HELPER")"
if [[ ! -x "$HELPER" || "$HELPER_SOURCE" -nt "$HELPER" ]]; then
  xcrun clang -fobjc-arc -Wall -Wextra -Werror -framework Foundation \
    -framework IOUSBHost -framework IOKit "$HELPER_SOURCE" -o "$HELPER"
fi

STAMP="$(date '+%Y%m%d-%H%M%S')"
RUN_DIR="$CAPTURE_ROOT/$STAMP"
mkdir -p "$RUN_DIR"
PREFIX="$RUN_DIR/builtin-hci"
OUT="$PREFIX.txt"
LIVE_OUT="$PREFIX-live.txt"
PKLG_DIR="$PREFIX-pklg"
PKLG_MERGED="$PREFIX-merged.pklg"
ERR="$PREFIX-packetlogger.stderr"
UNIFIED="$PREFIX-unified.log"
CAPTURE_LOG="$PREFIX-device-capture.log"
BEFORE="$PREFIX-before.json"
DURING="$PREFIX-during.json"
AFTER="$PREFIX-after.json"
RECOVERED="$PREFIX-recovered.json"
META="$PREFIX-meta.txt"

echo "Output prefix: $PREFIX"
echo "Sequence: enable HCI trace -> PacketLogger -> capture/release internal USB device -> reconnect PacketLogger even if bluetoothd PID is unchanged -> observe reattach."
echo "The script backs up and restores the existing HCI debug preferences. Bluetooth connections may briefly drop."
sudo -v

sudo /bin/bash -s -- "$PACKETLOGGER" "$HELPER" "$REPORT" "$CAPTURE_SECONDS" \
  "$OUT" "$ERR" "$UNIFIED" "$CAPTURE_LOG" "$BEFORE" "$DURING" "$AFTER" "$RECOVERED" "$META" "$LIVE_OUT" "$PKLG_DIR" "$PKLG_MERGED" <<'ROOT_SCRIPT'
set -u
PACKETLOGGER="$1"
HELPER="$2"
REPORT="$3"
CAPTURE_SECONDS="$4"
OUT="$5"
PREFIX="${OUT%.txt}"
ERR="$6"
UNIFIED="$7"
CAPTURE_LOG="$8"
BEFORE="$9"
shift 9
DURING="$1"
AFTER="$2"
RECOVERED="$3"
META="$4"
LIVE_OUT="$5"
PKLG_DIR="$6"
PKLG_MERGED="$7"
DOMAIN="/Library/Preferences/com.apple.MobileBluetooth.debug"
PREFS_FILE="/Library/Preferences/com.apple.MobileBluetooth.debug.plist"
BACKUP_DIR="$(/usr/bin/mktemp -d /private/tmp/builtin-hci-prefs.XXXXXX)"
BACKUP="$BACKUP_DIR/original.plist"
HAD_DOMAIN=0
LOGGER_PID=""
LOGGER_COUNT=0
LOGGER_DAEMON=""
LOG_PID=""
CAPTURE_PID=""
LOGGER_STATUS=not-started
PKLG_SOURCE_DIR="/var/root/Library/Logs/Bluetooth"
CAPTURE_EPOCH=0
DAEMON_BEFORE="$(/usr/bin/pgrep -x bluetoothd 2>/dev/null | /usr/bin/paste -sd, - || true)"
STARTED="$(/bin/date '+%Y-%m-%d %H:%M:%S %z')"

start_packetlogger() {
  if (( LOGGER_COUNT == 0 )); then
    "$PACKETLOGGER" convert --format psr --stdout >"$LIVE_OUT" 2>"$ERR" &
  else
    "$PACKETLOGGER" convert --format psr --stdout >>"$LIVE_OUT" 2>>"$ERR" &
  fi
  LOGGER_PID=$!
  LOGGER_COUNT=$((LOGGER_COUNT + 1))
  LOGGER_DAEMON="$(/usr/bin/pgrep -x bluetoothd 2>/dev/null | /usr/bin/paste -sd, - || true)"
}

stop_packetlogger() {
  if [[ -n "$LOGGER_PID" ]] && /bin/kill -0 "$LOGGER_PID" 2>/dev/null; then
    /bin/kill -INT "$LOGGER_PID" 2>/dev/null || true
    /bin/sleep 1
    if /bin/kill -0 "$LOGGER_PID" 2>/dev/null; then
      /bin/kill -TERM "$LOGGER_PID" 2>/dev/null || true
    fi
    wait "$LOGGER_PID" 2>/dev/null || true
  fi
  LOGGER_PID=""
}

restart_packetlogger_after_usb_release() {
  # Device Capture can disconnect PacketLogger's OS X Device even when
  # bluetoothd keeps the same PID. Force a fresh connection after the physical
  # controller has been released so its reattach handshake is captured.
  stop_packetlogger
  /bin/sleep 1
  start_packetlogger
}

capture_registry_phase() {
  local phase="$1"
  /usr/sbin/ioreg -p IOUSB -l -w0 >"$PREFIX-$phase-ioreg-usb.txt" 2>&1 || true
  /usr/sbin/ioreg -r -c IOUSBHostInterface -l -w0 >"$PREFIX-$phase-interfaces.ioreg" 2>&1 || true
  /usr/sbin/ioreg -p IOService -l -w0 >"$PREFIX-$phase-ioreg-service.txt" 2>&1 || true
}

capture_profiler_phase() {
  local phase="$1"
  /usr/sbin/system_profiler SPBluetoothDataType -json -timeout 12 >"$PREFIX-$phase-bluetooth.json" 2>"$PREFIX-$phase-bluetooth.err" || true
  /usr/sbin/system_profiler SPUSBDataType -json -timeout 12 >"$PREFIX-$phase-usb.json" 2>"$PREFIX-$phase-usb.err" || true
}

reconnect_packetlogger_after_daemon_change() {
  local current
  current="$(/usr/bin/pgrep -x bluetoothd 2>/dev/null | /usr/bin/paste -sd, - || true)"
  if [[ -n "$current" && "$current" != "$LOGGER_DAEMON" ]]; then
    if [[ -n "$LOGGER_PID" ]]; then
      if /bin/kill -0 "$LOGGER_PID" 2>/dev/null; then
        /bin/kill -INT "$LOGGER_PID" 2>/dev/null || true
      fi
      wait "$LOGGER_PID" 2>/dev/null || true
    fi
    LOGGER_PID=""
    /bin/sleep 1
    start_packetlogger
  fi
}

cleanup() {
  set +e
  if [[ -n "$CAPTURE_PID" ]] && /bin/kill -0 "$CAPTURE_PID" 2>/dev/null; then
    /bin/kill -INT "$CAPTURE_PID" 2>/dev/null
    wait "$CAPTURE_PID"
  fi
  if [[ -n "$LOGGER_PID" ]] && /bin/kill -0 "$LOGGER_PID" 2>/dev/null; then
    /bin/kill -INT "$LOGGER_PID" 2>/dev/null
    /bin/sleep 1
    /bin/kill -TERM "$LOGGER_PID" 2>/dev/null
    wait "$LOGGER_PID"
  fi
  if [[ -n "$LOG_PID" ]] && /bin/kill -0 "$LOG_PID" 2>/dev/null; then
    /bin/kill -INT "$LOG_PID" 2>/dev/null
    wait "$LOG_PID"
  fi
  if (( HAD_DOMAIN )); then
    /usr/bin/defaults import "$DOMAIN" "$BACKUP"
  else
    /usr/bin/defaults delete "$DOMAIN" 2>/dev/null
  fi
  # Signal 30 reloads Bluetooth's debug configuration without a daemon restart.
  /usr/bin/killall -30 bluetoothd 2>/dev/null
  /bin/rm -rf "$BACKUP_DIR"
}
trap cleanup EXIT INT TERM

# Keep the entire preferences domain so any prior debug settings are restored
# exactly, including keys unrelated to HCI logging.
if /usr/bin/defaults export "$DOMAIN" "$BACKUP" 2>/dev/null; then
  HAD_DOMAIN=1
elif [[ -e "$PREFS_FILE" ]]; then
  echo "Could not export existing Bluetooth debug preferences; refusing to overwrite them." >&2
  exit 1
fi

/usr/bin/defaults write "$DOMAIN" HCITraces -dict \
  StackDebugEnabled -bool true \
  HCILiveTraces -bool true \
  HCIFileTraces -bool true \
  RawAudioTrace -bool false \
  HIDTrace -bool false \
  HCISkipAuth -bool true
CAPTURE_EPOCH="$(/bin/date '+%s')"
/usr/bin/killall -30 bluetoothd
/bin/sleep 2

/usr/bin/log stream --style compact --level debug --predicate 'process == "bluetoothd" OR subsystem CONTAINS[c] "com.apple.bluetooth" OR subsystem CONTAINS[c] "com.apple.usb" OR senderImagePath CONTAINS[c] "AppleUSBUserHCI" OR senderImagePath CONTAINS[c] "IOUSBHostFamily" OR eventMessage CONTAINS[c] "BTDeviceCreate" OR eventMessage CONTAINS[c] "BTDeviceOpen" OR eventMessage CONTAINS[c] "FoundBluetoothInterfaces"' >"$UNIFIED" 2>&1 &
LOG_PID=$!
start_packetlogger
/bin/sleep 2
if ! /bin/kill -0 "$LOGGER_PID" 2>/dev/null; then
  wait "$LOGGER_PID" || true
  LOGGER_STATUS=exited-before-device-capture
  echo "PacketLogger exited before the physical capture; inspect $ERR and $UNIFIED." >&2
  exit 1
fi

/usr/bin/python3 "$REPORT" --fast >"$BEFORE" 2>"$PREFIX-before.err"
capture_registry_phase before
capture_profiler_phase before
"$HELPER" --capture --dump-descriptors --seconds "$CAPTURE_SECONDS" >"$CAPTURE_LOG" 2>&1 &
CAPTURE_PID=$!
OPENED=0
for _ in {1..50}; do
  if /usr/bin/grep -q 'Capture opened' "$CAPTURE_LOG"; then OPENED=1; break; fi
  if ! /bin/kill -0 "$CAPTURE_PID" 2>/dev/null; then break; fi
  /bin/sleep 0.1
done
if (( ! OPENED )); then
  wait "$CAPTURE_PID" || true
  CAPTURE_PID=""
  echo "The built-in Intel USB controller was not captured; inspect $CAPTURE_LOG." >&2
  exit 1
fi
/usr/bin/python3 "$REPORT" --fast >"$DURING" 2>"$PREFIX-during.err"
capture_registry_phase during
for ((i=0; i<CAPTURE_SECONDS+10; i++)); do
  reconnect_packetlogger_after_daemon_change
  if ! /bin/kill -0 "$CAPTURE_PID" 2>/dev/null; then break; fi
  /bin/sleep 0.25
done
wait "$CAPTURE_PID" || true
CAPTURE_PID=""
# USB Device Capture may have dropped PacketLogger's host connection without
# restarting bluetoothd; reconnect explicitly before observing controller
# reclaim and its HCI initialization traffic.
restart_packetlogger_after_usb_release
/usr/bin/python3 "$REPORT" --fast >"$AFTER" 2>"$PREFIX-after.err"
capture_registry_phase after

# The matrix leaves the controller alone after releasing capture. Give
# bluetoothd up to 15 seconds to reclaim the physical device, sampling state
# each second; do not restart bluetoothd while PacketLogger is attached to it.
ATTACHED=0
for _ in {1..15}; do
  reconnect_packetlogger_after_daemon_change
  /usr/bin/python3 "$REPORT" --fast >"$RECOVERED" 2>"$PREFIX-recovered.err"
  if /usr/bin/grep -q '"bluetoothd_exclusive_owner": true' "$RECOVERED"; then
    ATTACHED=1
    break
  fi
  /bin/sleep 1
done

# On this host the controller can re-enumerate and emit DeviceFoundCB /
# BTDeviceCreate without being reopened by bluetoothd. Give that automatic
# path a bounded chance first; then restart bluetoothd exactly once and keep
# PacketLogger recording across the daemon's new controller-selection pass.
DAEMON_RESTART_REQUESTED=0
if (( ! ATTACHED )); then
  echo "bluetoothd did not reclaim the internal controller within 15 seconds; restarting bluetoothd once to force a fresh selection pass."
  DAEMON_RESTART_REQUESTED=1
  /usr/bin/killall bluetoothd 2>/dev/null || true
  for _ in {1..30}; do
    reconnect_packetlogger_after_daemon_change
    /usr/bin/python3 "$REPORT" --fast >"$RECOVERED" 2>"$PREFIX-recovered.err"
    if /usr/bin/grep -q '"bluetoothd_exclusive_owner": true' "$RECOVERED"; then
      ATTACHED=1
      break
    fi
    /bin/sleep 1
  done
fi
capture_registry_phase recovered
capture_profiler_phase recovered

if /bin/kill -0 "$LOGGER_PID" 2>/dev/null; then
  /bin/kill -INT "$LOGGER_PID" 2>/dev/null || true
  wait "$LOGGER_PID" || true
  LOGGER_PID=""
  LOGGER_STATUS=stopped
else
  LOGGER_STATUS=disconnected-before-stop
fi
if /bin/kill -0 "$LOG_PID" 2>/dev/null; then
  /bin/kill -INT "$LOG_PID" 2>/dev/null || true
  wait "$LOG_PID" 2>/dev/null || true
  LOG_PID=""
fi

# PacketLogger's live stdout can contain diagnostics without packet records.
# HCIFileTraces writes the authoritative .pklg under bluetoothd's root log
# directory; snapshot only files updated during this run and decode those.
/bin/mkdir -p "$PKLG_DIR"
PKLG_COUNT=0
LAST_PKLG_COPY=""
if [[ -d "$PKLG_SOURCE_DIR" ]]; then
  while IFS= read -r -d '' candidate; do
    modified="$(/usr/bin/stat -f '%m' "$candidate" 2>/dev/null || echo 0)"
    if [[ "$modified" =~ ^[0-9]+$ ]] && (( modified >= CAPTURE_EPOCH )); then
      destination="$PKLG_DIR/$(/usr/bin/basename "$candidate")"
      /bin/cp -p "$candidate" "$destination"
      LAST_PKLG_COPY="$destination"
      PKLG_COUNT=$((PKLG_COUNT + 1))
    fi
  done < <(/usr/bin/find "$PKLG_SOURCE_DIR" -type f -name '*.pklg' -print0 2>/dev/null)
fi

if (( PKLG_COUNT > 1 )); then
  "$PACKETLOGGER" merge --input "$PKLG_DIR" --output "$PKLG_MERGED" >"$PREFIX-merge.stdout" 2>"$PREFIX-merge.stderr" || true
fi
if (( PKLG_COUNT > 1 )) && [[ -s "$PKLG_MERGED" ]]; then
  "$PACKETLOGGER" convert --input "$PKLG_MERGED" --format psr --stdout >"$OUT" 2>"$PREFIX-convert.stderr" || true
elif (( PKLG_COUNT == 1 )); then
  if [[ -s "$LAST_PKLG_COPY" ]]; then
    "$PACKETLOGGER" convert --input "$LAST_PKLG_COPY" --format psr --stdout >"$OUT" 2>"$PREFIX-convert.stderr" || true
  fi
fi
if [[ ! -s "$OUT" && -s "$LIVE_OUT" ]]; then
  /bin/cp "$LIVE_OUT" "$OUT"
fi

# `log stream` can report dropped messages during USB reset/System Profiler
# activity. Persist a bounded post-run query as a second source of evidence.
# It is deliberately separate from the live stream so analysts can tell the
# two collection methods apart.
PERSISTED_UNIFIED="${PREFIX}-unified-persisted.log"
LOG_PREDICATE='process == "bluetoothd" OR subsystem CONTAINS[c] "com.apple.bluetooth" OR subsystem CONTAINS[c] "com.apple.usb" OR senderImagePath CONTAINS[c] "AppleUSBUserHCI" OR senderImagePath CONTAINS[c] "IOUSBHostFamily" OR eventMessage CONTAINS[c] "BTDeviceCreate" OR eventMessage CONTAINS[c] "BTDeviceOpen" OR eventMessage CONTAINS[c] "FoundBluetoothInterfaces"'
/usr/bin/log show --last 5m --style compact --info --debug --predicate "$LOG_PREDICATE" >"$PERSISTED_UNIFIED" 2>&1 || true

DAEMON_AFTER="$(/usr/bin/pgrep -x bluetoothd 2>/dev/null | /usr/bin/paste -sd, - || true)"
{
  echo "started=$STARTED"
  echo "completed=$(/bin/date '+%Y-%m-%d %H:%M:%S %z')"
  echo "bluetoothd_pid_before=${DAEMON_BEFORE:-none}"
  echo "bluetoothd_pid_after=${DAEMON_AFTER:-none}"
  echo "physical_capture_seconds=$CAPTURE_SECONDS"
  echo "packetlogger_status=$LOGGER_STATUS"
  echo "packetlogger_sessions=$LOGGER_COUNT"
  echo "hci_file_traces_enabled=1"
  echo "hci_pklg_files_captured=$PKLG_COUNT"
  echo "hci_pklg_source_directory=$PKLG_SOURCE_DIR"
  echo "packetlogger_restarted_after_usb_release=1"
  echo "bluetoothd_restart_requested=$DAEMON_RESTART_REQUESTED"
  echo "bluetoothd_reclaim_observed=$ATTACHED"
  echo "hci_capture_scope=host-generated HCI packets visible to PacketLogger during this capture/re-attach window; not an exhaustive sweep of all supported HCI commands"
  echo "physical_controller_reclaimed_by_bluetoothd=$ATTACHED"
} >"$META"
ROOT_SCRIPT

# Root made the files so set ownership back to the invoking user.
sudo /usr/sbin/chown -R "$(id -un):$(id -gn)" "$RUN_DIR" 2>/dev/null || true

echo
echo "Capture complete. Project-local files (raw and git-ignored):"
echo "  Run directory: $RUN_DIR"
echo "  HCI packets: $OUT"
echo "  Live PacketLogger text: $LIVE_OUT"
echo "  Captured .pklg files: $PKLG_DIR"
echo "  PacketLogger diagnostics: $ERR"
echo "  bluetoothd / USB logs: $UNIFIED"
echo "  Persisted bluetoothd / USB logs: $PREFIX-unified-persisted.log"
echo "  Device-capture trace: $CAPTURE_LOG"
echo "  Controller snapshots: before / during / after / recovered ($PREFIX-*.json)"
echo "  Descriptor and IORegistry snapshots: $PREFIX-device-capture.log and $PREFIX-*-ioreg-*"
echo "  Bluetooth/USB profiler snapshots: before and recovered ($PREFIX-*-bluetooth.json, $PREFIX-*-usb.json)"
echo "  Metadata: $META"
echo "HCI packet output: $(wc -c < "$OUT" | tr -d ' ') bytes"
if [[ -f "$ANALYZER" ]]; then
  echo
  echo "Capture analysis (addresses omitted):"
  python3 "$ANALYZER" "$PREFIX"
fi
if [[ ! -s "$OUT" ]]; then
  echo "No HCI bytes captured. Check the unified log for 'Bluetooth Profile Required' and PacketLogger connection errors."
fi
