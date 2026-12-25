#!/bin/bash
set -euo pipefail
umask 077

# The script may be started as `sudo bash ...`; switch back to the invoking
# developer account before touching its login keychain or signing the client.
if [[ $EUID -eq 0 && -n "${SUDO_USER:-}" && "${1:-}" != "--user-context" ]]; then
  REAL_HOME="$(/usr/bin/dscl . -read "/Users/$SUDO_USER" NFSHomeDirectory | /usr/bin/awk '{print $2}')"
  if [[ -z "$REAL_HOME" ]]; then echo 'Cannot find the invoking user home directory.' >&2; exit 2; fi
  exec /usr/bin/sudo -u "$SUDO_USER" -H /bin/bash "$0" --user-context "$@"
fi
if [[ "${1:-}" == "--user-context" ]]; then shift; fi
if [[ $EUID -eq 0 ]]; then
  echo 'Run this from your normal account; the script requests sudo locally and preserves your signing keychain context.' >&2
  exit 2
fi

AUTO_TEARDOWN_SMOKE=0
VIRTUAL_CONTROL_ONLY=0
for argument in "$@"; do
  case "$argument" in
    --auto-teardown-smoke) AUTO_TEARDOWN_SMOKE=1 ;;
    --virtual-control-only) VIRTUAL_CONTROL_ONLY=1 ;;
    *) echo "Unknown option: $argument" >&2; exit 2 ;;
  esac
done
if [[ "$VIRTUAL_CONTROL_ONLY" == 1 ]]; then
  export VCOM_VIRTUAL_CONTROL_ONLY=1
fi

TOOLS_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_ROOT="$(cd "$TOOLS_DIR/.." && pwd)"
REPO_ROOT="$(cd "$APP_ROOT/../.." && pwd)"
MATRIX="$TOOLS_DIR/Run-Bluetooth-Switch-Matrix.py"
SESSION_TOOL="$TOOLS_DIR/Bluetooth-Debug-Session.py"
CLIENT_TEMPLATE="$APP_ROOT/.mac-toolchain/debug-results/Local Bluetooth HCI Matrix Signed.app"
KEY="$HOME/.codex/secrets/apple/usbip-mac-development.key"
CERT="$HOME/.codex/secrets/apple/mac_development_9NND3237CS.cer"
IDENTITY_SHA="3ABC8EDC37270B6C78CDB5C0EE4EAA0CB803FA41"
APP_IDENTIFIER="com.tarekwasfy.virtualserialportcables"
ENTITLEMENTS="$REPO_ROOT/Package/mac/USBHostController.entitlements"
STAMP="$(date '+%Y%m%d-%H%M%S')"
SESSION_DIR="$APP_ROOT/.mac-toolchain/bluetooth-adoption-matrix/debug-session-$STAMP"
WORK="$REPO_ROOT/.mac-toolchain/bluetooth-adoption-matrix"
SOCKET="/private/tmp/vcom-bt-debug-$(id -u).sock"
KC="$HOME/Library/Keychains/VBTDebug-$STAMP.keychain-db"
SERVICE_PID=""
ACTIVE_MARKER="$APP_ROOT/.mac-toolchain/bluetooth-adoption-matrix/active-debug-session.json"

for path in "$MATRIX" "$SESSION_TOOL" "$CLIENT_TEMPLATE/Contents/MacOS/usbip-client-host" \
  "$CLIENT_TEMPLATE/Contents/embedded.provisionprofile" "$KEY" "$CERT" "$ENTITLEMENTS"; do
  if [[ ! -r "$path" ]]; then echo 'A required local signing or matrix file is missing or unreadable.' >&2; exit 2; fi
done
mkdir -p "$SESSION_DIR" "$WORK"

if [[ "$AUTO_TEARDOWN_SMOKE" == 1 || "$VIRTUAL_CONTROL_ONLY" == 1 ]]; then
  echo 'Virtual-only control: no administrator password or physical-controller capture is required.'
else
  echo 'Authenticating sudo once for controller capture and daemon restart…'
  /usr/bin/sudo -v
fi

if [[ -n "${VCOM_SIGNING_PASSWORD:-}" ]]; then
  KC_PASS="$VCOM_SIGNING_PASSWORD"
  unset VCOM_SIGNING_PASSWORD
elif [[ "$AUTO_TEARDOWN_SMOKE" == 1 ]]; then
  # Hex avoids shell/CLI interpretation edge cases while keeping the password
  # high entropy; it is ephemeral and never printed or written to the session.
  KC_PASS="$(/usr/bin/openssl rand -hex 32 | /usr/bin/tr -d '\n')"
