#!/bin/bash
set -euo pipefail

# Run this from Terminal or Finder as the logged-in user. Do not wrap the
# signing phase in `osascript ... with administrator privileges`: that moves
# keychain operations into root's security session, where the developer
# identity is not available.

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SOURCE_ROOT="$(cd "$ROOT/.." && pwd)"
CASE="intel-8087-0032-clone-capture-first-no-restart-hold-20s"
RESTART_DAEMON=0
CONFIGURATION_OVERRIDE=""
FCFE_RESPONSE_MATRIX=0
NATIVE_BROADCOM_FALLBACK_MATRIX=0
CONTROLLER_PROFILE_MATRIX=0
FOUR_IDENTITY_MATRIX=0
AUTO_CONNECT_VIRTUAL_PEER=0
A2DP_PLAYBACK_PROBE=0
case "${1:-}" in
    "") ;;
    --generic-intel-descriptors)
        CASE="intel-reference-descriptors-generic-id-capture-first-no-restart-hold-20s"
        ;;
    --generic-intel-descriptors-internal-product-name)
        CASE="intel-reference-descriptors-generic-id-internal-product-name-capture-first-no-restart-hold-20s"
        ;;
    --generic-intel-descriptors-internal-product-name-restart)
        CASE="intel-reference-descriptors-generic-id-internal-product-name-capture-first-no-restart-hold-20s"
        RESTART_DAEMON=1
        ;;
    --internal-intel-hci-restart)
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        RESTART_DAEMON=1
        ;;
    --internal-intel-hci-capture-hold)
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        ;;
    --internal-name-capture-hold)
        # Restore the profile that reached Stack initialization complete and
        # surfaced the synthetic headset in bluetoothd's LE scan.
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        RESTART_DAEMON=1
        ;;
    --internal-name-capture-hold-restart)
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        RESTART_DAEMON=1
        ;;
    --internal-name-audio-auto-connect)
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        RESTART_DAEMON=1
        AUTO_CONNECT_VIRTUAL_PEER=1
        ;;
    --internal-name-audio-a2dp-probe)
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        RESTART_DAEMON=1
        AUTO_CONNECT_VIRTUAL_PEER=1
        A2DP_PLAYBACK_PROBE=1
        ;;
    --internal-name-generic-hci)
        # Keep the newer generic-response experiment available explicitly.
        CASE="generic-cafe-auto-enumeration-internal-product-string-capture-first-hold-20s"
        ;;
    --external-name-capture-hold)
        # Strict A/B against --internal-name-capture-hold: same generic HCI
        # response profile and captured Intel descriptors, with only iProduct
        # changed so the Broadcom internal-name VSC path is avoided.
        CASE="generic-cafe-auto-enumeration-external-product-string-generic-hci-capture-first-hold-20s"
        ;;
    --external-name-capture-hold-restart)
        CASE="generic-cafe-auto-enumeration-external-product-string-generic-hci-capture-first-restart-hold-20s"
        RESTART_DAEMON=1
        ;;
    --external-intel-hci-restart)
        CASE="generic-cafe-auto-enumeration-external-product-string-intel-hci-capture-first-hold-20s"
        RESTART_DAEMON=1
        ;;
    --fcfe-response-matrix)
        CASE="generic-cafe-auto-enumeration-internal-product-string-generic-hci-capture-first-restart-hold-20s"
        RESTART_DAEMON=1
        FCFE_RESPONSE_MATRIX=1
        ;;
    --native-broadcom-fallback-matrix)
        # Try known macOS-matched Broadcom USB identities sequentially using
        # the same capture-first / fresh-daemon workflow. These are identity
        # experiments over the current emulator, not full chip emulations.
        CASE="native-usb-broadcom-reference-0a5c-21e8-capture-first-hold-20s"
        RESTART_DAEMON=1
        NATIVE_BROADCOM_FALLBACK_MATRIX=1
        ;;
    --controller-profile-matrix)
        # Compare the best generic attach candidate, a neutral-name generic
        # control, and published third-party USB identities one at a time.
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        CONTROLLER_PROFILE_MATRIX=1
        ;;
    --four-identity-matrix)
        # Reproduce the focused Dec 16 adoption run: one known-good generic
        # profile plus Broadcom, ASUS and CSR VID/PID-only variations.
        CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
        FOUR_IDENTITY_MATRIX=1
        ;;
    *)
        echo "Usage: $0 [--four-identity-matrix | --controller-profile-matrix | --native-broadcom-fallback-matrix | existing case options]" >&2
        exit 2
        ;;
