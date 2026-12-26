#!/bin/bash
set -euo pipefail

MODE="${1:-all}"
if [[ "$MODE" != "all" && "$MODE" != "--restart-only" && "$MODE" != "--csr-matrix" && "$MODE" != "--broadcom-restart-only" && "$MODE" != "--broadcom-e0-restart-only" && "$MODE" != "--broadcom-minimal-e0-restart-only" && "$MODE" != "--broadcom-minimal-e0-descriptor-matrix" && "$MODE" != "--broadcom-e0-interface-probe" && "$MODE" != "--intel-clone-restart-only" && "$MODE" != "--intel-clone-capture-hold" && "$MODE" != "--intel-clone-bulk-alt-capture-hold" && "$MODE" != "--intel-clone-internal-connector" && "$MODE" != "--intel-clone-product-name-capture-hold" && "$MODE" != "--intel-reference-generic-control" && "$MODE" != "--intel-reference-generic-explicit-control" && "$MODE" != "--intel-reference-generic-explicit-observe" && "$MODE" != "--intel-reference-generic-capture-first" && "$MODE" != "--intel-reference-generic-capture-hold" && "$MODE" != "--intel-reference-generic-bulk-alt-capture-hold" && "$MODE" != "--intel-reference-generic-product-name-capture-hold" && "$MODE" != "--intel-reference-generic-double-restart" && "$MODE" != "--intel-reference-generic-sco-probe" && "$MODE" != "--intel-reference-generic-sco-bulk-probe" && "$MODE" != "--intel-reference-generic-sco-bulk-capture-first" && "$MODE" != "--standard-restart-only" && "$MODE" != "--descriptor-restart-matrix" && "$MODE" != "--omit-idle-sco-control" && "$MODE" != "--sco-alt-probe" && "$MODE" != "--bulk-serialization-probe" && "$MODE" != "--hci-init-command-matrix" && "$MODE" != "--event-packet-matrix" && "$MODE" != "--physical-descriptor-matrix" && "$MODE" != "--internal-connector-only" && "$MODE" != "--internal-connector-capture-first" && "$MODE" != "--generic-auto-enumeration-matrix" ]]; then
  echo "Usage: $0 [--restart-only|--csr-matrix|--broadcom-restart-only|--broadcom-e0-restart-only|--broadcom-minimal-e0-restart-only|--broadcom-minimal-e0-descriptor-matrix|--broadcom-e0-interface-probe|--intel-clone-restart-only|--intel-clone-capture-hold|--intel-clone-bulk-alt-capture-hold|--intel-clone-internal-connector|--intel-clone-product-name-capture-hold|--intel-reference-generic-control|--intel-reference-generic-explicit-control|--intel-reference-generic-explicit-observe|--intel-reference-generic-capture-first|--intel-reference-generic-capture-hold|--intel-reference-generic-bulk-alt-capture-hold|--intel-reference-generic-product-name-capture-hold|--generic-auto-enumeration-matrix|--intel-reference-generic-double-restart|--intel-reference-generic-sco-probe|--intel-reference-generic-sco-bulk-probe|--intel-reference-generic-sco-bulk-capture-first|--standard-restart-only|--descriptor-restart-matrix|--omit-idle-sco-control|--sco-alt-probe|--bulk-serialization-probe|--hci-init-command-matrix|--event-packet-matrix|--physical-descriptor-matrix|--internal-connector-only|--internal-connector-capture-first]" >&2
  exit 2
