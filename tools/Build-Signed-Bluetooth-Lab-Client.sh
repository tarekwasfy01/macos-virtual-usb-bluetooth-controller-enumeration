#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SOURCE_ROOT="$(cd "$ROOT/.." && pwd)"
OUT="$ROOT/.mac-toolchain/Bluetooth-Lab/usbip-client-host"
WORK="$ROOT/.mac-toolchain/Bluetooth-Lab"
READY="$WORK/client-ready.sha256"
GO="${VBT_GO:-$(command -v go || true)}"
KEY="$HOME/.codex/secrets/apple/usbip-mac-development.key"
CERT="$HOME/.codex/secrets/apple/mac_development_9NND3237CS.cer"
IDENTITY="3ABC8EDC37270B6C78CDB5C0EE4EAA0CB803FA41"
BUNDLE_ID="com.tarekwasfy.virtualserialportcables"
ENTITLEMENTS="${VCOM_CLIENT_ENTITLEMENTS:-$SOURCE_ROOT/Package/mac/USBHostController.entitlements}"
STAMP="$(/bin/date '+%Y%m%d-%H%M%S')"
KEYCHAIN="$HOME/Library/Keychains/VCOM-BT-Lab-$STAMP.keychain-db"
SEARCH_LIST="$WORK/keychain-search-list-$STAMP.txt"
KEYCHAIN_PASSWORD=""
KEYCHAIN_CONFIRM=""
KEYCHAIN_LIST_SET=0

cleanup() {
    if [[ "$KEYCHAIN_LIST_SET" == 1 && -r "$SEARCH_LIST" ]]; then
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
CLIENT_SOURCE="${VCOM_CLIENT_SOURCE:-$SOURCE_ROOT/cmd/usbip-client}"
[[ -n "$GO" ]] || { echo "Go not found; install Go or set VBT_GO." >&2; exit 2; }
for path in "$GO" "$CLIENT_SOURCE" "$KEY" "$CERT" "$ENTITLEMENTS"; do
    [[ -r "$path" ]] || { echo "Missing signing/build input: $path" >&2; exit 2; }
done
mkdir -p "$WORK"
/bin/rm -f "$READY"
[[ -r /dev/tty ]] || { echo "Run from Terminal to enter the temporary keychain password locally." >&2; exit 2; }
read -r -s -p "Set a password for the temporary signing keychain: " KEYCHAIN_PASSWORD </dev/tty; echo
read -r -s -p "Repeat the temporary signing keychain password: " KEYCHAIN_CONFIRM </dev/tty; echo
[[ -n "$KEYCHAIN_PASSWORD" && "$KEYCHAIN_PASSWORD" == "$KEYCHAIN_CONFIRM" ]] || { echo "Passwords were empty or did not match." >&2; exit 2; }

echo "Building USB/IP host client…"
(
    cd "$(dirname "$CLIENT_SOURCE")/.."
    CGO_ENABLED=1 "$GO" build -o "$OUT.new" ./cmd/usbip-client
)
echo "Creating an ephemeral signing keychain in the logged-in user session…"
/usr/bin/security create-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
/usr/bin/security set-keychain-settings -lut 900 "$KEYCHAIN"
/usr/bin/security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
/usr/bin/security import "$KEY" -k "$KEYCHAIN" -P '' -T /usr/bin/codesign -T /usr/bin/security >/dev/null
/usr/bin/security import "$CERT" -k "$KEYCHAIN" >/dev/null
/usr/bin/security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KEYCHAIN_PASSWORD" "$KEYCHAIN" >/dev/null
/usr/bin/security list-keychains -d user > "$SEARCH_LIST"
PREVIOUS=()
while IFS= read -r item; do [[ -n "$item" ]] && PREVIOUS+=("$item"); done < <(
    /usr/bin/python3 - "$SEARCH_LIST" <<'PY'
import pathlib, shlex, sys
for item in shlex.split(pathlib.Path(sys.argv[1]).read_text()):
    print(item)
PY
)
if ((${#PREVIOUS[@]})); then
    /usr/bin/security list-keychains -d user -s "$KEYCHAIN" "${PREVIOUS[@]}" >/dev/null
    KEYCHAIN_LIST_SET=1
fi
/usr/bin/security find-identity -v -p codesigning "$KEYCHAIN" 2>/dev/null | /usr/bin/grep -Fq "$IDENTITY" || {
    echo "Temporary signing identity unavailable; no attach test can run." >&2; exit 2;
}
/usr/bin/codesign --force --sign "$IDENTITY" --keychain "$KEYCHAIN" --identifier "$BUNDLE_ID" \
    --entitlements "$ENTITLEMENTS" --timestamp=none "$OUT.new"
/usr/bin/codesign --verify --strict --verbose=2 --keychain "$KEYCHAIN" "$OUT.new"
mv "$OUT.new" "$OUT"
/usr/bin/shasum -a 256 "$OUT" | /usr/bin/awk '{print $1}' > "$READY"
echo "Signed USB/IP host client ready: $OUT"