esac
CLIENT_SOURCE="${VCOM_CLIENT_SOURCE:-$SOURCE_ROOT/cmd/usbip-client}"
GO="${VBT_GO:-$(command -v go || true)}"
KEY="$HOME/.codex/secrets/apple/usbip-mac-development.key"
CERT="$HOME/.codex/secrets/apple/mac_development_9NND3237CS.cer"
IDENTITY="3ABC8EDC37270B6C78CDB5C0EE4EAA0CB803FA41"
BUNDLE_ID="com.tarekwasfy.virtualserialportcables"
ENTITLEMENTS="${VCOM_CLIENT_ENTITLEMENTS:-$SOURCE_ROOT/Package/mac/USBHostController.entitlements}"
WORK="$ROOT/.mac-toolchain/bluetooth-adoption-matrix"
STAMP="$(/bin/date '+%Y%m%d-%H%M%S')"
CLIENT="$WORK/usbip-client-host-live-$STAMP"
SERVER="$WORK/usbip-server-live-$STAMP"
KEYCHAIN="$HOME/Library/Keychains/VCOM-BT-Live-$STAMP.keychain-db"
KEYCHAIN_PASSWORD=""
KEYCHAIN_CONFIRM=""
SEARCH_LIST="$WORK/keychain-search-list-$STAMP.txt"
KEYCHAIN_LIST_SET=0
LOG="$WORK/intel-live-$STAMP.log"
exec > >(tee -a "$LOG") 2>&1