fi

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MATRIX="$ROOT/tools/Run-Bluetooth-Switch-Matrix.py"
CLIENT_TEMPLATE="$ROOT/.mac-toolchain/debug-results/Local Bluetooth HCI Matrix Signed.app"
KEY="$HOME/.codex/secrets/apple/usbip-mac-development.key"
CERT="$HOME/.codex/secrets/apple/mac_development_9NND3237CS.cer"
IDENTITY_SHA="3ABC8EDC37270B6C78CDB5C0EE4EAA0CB803FA41"
APP_IDENTIFIER="com.tarekwasfy.virtualserialportcables"
ENTITLEMENTS="$(cd "$ROOT/../.." && pwd)/Package/mac/USBHostController.entitlements"
STAMP="$(date '+%Y%m%d-%H%M%S')"
OUT="$ROOT/.mac-toolchain/bluetooth-adoption-matrix/sequential-$STAMP"
KC="$HOME/Library/Keychains/VBTMatrix-$STAMP.keychain-db"

for path in "$MATRIX" "$CLIENT_TEMPLATE/Contents/MacOS/usbip-client-host" \
  "$CLIENT_TEMPLATE/Contents/embedded.provisionprofile" "$KEY" "$CERT" "$ENTITLEMENTS"; do
  if [[ ! -r "$path" ]]; then echo "Required file is missing or unreadable: $path" >&2; exit 2; fi
done
mkdir -p "$OUT"

read -r -s -p 'Set a password for the temporary keychain: ' KC_PASS; echo
read -r -s -p 'Repeat the temporary keychain password: ' KC_PASS_CONFIRM; echo
if [[ -z "$KC_PASS" || "$KC_PASS" != "$KC_PASS_CONFIRM" ]]; then
  echo 'Passwords are empty or do not match.' >&2; exit 2
fi
unset KC_PASS_CONFIRM

SEARCH_LIST="$OUT/keychain-search-list.before"
/usr/bin/security list-keychains -d user > "$SEARCH_LIST"
restore_keychains() {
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
}
trap 'unset KC_PASS; restore_keychains' EXIT INT TERM

/usr/bin/security create-keychain -p "$KC_PASS" "$KC"
/usr/bin/security set-keychain-settings -lut 21600 "$KC"
/usr/bin/security unlock-keychain -p "$KC_PASS" "$KC"
/usr/bin/security import "$KEY" -k "$KC" -P '' -T /usr/bin/codesign -T /usr/bin/security >/dev/null
/usr/bin/security import "$CERT" -k "$KC" >/dev/null
# Authorize Apple signing tools to use the imported private key without
# prompting for the temporary keychain password in a GUI dialog. The debug
# session setup already requires this partition list; keep matrix signing
# consistent with that known-good path.
/usr/bin/security set-key-partition-list -S apple-tool:,apple: -s -k "$KC_PASS" "$KC" >/dev/null
unset KC_PASS
/usr/bin/security list-keychains -d user -s "$KC" "$HOME/Library/Keychains/login.keychain-db" /Library/Keychains/System.keychain
if ! /usr/bin/security find-identity -v -p codesigning "$KC" 2>/dev/null | /usr/bin/grep -Fq "$IDENTITY_SHA"; then
  echo 'The temporary keychain does not contain the expected Apple Development signing identity.' >&2
  exit 2
fi

echo 'Building the local USB/IP test server…'
REPO_ROOT="$(cd "$ROOT/../.." && pwd)"
if [[ -f "$REPO_ROOT/.mac-toolchain/env.sh" ]]; then
  # The downloaded project Go toolchain is installed here; it need not be
  # added to the user's global PATH.
  source "$REPO_ROOT/.mac-toolchain/env.sh"
fi
if ! command -v go >/dev/null 2>&1; then
  echo 'Go was not found. Expected the project toolchain at .mac-toolchain/env.sh.' >&2
  exit 2
fi
(cd "$ROOT" && go build -o "$OUT/usbip-test-server" ./src)
SERVER="$OUT/usbip-test-server"