else
  read -r -s -p 'Set a password for the temporary signing keychain: ' KC_PASS; echo
  read -r -s -p 'Repeat the temporary keychain password: ' KC_PASS_CONFIRM; echo
  if [[ -z "$KC_PASS" || "$KC_PASS" != "$KC_PASS_CONFIRM" ]]; then
    echo 'Passwords are empty or do not match.' >&2
    exit 2
  fi
  unset KC_PASS_CONFIRM
fi

SEARCH_LIST="$SESSION_DIR/keychain-search-list.before"
/usr/bin/security list-keychains -d user > "$SEARCH_LIST"
restore_keychains() {
  if [[ -n "$SERVICE_PID" ]] && kill -0 "$SERVICE_PID" 2>/dev/null; then
    /usr/bin/python3 "$SESSION_TOOL" stop --socket "$SOCKET" >/dev/null 2>&1 || true
    for _ in {1..100}; do
      kill -0 "$SERVICE_PID" 2>/dev/null || break
      sleep 0.1
    done
    kill "$SERVICE_PID" 2>/dev/null || true
    wait "$SERVICE_PID" 2>/dev/null || true
  fi
  if [[ -f "$SEARCH_LIST" ]]; then
    PREVIOUS=()
    while IFS= read -r item; do PREVIOUS+=("$item"); done < <(/usr/bin/python3 - "$SEARCH_LIST" <<'PY'
import pathlib, shlex, sys
for item in shlex.split(pathlib.Path(sys.argv[1]).read_text()):
    print(item)
PY
)
    if ((${#PREVIOUS[@]})); then /usr/bin/security list-keychains -d user -s "${PREVIOUS[@]}" >/dev/null 2>&1 || true; fi
  fi
  /usr/bin/security delete-keychain "$KC" >/dev/null 2>&1 || true
  if [[ -f "$ACTIVE_MARKER" ]] && /usr/bin/python3 - "$ACTIVE_MARKER" "$SESSION_DIR" <<'PY'
import json, pathlib, sys
try:
    value = json.loads(pathlib.Path(sys.argv[1]).read_text())
except Exception:
    raise SystemExit(1)
raise SystemExit(0 if value.get("session_dir") == sys.argv[2] else 1)
PY
  then
    rm -f "$ACTIVE_MARKER"
  fi
  unset KC_PASS
}
trap restore_keychains EXIT INT TERM

/usr/bin/security create-keychain -p "$KC_PASS" "$KC"
/usr/bin/security set-keychain-settings -lut 21600 "$KC"
/usr/bin/security unlock-keychain -p "$KC_PASS" "$KC"
/usr/bin/security import "$KEY" -k "$KC" -P '' -T /usr/bin/codesign -T /usr/bin/security >/dev/null
/usr/bin/security import "$CERT" -k "$KC" >/dev/null
/usr/bin/security set-key-partition-list -S apple-tool:,apple: -s -k "$KC_PASS" "$KC" >/dev/null
unset KC_PASS
/usr/bin/security list-keychains -d user -s "$KC" "$HOME/Library/Keychains/login.keychain-db" /Library/Keychains/System.keychain
if ! /usr/bin/security find-identity -v -p codesigning "$KC" 2>/dev/null | /usr/bin/grep -Fq "$IDENTITY_SHA"; then
  echo 'The temporary keychain does not contain the expected Apple Development signing identity.' >&2
  exit 2
fi

if [[ -f "$REPO_ROOT/.mac-toolchain/env.sh" ]]; then source "$REPO_ROOT/.mac-toolchain/env.sh"; fi
if ! command -v go >/dev/null 2>&1; then echo 'Project Go toolchain was not found.' >&2; exit 2; fi

echo 'Building the USB/IP server and signing the entitled diagnostic client once…'
(cd "$APP_ROOT" && go build -o "$SESSION_DIR/usbip-test-server" ./src)
CLIENT_APP="$SESSION_DIR/Local Bluetooth HCI Debug.app"
/usr/bin/ditto "$CLIENT_TEMPLATE" "$CLIENT_APP"
CLIENT="$CLIENT_APP/Contents/MacOS/usbip-client-host"
CLIENT_TMP="$CLIENT_APP/Contents/MacOS/usbip-client-host.new"
(cd "$REPO_ROOT" && CGO_ENABLED=1 go build -o "$CLIENT_TMP" ./cmd/usbip-client)
/usr/bin/codesign --force --sign "$IDENTITY_SHA" --identifier "$APP_IDENTIFIER" \
  --entitlements "$ENTITLEMENTS" --timestamp=none "$CLIENT_TMP"
mv -f "$CLIENT_TMP" "$CLIENT"
/usr/bin/codesign --force --sign "$IDENTITY_SHA" --identifier "$APP_IDENTIFIER" \
  --entitlements "$ENTITLEMENTS" --timestamp=none "$CLIENT_APP"
/usr/bin/codesign --verify --deep --strict "$CLIENT_APP"
if ! /usr/bin/codesign --display --entitlements :- "$CLIENT_APP" 2>/dev/null |
    /usr/bin/grep -Fq '<key>com.apple.developer.usb.host-controller-interface</key>'; then
  echo 'The diagnostic client is missing the USB host-controller entitlement.' >&2
  exit 2
fi

echo 'Starting the local, allow-listed debug control service…'
/usr/bin/python3 "$SESSION_TOOL" serve --socket "$SOCKET" --session-dir "$SESSION_DIR" \
  --client "$CLIENT" --server "$SESSION_DIR/usbip-test-server" --keychain "$KC" \
  > "$SESSION_DIR/session-service.log" 2>&1 &
SERVICE_PID=$!
for _ in {1..80}; do
  [[ -S "$SOCKET" ]] && break
  kill -0 "$SERVICE_PID" 2>/dev/null || { cat "$SESSION_DIR/session-service.log"; exit 2; }
  sleep 0.1
done
if [[ ! -S "$SOCKET" ]]; then echo 'Debug service did not create its local control socket.' >&2; exit 2; fi

MARKER_TMP="$ACTIVE_MARKER.tmp.$$"
python3 - "$MARKER_TMP" "$SESSION_DIR" "$SOCKET" <<'PY'
import json, pathlib, sys
pathlib.Path(sys.argv[1]).write_text(json.dumps({"session_dir": sys.argv[2], "socket": sys.argv[3]}) + "\n")
PY
chmod 600 "$MARKER_TMP"
mv -f "$MARKER_TMP" "$ACTIVE_MARKER"

echo "Debug session ready. Logs: $SESSION_DIR"
if [[ "$VIRTUAL_CONTROL_ONLY" == 1 ]]; then
  echo 'Keep this Terminal window open. Virtual-only tests run without administrator privileges.'
else
  echo 'Keep this Terminal window open. The script refreshes the sudo ticket while tests are queued or running.'
fi
echo "Control tool: $SESSION_TOOL"
echo "Run: python3 '$SESSION_TOOL' cases"
echo "Example: python3 '$SESSION_TOOL' run broadcom-minimal-e0-internal-metadata-full-developer-capture-first-explicit-restart-5s --set event_packet_size=64 --set bcd_usb=0x0201 --set bcd_device=0 --set omit_device_strings=true --set restart_bluetoothd_after_capture=true"
echo 'Live hardware tests are queued and executed one at a time; diagnostic logs remain in the session folder.'

if [[ "$AUTO_TEARDOWN_SMOKE" == 1 ]]; then
  echo 'Running the teardown smoke case against the virtual USB controller…'
  JOB_ID="$(/usr/bin/python3 "$SESSION_TOOL" run intel-reference-descriptors-generic-id-control-explicit-5s \
    --set observe_seconds=5 --set skip_interface_probes=true --set configure_before_snapshot=true | /usr/bin/python3 -c 'import json,sys; print(json.load(sys.stdin)["job_id"])')"
  for _ in {1..180}; do
    JOB_JSON="$(/usr/bin/python3 "$SESSION_TOOL" job "$JOB_ID")"
    JOB_STATUS="$(/usr/bin/python3 -c 'import json,sys; print(json.load(sys.stdin)["job"]["status"])' <<<"$JOB_JSON")"
    if [[ "$JOB_STATUS" == completed || "$JOB_STATUS" == failed || "$JOB_STATUS" == cancelled ]]; then
      echo 'Teardown smoke result:'
      /usr/bin/python3 -m json.tool <<<"$JOB_JSON"
      break
    fi
    sleep 1
  done
  # This mode is a one-shot smoke run: stop the service so the EXIT trap
  # restores the keychain search list and deletes the temporary keychain.
  /usr/bin/python3 "$SESSION_TOOL" stop --socket "$SOCKET" >/dev/null 2>&1 || true
fi

if [[ "$AUTO_TEARDOWN_SMOKE" == 1 ]]; then
  wait "$SERVICE_PID" || true
else
  while kill -0 "$SERVICE_PID" 2>/dev/null; do
    # Virtual-only sessions deliberately avoid privileged controller capture
    # and daemon control. Do not unexpectedly prompt for an administrator
    # password after announcing that this mode needs none.
    if [[ "$VIRTUAL_CONTROL_ONLY" != 1 ]]; then
      /usr/bin/sudo -v
    fi
    sleep 30
  done
  wait "$SERVICE_PID" || true
fi