cleanup() {
    if [[ "$KEYCHAIN_LIST_SET" == "1" && -r "$SEARCH_LIST" ]]; then
        PREVIOUS_KEYCHAINS=()
        while IFS= read -r item; do
            [[ -n "$item" ]] && PREVIOUS_KEYCHAINS+=("$item")
        done < <(/usr/bin/python3 - "$SEARCH_LIST" <<'PY'
import pathlib, shlex, sys
for item in shlex.split(pathlib.Path(sys.argv[1]).read_text()):
    print(item)
PY
)
        if ((${#PREVIOUS_KEYCHAINS[@]})); then
            /usr/bin/security list-keychains -d user -s "${PREVIOUS_KEYCHAINS[@]}" >/dev/null 2>&1 || true
        fi
    fi
    /usr/bin/security delete-keychain "$KEYCHAIN" >/dev/null 2>&1 || true
    /bin/rm -f "$SEARCH_LIST"
    unset KEYCHAIN_PASSWORD KEYCHAIN_CONFIRM
}
trap cleanup EXIT INT TERM

if [[ -z "$GO" ]]; then
    for candidate in "$SOURCE_ROOT"/.mac-toolchain/go-*/bin/go "$ROOT"/.mac-toolchain/go-*/bin/go; do
        if [[ -x "$candidate" ]]; then GO="$candidate"; break; fi
    done
fi
for path in "$CLIENT_SOURCE" "$KEY" "$CERT" "$ENTITLEMENTS" "$GO"; do
    if [[ ! -r "$path" ]]; then
        echo "Required input is missing or unreadable: $path" >&2
        exit 2
    fi
done
mkdir -p "$WORK"
if [[ "$AUTO_CONNECT_VIRTUAL_PEER" == "1" ]]; then
    echo "Building the Core Audio HFP/A2DP bridge helper…"
    /bin/bash "$ROOT/tools/Build-SCO-Audio-Bridge.sh"
fi
echo "Building the USB/IP emulator server from current source…"
(
    cd "$ROOT"
    CGO_ENABLED=1 \
        "$GO" build -o "$SERVER" ./src
)

if [[ ! -r /dev/tty ]]; then
    echo "Run this command from Terminal so you can set the temporary keychain password locally." >&2
    exit 2
fi
read -r -s -p "Set a password for the temporary signing keychain: " KEYCHAIN_PASSWORD </dev/tty
echo
read -r -s -p "Repeat the temporary keychain password: " KEYCHAIN_CONFIRM </dev/tty
echo
if [[ -z "$KEYCHAIN_PASSWORD" || "$KEYCHAIN_PASSWORD" != "$KEYCHAIN_CONFIRM" ]]; then
    echo "The password was empty or the two entries did not match. No signing or USB test was started." >&2
    exit 2
fi

echo "Creating the temporary signing keychain in the logged-in user session…"
/usr/bin/security create-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
/usr/bin/security set-keychain-settings -lut 900 "$KEYCHAIN"
/usr/bin/security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
/usr/bin/security import "$KEY" -k "$KEYCHAIN" -P '' -T /usr/bin/codesign -T /usr/bin/security >/dev/null
/usr/bin/security import "$CERT" -k "$KEYCHAIN" >/dev/null
# Include the codesign partition explicitly. Without it, Security may show a
# private-key authorization dialog (or return errSecInternalComponent) even
# though the key is trusted for /usr/bin/codesign and the keychain is unlocked.
/usr/bin/security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KEYCHAIN_PASSWORD" "$KEYCHAIN" >/dev/null

# Security may not resolve the imported identity reliably from an explicit
# --keychain alone. Match the known-good local matrix workflow: temporarily
# prepend this keychain to the user's search list, preserving and restoring the
# exact previous list in cleanup.
/usr/bin/security list-keychains -d user > "$SEARCH_LIST"
PREVIOUS_KEYCHAINS=()
while IFS= read -r item; do
    [[ -n "$item" ]] && PREVIOUS_KEYCHAINS+=("$item")
done < <(/usr/bin/python3 - "$SEARCH_LIST" <<'PY'
import pathlib, shlex, sys
for item in shlex.split(pathlib.Path(sys.argv[1]).read_text()):
    print(item)
PY
)
if ((${#PREVIOUS_KEYCHAINS[@]})); then
    /usr/bin/security list-keychains -d user -s "$KEYCHAIN" "${PREVIOUS_KEYCHAINS[@]}" >/dev/null
    KEYCHAIN_LIST_SET=1
fi

if ! /usr/bin/security find-identity -v -p codesigning "$KEYCHAIN" 2>/dev/null | /usr/bin/grep -Fq "$IDENTITY"; then
    echo "Temporary signing identity was not created. No USB test was started." >&2
    exit 2
fi

echo "Building the current client…"
(
    cd "$SOURCE_ROOT"
    CGO_ENABLED=1 \
        "$GO" \
        build -o "$CLIENT" ./cmd/usbip-client
)
echo "Signing the client with the explicit ephemeral keychain…"
/usr/bin/security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
/usr/bin/codesign --force --sign "$IDENTITY" --keychain "$KEYCHAIN" \
    --identifier "$BUNDLE_ID" --entitlements "$ENTITLEMENTS" \
    --timestamp=none "$CLIENT"
/usr/bin/codesign --verify --strict --verbose=2 --keychain "$KEYCHAIN" "$CLIENT"
unset KEYCHAIN_PASSWORD KEYCHAIN_CONFIRM
/usr/bin/codesign --display --entitlements :- --keychain "$KEYCHAIN" "$CLIENT" 2>/dev/null \
    | /usr/bin/grep -F 'com.apple.developer.usb.host-controller-interface' >/dev/null

echo "Authenticate the local admin prompt in this Terminal before capture."
/usr/bin/sudo -v

echo "Running bounded capture-first attach test: $CASE"
cd "$ROOT"
RUN_ARGS=(
    --case "$CASE" \
    --native --client "$CLIENT" --server "$SERVER" --keychain "$KEYCHAIN" \
    --quick --audio-only --observe-seconds 20 --skip-interface-probes
)
if [[ "$AUTO_CONNECT_VIRTUAL_PEER" == "1" ]]; then
    RUN_ARGS+=(--auto-connect-virtual-peer --auto-connect-output-name "Virtual Bluetooth Headset")
    RUN_ARGS+=(--observe-seconds 25)
fi
if [[ "$A2DP_PLAYBACK_PROBE" == "1" ]]; then
    RUN_ARGS+=(--probe-a2dp-playback)
fi
if [[ -n "$CONFIGURATION_OVERRIDE" ]]; then
    RUN_ARGS+=(--configuration "$CONFIGURATION_OVERRIDE")
fi
if [[ "$RESTART_DAEMON" == "1" ]]; then
    RUN_ARGS+=(--restart-bluetoothd-after-capture)
fi
if [[ "$FOUR_IDENTITY_MATRIX" == "1" ]]; then
    MATRIX_DIR="$WORK/four-identity-matrix-$STAMP"
    /bin/mkdir -p "$MATRIX_DIR"
    INDEX="$MATRIX_DIR/index.tsv"
    printf 'case\texpected_identity\texit_status\tconsole_log\tstructured_report\n' > "$INDEX"
    MATRIX_FAILED=0
    candidates=(
        "generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s|automatic|CAFE:4011; Intel-reference descriptors; internal product name; Intel HCI replies"
        "identity-broadcom-0a5c-21e8-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s|explicit|0A5C:21E8 with the known-good Intel descriptor/HCI profile; identity-only A/B"
        "identity-asus-0b05-17cb-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s|explicit|0B05:17CB with the known-good Intel descriptor/HCI profile; identity-only A/B"
        "identity-csr-0a12-0001-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s|explicit|0A12:0001 with the known-good Intel descriptor/HCI profile; identity-only A/B"
    )
    for entry in "${candidates[@]}"; do
        case_name="${entry%%|*}"
        entry_data="${entry#*|}"
        config_mode="${entry_data%%|*}"
        identity_description="${entry_data#*|}"
        case_log="$MATRIX_DIR/$case_name.log"
        echo
        echo "Focused controller identity: $identity_description"
        set +e
        /usr/bin/python3 tools/Run-Bluetooth-Switch-Matrix.py \
            --case "$case_name" --native --client "$CLIENT" --server "$SERVER" \
            --keychain "$KEYCHAIN" --configuration "$config_mode" --quick --audio-only \
            --observe-seconds 20 --skip-interface-probes --restart-bluetoothd-after-capture \
            2>&1 | /usr/bin/tee "$case_log"
        CASE_STATUS=${PIPESTATUS[0]}
        set -e
        CASE_DIR="$(/usr/bin/sed -n 's/^Logs: //p' "$case_log" | /usr/bin/head -n 1)"
        SUMMARY_FILE=""
        if [[ -n "$CASE_DIR" && -f "$CASE_DIR/summary.json" ]]; then
            SUMMARY_FILE="$CASE_DIR/summary.json"
        fi
        printf '%s\t%s\t%s\t%s\t%s\n' \
            "$case_name" "$identity_description" "$CASE_STATUS" "$case_log" "$SUMMARY_FILE" >> "$INDEX"
        if [[ "$CASE_STATUS" != "0" ]]; then
            MATRIX_FAILED=1
            echo "Case returned $CASE_STATUS; inspect its report and confirm controller recovery before continuing." >&2
        fi
        /bin/sleep 5
    done
    echo
    echo "Four-identity matrix index: $INDEX"
    echo "USB configuration, daemon ownership, HCI Reset, stack initialization, and recovery are separate report fields."
    if [[ "$MATRIX_FAILED" == "1" ]]; then
        echo "One or more cases reported failure; inspect per-case logs and recovery snapshots." >&2
        exit 1
    fi
elif [[ "$CONTROLLER_PROFILE_MATRIX" == "1" ]]; then
    MATRIX_DIR="$WORK/controller-profile-matrix-$STAMP"
    /bin/mkdir -p "$MATRIX_DIR"
    INDEX="$MATRIX_DIR/index.tsv"
    printf 'case\texpected_identity\texit_status\tconsole_log\tstructured_report\n' > "$INDEX"
    MATRIX_FAILED=0
    candidates=(
        "generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s|automatic|CAFE:4011; Intel-reference descriptors; internal product name; Intel HCI replies"
        "identity-broadcom-0a5c-21e8-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s|explicit|0A5C:21E8 with the known-good Intel descriptor/HCI profile; identity-only A/B"
        "identity-asus-0b05-17cb-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s|explicit|0B05:17CB with the known-good Intel descriptor/HCI profile; identity-only A/B"
        "identity-csr-0a12-0001-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s|explicit|0A12:0001 with the known-good Intel descriptor/HCI profile; identity-only A/B"
        "generic-cafe-auto-enumeration-external-product-string-intel-hci-capture-first-hold-20s|explicit|CAFE:4011; Intel-reference descriptors; neutral product name; Intel HCI replies"
        "generic-cafe-auto-enumeration-internal-product-string-generic-hci-capture-first-restart-hold-20s|explicit|CAFE:4011; Intel-reference descriptors; internal product name; generic HCI replies"
        "native-usb-broadcom-reference-0a5c-21e8-capture-first-hold-20s|explicit|0A5C:21E8; published BCM20702-family identity and descriptor profile"
        "broadcom-minimal-e0-full-developer-capture-first-explicit-restart-5s|explicit|0A5C:21E8; Broadcom HCI profile; two-interface E0 HCI/SCO topology without IAD/diagnostic/DFU"
        "broadcom-minimal-e0-event64-full-developer-capture-first-explicit-restart-5s|explicit|0A5C:21E8; minimal E0 topology with 64-byte event endpoint"
        "broadcom-minimal-e0-internal-metadata-full-developer-capture-first-explicit-restart-5s|explicit|0A5C:21E8; minimal E0 topology with Intel-like BCD/string metadata"
        "native-usb-broadcom-id-only-asus-bt400-0b05-17cb-capture-first-hold-20s|explicit|0B05:17CB; ASUS BT-400 identity on shared BCM20702 test profile"
        "csr-e0-full-developer-capture-first-explicit-restart-5s|explicit|0A12:0001; CSR-style identity and standard HCI interface"
    )
    for entry in "${candidates[@]}"; do
        case_name="${entry%%|*}"
        entry_data="${entry#*|}"
        config_mode="${entry_data%%|*}"
        identity_description="${entry_data#*|}"
        case_log="$MATRIX_DIR/$case_name.log"
        echo
        echo "Controller profile: $identity_description"
        set +e
        /usr/bin/python3 tools/Run-Bluetooth-Switch-Matrix.py \
            --case "$case_name" --native --client "$CLIENT" --server "$SERVER" \
            --keychain "$KEYCHAIN" --configuration "$config_mode" --quick --audio-only --observe-seconds 20 \
            --skip-interface-probes --restart-bluetoothd-after-capture 2>&1 | /usr/bin/tee "$case_log"
        CASE_STATUS=${PIPESTATUS[0]}
        set -e
        CASE_DIR="$(/usr/bin/sed -n 's/^Logs: //p' "$case_log" | /usr/bin/head -n 1)"
        SUMMARY_FILE=""
        if [[ -n "$CASE_DIR" && -f "$CASE_DIR/summary.json" ]]; then
            SUMMARY_FILE="$CASE_DIR/summary.json"
        fi
        printf '%s\t%s\t%s\t%s\t%s\n' \
            "$case_name" "$identity_description" "$CASE_STATUS" "$case_log" "$SUMMARY_FILE" >> "$INDEX"
        if [[ "$CASE_STATUS" != "0" ]]; then
            MATRIX_FAILED=1
            echo "Case returned $CASE_STATUS; the runner's cleanup/recovery path handled teardown. Continuing." >&2
        fi
        /bin/sleep 5
    done
    echo
    echo "Controller profile matrix index: $INDEX"
    echo "Interpret HCI ownership and commands from each structured report; USB enumeration alone is not attach success."
    if [[ "$MATRIX_FAILED" == "1" ]]; then
        echo "One or more cases reported failure; inspect per-case logs and recovery snapshots." >&2
        exit 1
    fi
elif [[ "$NATIVE_BROADCOM_FALLBACK_MATRIX" == "1" ]]; then
    MATRIX_DIR="$WORK/native-broadcom-fallback-$STAMP"
    /bin/mkdir -p "$MATRIX_DIR"
    INDEX="$MATRIX_DIR/index.tsv"
    printf 'candidate\texpected_vid_pid\texit_status\tconsole_log\tstructured_report\n' > "$INDEX"
    MATRIX_FAILED=0
    # 0A5C:21E8 is the BCM20702-family reference identity; the other entries
    # are product IDs reported for supported Broadcom USB transports. The
    # emulated HCI firmware remains the project's shared BCM20702 test profile.
    candidates=(
        "native-usb-broadcom-reference-0a5c-21e8-capture-first-hold-20s|0A5C:21E8"
        "native-usb-broadcom-id-only-asus-bt400-0b05-17cb-capture-first-hold-20s|0B05:17CB"
        "native-usb-broadcom-id-only-bcm20702-module-0a5c-6417-capture-first-hold-20s|0A5C:6417"
        "native-usb-broadcom-id-only-bcm2070-0a5c-217d-capture-first-hold-20s|0A5C:217D"
    )
    for entry in "${candidates[@]}"; do
        case_name="${entry%%|*}"
        usb_identity="${entry#*|}"
        case_log="$MATRIX_DIR/$case_name.log"
        echo
        echo "Native Broadcom USB identity candidate=$usb_identity; capture-first attach and bluetoothd restart"
        set +e
        /usr/bin/python3 tools/Run-Bluetooth-Switch-Matrix.py \
            --case "$case_name" --native --client "$CLIENT" --server "$SERVER" \
            --keychain "$KEYCHAIN" --quick --observe-seconds 20 \
            --skip-interface-probes --restart-bluetoothd-after-capture \
            --unconfigure-internal-during-capture 2>&1 \
            | /usr/bin/tee "$case_log"
        CASE_STATUS=${PIPESTATUS[0]}
        set -e
        CASE_DIR="$(/usr/bin/sed -n 's/^Logs: //p' "$case_log" | /usr/bin/head -n 1)"
        SUMMARY_FILE=""
        if [[ -n "$CASE_DIR" && -f "$CASE_DIR/summary.json" ]]; then
            SUMMARY_FILE="$CASE_DIR/summary.json"
        fi
        printf '%s\t%s\t%s\t%s\t%s\n' \
            "$case_name" "$usb_identity" "$CASE_STATUS" "$case_log" "$SUMMARY_FILE" >> "$INDEX"
        if [[ "$CASE_STATUS" != "0" ]]; then
            MATRIX_FAILED=1
            echo "Case returned $CASE_STATUS; recovery ran in the matrix runner's cleanup path. Continuing after a short settle." >&2
        fi
        /bin/sleep 5
    done
    echo
    echo "Native Broadcom fallback matrix index: $INDEX"
    echo "These results compare USB identity matching; they do not prove full firmware/chipset emulation."
    if [[ "$MATRIX_FAILED" == "1" ]]; then
        echo "One or more cases reported failure; inspect per-case logs and recovery snapshots." >&2
        exit 1
    fi
elif [[ "$FCFE_RESPONSE_MATRIX" == "1" ]]; then
    MATRIX_DIR="$WORK/fcfe-response-matrix-$STAMP"
    /bin/mkdir -p "$MATRIX_DIR"
    INDEX="$MATRIX_DIR/index.tsv"
    printf 'candidate\texit_status\tconsole_log\tstructured_report\n' > "$INDEX"
    MATRIX_FAILED=0
    # These are the conservative Unknown Command baseline and the small set of
    # parser-derived candidates justified by local disassembly/captures. Keep
    # every other identity, descriptor, timing and restart parameter fixed.
    for candidate in 01 00:04:00:00 00:04:00:01 00:04:00:02 00:04:01:02; do
        safe_candidate="${candidate//:/-}"
        case_log="$MATRIX_DIR/$safe_candidate.log"
        echo
        echo "FCFE candidate=$candidate; restarting via capture-first and fresh bluetoothd scan"
        set +e
        /usr/bin/python3 tools/Run-Bluetooth-Switch-Matrix.py \
            "${RUN_ARGS[@]}" --fcfe-return-parameters "$candidate" 2>&1 \
            | /usr/bin/tee "$case_log"
        CASE_STATUS=${PIPESTATUS[0]}
        set -e
        CASE_DIR="$(/usr/bin/sed -n 's/^Logs: //p' "$case_log" | /usr/bin/head -n 1)"
        SUMMARY_FILE=""
        if [[ -n "$CASE_DIR" && -f "$CASE_DIR/summary.json" ]]; then
            SUMMARY_FILE="$CASE_DIR/summary.json"
        fi
        printf '%s\t%s\t%s\t%s\n' "$candidate" "$CASE_STATUS" "$case_log" "$SUMMARY_FILE" >> "$INDEX"
        if [[ "$CASE_STATUS" != "0" ]]; then
            MATRIX_FAILED=1
            echo "Case returned $CASE_STATUS; recovery ran in the matrix runner's cleanup path. Continuing after a short settle." >&2
        fi
        /bin/sleep 5
    done
    echo
    echo "FCFE response matrix index: $INDEX"
    if [[ "$MATRIX_FAILED" == "1" ]]; then
        echo "One or more cases reported failure; inspect per-case logs and recovery snapshots." >&2
        exit 1
    fi
else
    /usr/bin/python3 tools/Run-Bluetooth-Switch-Matrix.py \
        "${RUN_ARGS[@]}"
fi
echo "Run log: $LOG"