echo 'Building and signing a fresh USB/IP client from the current source…'
REPO_ROOT="$(cd "$ROOT/../.." && pwd)"
CLIENT_APP="$OUT/Local Bluetooth HCI Matrix Signed.app"
/usr/bin/ditto "$CLIENT_TEMPLATE" "$CLIENT_APP"
CLIENT="$CLIENT_APP/Contents/MacOS/usbip-client-host"
CLIENT_TMP="$CLIENT_APP/Contents/MacOS/usbip-client-host.new"
(cd "$REPO_ROOT" && CGO_ENABLED=1 go build -o "$CLIENT_TMP" ./cmd/usbip-client)
/usr/bin/codesign --force --sign "$IDENTITY_SHA" --identifier "$APP_IDENTIFIER" \
  --entitlements "$ENTITLEMENTS" --timestamp=none --keychain "$KC" "$CLIENT_TMP"
mv -f "$CLIENT_TMP" "$CLIENT"
/usr/bin/codesign --force --sign "$IDENTITY_SHA" --identifier "$APP_IDENTIFIER" \
  --entitlements "$ENTITLEMENTS" --timestamp=none --keychain "$KC" "$CLIENT_APP"
/usr/bin/codesign --verify --deep --strict "$CLIENT_APP"
if ! /usr/bin/codesign --display --entitlements :- "$CLIENT_APP" 2>/dev/null |
    /usr/bin/grep -Fq '<key>com.apple.developer.usb.host-controller-interface</key>'; then
  echo 'The rebuilt matrix client is missing the USB host-controller entitlement.' >&2
  exit 2
fi
echo "Using rebuilt client: $CLIENT"

/usr/bin/python3 - "$MATRIX" "$MODE" > "$OUT/cases.txt" <<'PY'
import importlib.util, sys
spec = importlib.util.spec_from_file_location('switch_matrix', sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
for name, row in module.cases():
    if sys.argv[2] == '--descriptor-restart-matrix':
        if name in (
            'standard-full-developer-capture-first-explicit-5s',
            'omit-idle-sco-full-developer-capture-first-explicit-5s',
            'composite-full-developer-capture-first-explicit-5s',
            'broadcom-standard-full-developer-capture-first-explicit-restart-5s',
        ):
            print(name)
    elif sys.argv[2] == '--standard-restart-only':
        if name == 'standard-full-developer-capture-first-explicit-5s':
            print(name)
    elif sys.argv[2] == '--internal-connector-only':
        if name == 'internal-connector-full-developer-control-explicit-5s':
            print(name)
    elif sys.argv[2] == '--internal-connector-capture-first':
        if name == 'internal-connector-full-developer-capture-first-explicit-5s':
            print(name)
    elif sys.argv[2] == '--sco-alt-probe':
        if name == 'standard-full-developer-capture-first-explicit-5s':
            print(name)
    elif sys.argv[2] in ('--bulk-serialization-probe', '--hci-init-command-matrix'):
        if name == 'standard-full-developer-control-explicit-5s':
            print(name)
    elif sys.argv[2] == '--broadcom-restart-only':
        if name == 'broadcom-standard-full-developer-capture-first-explicit-restart-5s':
            print(name)
    elif sys.argv[2] == '--csr-matrix':
        if name in (
            'csr-e0-full-developer-control-explicit-1s',
            'csr-e0-full-developer-capture-first-explicit-restart-5s',
        ):
            print(name)
    elif sys.argv[2] == '--broadcom-e0-restart-only':
        if name == 'broadcom-e0-full-developer-capture-first-explicit-restart-5s':
            print(name)
    elif sys.argv[2] == '--broadcom-minimal-e0-restart-only':
        if name == 'broadcom-minimal-e0-full-developer-capture-first-explicit-restart-5s':
            print(name)
    elif sys.argv[2] == '--broadcom-minimal-e0-descriptor-matrix':
        if name in (
            'broadcom-minimal-e0-full-developer-capture-first-explicit-restart-5s',
            'broadcom-minimal-e0-event64-full-developer-capture-first-explicit-restart-5s',
            'broadcom-minimal-e0-internal-metadata-full-developer-capture-first-explicit-restart-5s',
        ):
            print(name)
    elif sys.argv[2] == '--broadcom-e0-interface-probe':
        if name == 'broadcom-e0-full-developer-control-explicit-1s':
            print(name)
    elif sys.argv[2] == '--intel-clone-restart-only':
        if name == 'intel-8087-0032-clone-full-capture-first-automatic-restart-5s':
            print(name)
    elif sys.argv[2] == '--intel-clone-capture-hold':
        if name == 'intel-8087-0032-clone-capture-first-no-restart-hold-20s':
            print(name)
    elif sys.argv[2] == '--intel-clone-bulk-alt-capture-hold':
        if name == 'intel-8087-0032-clone-bulk-alt-capture-first-no-restart-hold-20s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-bulk-alt-capture-hold':
        if name == 'intel-reference-descriptors-generic-id-bulk-alt-capture-first-no-restart-hold-20s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-product-name-capture-hold':
        if name == 'intel-reference-descriptors-generic-id-internal-product-name-capture-first-no-restart-hold-20s':
            print(name)
    elif sys.argv[2] == '--generic-auto-enumeration-matrix':
        if name in (
            'generic-cafe-auto-enumeration-no-product-string-capture-first-hold-20s',
            'generic-cafe-auto-enumeration-internal-product-string-capture-first-hold-20s',
            'generic-cafe-auto-enumeration-internal-product-string-bulk-alt-capture-first-hold-20s',
        ):
            print(name)
    elif sys.argv[2] == '--intel-clone-product-name-capture-hold':
        if name == 'intel-8087-0032-clone-internal-product-name-capture-first-no-restart-hold-20s':
            print(name)
    elif sys.argv[2] == '--intel-clone-internal-connector':
        if name == 'intel-8087-0032-clone-internal-connector-full-capture-first-automatic-restart-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-control':
        if name == 'intel-reference-descriptors-generic-id-control-automatic-5s':
            print(name)
    elif sys.argv[2] == '--omit-idle-sco-control':
        if name == 'omit-idle-sco-full-developer-control-explicit-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-explicit-control':
        if name == 'intel-reference-descriptors-generic-id-control-explicit-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-explicit-observe':
        if name == 'intel-reference-descriptors-generic-id-control-explicit-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-capture-first':
        if name == 'intel-reference-descriptors-generic-id-capture-first-explicit-restart-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-capture-hold':
        if name == 'intel-reference-descriptors-generic-id-capture-first-no-restart-hold-20s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-double-restart':
        if name == 'intel-reference-descriptors-generic-id-capture-first-explicit-restart-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-sco-probe':
        if name == 'intel-reference-descriptors-generic-id-control-explicit-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-sco-bulk-probe':
        if name == 'intel-reference-descriptors-generic-id-control-explicit-5s':
            print(name)
    elif sys.argv[2] == '--intel-reference-generic-sco-bulk-capture-first':
        if name == 'intel-reference-descriptors-generic-id-capture-first-explicit-restart-5s':
            print(name)
    elif sys.argv[2] == '--event-packet-matrix':
        if name in (
            'standard-full-developer-capture-first-explicit-5s',
            'event64-full-developer-capture-first-explicit-5s',
        ):
            print(name)
    elif sys.argv[2] == '--physical-descriptor-matrix':
        if name in (
            'standard-full-developer-capture-first-explicit-5s',
            'bcdusb201-full-developer-capture-first-explicit-5s',
            'bcddevice0-full-developer-capture-first-explicit-5s',
            'no-strings-full-developer-capture-first-explicit-5s',
            'intel-metadata-full-developer-capture-first-explicit-5s',
            'no-hci-alt-full-developer-capture-first-explicit-5s',
            'no-hci-alt-full-developer-control-explicit-5s',
        ):
            print(name)
    elif sys.argv[2] == '--restart-only':
        if name in (
            'standard-full-developer-capture-first-explicit-5s',
            'broadcom-standard-full-developer-capture-first-explicit-restart-5s',
        ):
            print(name)
    elif row[3] == 'control' or name in (
        'composite-full-developer-capture-first-automatic-5s',
        'standard-full-developer-capture-first-explicit-5s',
        'broadcom-standard-full-developer-capture-first-explicit-restart-5s',
    ):
        print(name)
PY

echo "Running $(/usr/bin/wc -l < "$OUT/cases.txt" | tr -d ' ') sequential cases for mode $MODE."
if [[ "$MODE" != "--internal-connector-only" && "$MODE" != "--omit-idle-sco-control" ]]; then
  /usr/bin/sudo -v
fi
while IFS= read -r CASE; do
  [[ -n "$CASE" ]] || continue
  SAFE="${CASE//[^A-Za-z0-9._-]/_}"
  MATRIX_ARGS=(--native --quick --case "$CASE" --client "$CLIENT" --server "$SERVER" --keychain "$KC")
  if [[ "$CASE" == "standard-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "omit-idle-sco-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "composite-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "broadcom-standard-full-developer-capture-first-explicit-restart-5s" || \
        "$CASE" == "broadcom-e0-full-developer-capture-first-explicit-restart-5s" || \
        "$CASE" == "broadcom-minimal-e0-full-developer-capture-first-explicit-restart-5s" || \
        "$CASE" == "broadcom-minimal-e0-event64-full-developer-capture-first-explicit-restart-5s" || \
        "$CASE" == "broadcom-minimal-e0-internal-metadata-full-developer-capture-first-explicit-restart-5s" || \
        "$CASE" == "csr-e0-full-developer-capture-first-explicit-restart-5s" || \
        "$CASE" == "intel-8087-0032-clone-full-capture-first-automatic-restart-5s" || \
        "$CASE" == "intel-8087-0032-clone-internal-connector-full-capture-first-automatic-restart-5s" || \
        "$CASE" == "intel-reference-descriptors-generic-id-capture-first-explicit-restart-5s" || \
        "$CASE" == "event64-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "bcdusb201-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "bcddevice0-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "no-strings-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "intel-metadata-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "no-hci-alt-full-developer-capture-first-explicit-5s" || \
        "$CASE" == "internal-connector-full-developer-capture-first-explicit-5s" ]]; then
    MATRIX_ARGS+=(--restart-bluetoothd-after-capture)
  fi
  if [[ "$MODE" == "--intel-clone-capture-hold" ]]; then
    MATRIX_ARGS+=(--observe-seconds 20 --observe-interval 1)
  fi
  if [[ "$MODE" == "--intel-clone-bulk-alt-capture-hold" ]]; then
    MATRIX_ARGS+=(--observe-seconds 20 --observe-interval 1)
  fi
  if [[ "$MODE" == "--intel-reference-generic-bulk-alt-capture-hold" ]]; then
    # Keep USB/IP traffic attributable to the native stack: no IOUSBLib probe
    # may claim the virtual interface or select its alternate setting.
    MATRIX_ARGS+=(--observe-seconds 20 --observe-interval 1 --skip-interface-probes)
  fi
  if [[ "$MODE" == "--intel-reference-generic-product-name-capture-hold" ]]; then
    # This is a one-field descriptor A/B; preserve attribution by skipping all
    # auxiliary interface opens during bluetoothd's candidate scan.
    MATRIX_ARGS+=(--observe-seconds 20 --observe-interval 1 --skip-interface-probes)
  fi
  if [[ "$MODE" == "--generic-auto-enumeration-matrix" ]]; then
    # Pure host enumeration/adoption: force automatic mode, keep the internal
    # controller captured, and avoid auxiliary interface opens during the
    # observation window so all USB/HCI traffic remains attributable.
    MATRIX_ARGS+=(--configuration automatic --observe-seconds 20 --observe-interval 1 --skip-interface-probes)
  fi
  if [[ "$MODE" == "--intel-clone-product-name-capture-hold" ]]; then
    # Exact internal VID/PID plus product name; keep capture active and avoid
    # diagnostic interface opens so the daemon's candidate evaluation is visible.
    MATRIX_ARGS+=(--observe-seconds 20 --observe-interval 1 --skip-interface-probes)
  fi
  if [[ "$MODE" == "--intel-reference-generic-capture-hold" ]]; then
    MATRIX_ARGS+=(--observe-seconds 20 --observe-interval 1)
  fi
  if [[ "$MODE" == "--sco-alt-probe" ]]; then
    MATRIX_ARGS+=(--probe-sco-alternates)
  fi
  if [[ "$MODE" == "--intel-reference-generic-sco-probe" ]]; then
    MATRIX_ARGS+=(--probe-sco-alternates)
  fi
  if [[ "$MODE" == "--intel-reference-generic-sco-bulk-probe" ]]; then
    MATRIX_ARGS+=(--probe-sco-alternates --sco-endpoints-as-bulk)
  fi
  if [[ "$MODE" == "--intel-reference-generic-sco-bulk-capture-first" ]]; then
    # Keep the daemon adoption window uncontended: no diagnostic client opens
    # either interface while bluetoothd scans the deliberately Bulk-described
    # SCO candidate. The earlier control run already measured pipe creation.
    MATRIX_ARGS+=(--sco-endpoints-as-bulk --skip-interface-probes)
  fi
  if [[ "$MODE" == "--broadcom-e0-interface-probe" ]]; then
    # Check the HCI interface and the separate SCO interface on the same
    # controlled Broadcom fixture; this does not capture the built-in adapter.
    MATRIX_ARGS+=(--probe-sco-alternates)
  fi
  if [[ "$MODE" == "--bulk-serialization-probe" ]]; then
    MATRIX_ARGS+=(--probe-bulk-serialization)
  fi
  if [[ "$MODE" == "--hci-init-command-matrix" ]]; then
    MATRIX_ARGS+=(--probe-hci-init-command-matrix)
  fi
  if [[ "$MODE" == "--intel-reference-generic-explicit-observe" ]]; then
    MATRIX_ARGS+=(--observe-seconds 20 --observe-interval 1)
  fi
  if [[ "$MODE" == "--intel-reference-generic-double-restart" ]]; then
    MATRIX_ARGS+=(--restart-bluetoothd-after-capture-twice)
  fi
  if [[ "${VCOM_SKIP_INTERFACE_PROBES:-0}" == "1" ]]; then
    MATRIX_ARGS+=(--skip-interface-probes)
  fi
  echo "RUN $CASE"
  if /usr/bin/python3 "$MATRIX" "${MATRIX_ARGS[@]}" \
      > "$OUT/$SAFE.jsonout" 2> "$OUT/$SAFE.stderr"; then
    echo "DONE $CASE"
  else
    echo "FAIL $CASE (see $SAFE.stderr)"
  fi
done < "$OUT/cases.txt"

if [[ "$MODE" == "--intel-reference-generic-sco-bulk-capture-first" || "$MODE" == "--generic-auto-enumeration-matrix" || "$MODE" == "--standard-restart-only" || "$MODE" == "--restart-only" || "$MODE" == "--csr-matrix" || "$MODE" == "--broadcom-restart-only" || "$MODE" == "--broadcom-e0-restart-only" || "$MODE" == "--broadcom-minimal-e0-restart-only" || "$MODE" == "--broadcom-minimal-e0-descriptor-matrix" || "$MODE" == "--intel-clone-restart-only" || "$MODE" == "--intel-clone-capture-hold" || "$MODE" == "--intel-clone-bulk-alt-capture-hold" || "$MODE" == "--intel-clone-internal-connector" || "$MODE" == "--intel-clone-product-name-capture-hold" || "$MODE" == "--intel-reference-generic-capture-first" || "$MODE" == "--intel-reference-generic-capture-hold" || "$MODE" == "--intel-reference-generic-bulk-alt-capture-hold" || "$MODE" == "--intel-reference-generic-product-name-capture-hold" || "$MODE" == "--intel-reference-generic-double-restart" || "$MODE" == "--descriptor-restart-matrix" || "$MODE" == "--sco-alt-probe" || "$MODE" == "--event-packet-matrix" || "$MODE" == "--physical-descriptor-matrix" ]]; then
  echo 'Releasing the capture and restarting bluetoothd for host recovery…'
  /usr/bin/sudo -n /bin/launchctl kickstart -k system/com.apple.bluetoothd
  sleep 3
  /usr/bin/python3 "$ROOT/tools/Report-Bluetooth-Controllers.py" --fast > "$OUT/after-recovery.json" || true
fi

/usr/bin/python3 - "$OUT" <<'PY'
import json, pathlib, sys
folder = pathlib.Path(sys.argv[1])
rows = []
for file in sorted(folder.glob('*.jsonout')):
    text = file.read_text(errors='replace')
    start = text.find('{')
    if start < 0: continue
    try: data = json.loads(text[start:])
    except Exception: continue
    rows.append({key: data.get(key) for key in (
        'case', 'identity_profile', 'descriptor_profile', 'usb_speed',
        'usb_product_string_request_count', 'usb_product_string_success_count',
        'usb_product_string_names_returned', 'usb_product_string_exact_internal_name_seen',
        'usb_product_string_responses',
        'configuration_mode', 'internal_connector_capability_advertised', 'hci_reset_observed',
        'client_graceful_shutdown_completed', 'client_graceful_shutdown_log_marker',
        'deferred_no_worker_endpoint_commands', 'deferred_no_worker_endpoint_acks',
        'deferred_no_worker_endpoint_ack_failures',
        'legacy_hci_reset_observed', 'bulk_serialized_hci_reset_observed',
        'host_hci_reset_observed', 'hci_reset_from_diagnostic_probe',
        'capture_first_hci_reset_candidate', 'hci_reset_attribution',
        'bulk_hci_init_command_matrix_passed',
        'bulk_hci_init_commands_passed', 'bulk_hci_init_commands_failed',
        'iousblib_bulk_hci_reset_roundtrip_passed',
        'iousblib_hci_pipe_api_evidence',
        'diagnostic_sco_endpoints_described_as_bulk', 'bluetooth_sco_transport_compliant',
        'usb_submit_count',
        'usb_bulk_serialization_selected', 'bulk_hci_commands',
        'iousblib_bulk_alt_pipe_check_passed',
        'iousblib_bulk_hci_reset_roundtrip_passed',
        'successful_usb_configuration', 'class_control_request_count',
        'interrupt_in_endpoint_0x81_submits', 'bulk_in_endpoint_0x82_submits',
        'bulk_out_endpoint_2_submits', 'isochronous_in_endpoint_0x83_submits',
        'isochronous_out_endpoint_0x03_submits',
        'isochronous_endpoint_0x83_or_0x03_submits',
        'iousblib_sco_interface_open_status', 'iousblib_sco_pipe_check_passed',
        'iousblib_sco_alt_settings_checked', 'iousblib_sco_alt_select_succeeded',
        'iousblib_sco_alt_settings_failed', 'iousblib_sco_alt_conformance_failed',
        'iousblib_sco_alt_selection_results',
        'iousblib_sco_pipe_ref_not_recognized_count',
        'iousblib_sco_active_pipe_properties_passed', 'iousblib_sco_active_isochronous_pipe_properties_passed',
        'iousblib_sco_active_alternates_with_pipes', 'iousblib_sco_active_alternates_with_non_isochronous_pipes',
        'iousblib_sco_pipe_query_count', 'iousblib_sco_pipe_query_failure_count',
        'iousblib_sco_pipe_api_evidence',
        'bluetoothd_interface_scan_true', 'bluetoothd_interface_scan_false',
        'bluetoothd_interface_scan_by_identity',
        'bluetoothd_identity_interface_scan_results',
        'bluetoothd_virtual_interface_scan_attribution',
        'bluetoothd_virtual_interface_scan_results',
        'bluetoothd_virtual_candidate_discovered',
        'bluetoothd_virtual_candidate_discoveries',
        'bluetoothd_virtual_candidate_selection_result',
        'bluetoothd_virtual_candidate_seen_in_scan',
        'bluetoothd_virtual_candidate_interfaces_found',
        'bluetoothd_candidate_evaluation_status',
        'bluetoothd_usb_discoveries',
        'bluetoothd_usb_reenumerate_statuses',
        'bluetoothd_supported_list_events',
        'bluetoothd_controller_selection_timeline',
        'virtual_exclusive_open_state', 'virtual_exclusive_open_conflicts',
        'virtual_exclusive_open_blockers',
        'bluetoothd_controller_selection_result',
        'bluetoothd_lifecycle_capture_window',
        'virtual_usb_location_id', 'internal_intel_usb_location_id',
        'virtual_usb_location_id_source', 'bluetoothd_virtual_open_observed',
        'usb_device_parent_paths',
        'virtual_interface_zero_alt_zero_matches_internal',
        'virtual_usb_interface_layouts', 'internal_intel_usb_interface_layouts',
        'virtual_usb_interface_layouts_match_internal',
        'virtual_usb_device_present_in_sample',
        'virtual_usb_device_configuration_in_sample',
        'virtual_usb_device_exclusive_owner_in_sample',
        'bluetoothd_owned_virtual_usb_device_in_sample',
        'virtual_usb_user_clients_during',
        'virtual_usb_userclient_creators_during',
        'bluetoothd_virtual_usb_userclient_present_during',
        'capture_active_in_sample',
        'virtual_usb_device_present_during_capture',
        'virtual_usb_device_configured_during_capture',
        'virtual_usb_device_exclusive_owner_during_capture',
        'bluetoothd_owned_virtual_usb_device_during_capture',
        'bluetoothd_owned_virtual_usb_device_any_snapshot',
        'virtual_usb_observations',
        'bluetoothd_internal_fallback', 'bluetoothd_external_not_found',
        'bluetoothd_use_internal_controller', 'bluetoothd_device_open_markers',
        'bluetoothd_device_create_markers', 'bluetoothd_hci_usb_init_markers',
        'bluetoothd_device_open_attribution',
        'bluetoothd_virtual_candidate_timeline',
        'bluetoothd_virtual_open_observed',
        'virtual_transport_stage', 'intel_firmware_selected_configuration_count',
        'pre_hci_attach_gate', 'bluetooth_service_log_line_count',
        'usb_control_transfer_count', 'usb_control_transfer_error_count',
        'usb_control_transfer_request_summary', 'usb_control_transfer_timeline',
        'usb_descriptor_reference_comparison',
        'bluetooth_service_log_source', 'bluetooth_service_log_matches',
        'attach_environment_log_source', 'attach_environment_log_line_count',
        'attach_environment_log_matches',
        'intel_firmware_selected_configuration_virtual_count',
        'hci_sender_attribution',
        'hci_control_command_count', 'hci_control_command_opcodes',
        'hci_interrupt_event_count',
        'hci_vendor_command_opcodes', 'hci_vendor_traffic_source_hint',
        'bluetoothd_restart_requested', 'bluetoothd_second_restart_requested', 'bluetoothd_pid_changed',
        'bluetoothd_pid_before_restart', 'bluetoothd_pid_after_restart',
        'usbhost_unrecoverable_userhci_exception_count',
        'usbhost_userhci_exception_attribution',
        'logs', 'service_plane_snapshot')})
(folder / 'summary.json').write_text(json.dumps(rows, indent=2) + '\n')
print(f"Completed {len(rows)} cases; report: {folder / 'summary.json'}")
for row in rows:
    print(json.dumps(row, separators=(',', ':')))
PY
