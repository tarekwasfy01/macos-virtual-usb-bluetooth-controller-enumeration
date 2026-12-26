#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORKSPACE_ROOT="$(cd "$ROOT/../.." && pwd)"
MATRIX="$ROOT/tools/Run-Bluetooth-Switch-Matrix.py"
CLIENT="$(find "$ROOT/.mac-toolchain/bluetooth-adoption-matrix" \
  -type f -path '*/Local Bluetooth HCI Matrix Signed.app/Contents/MacOS/usbip-client-host' \
  -print0 | xargs -0 /bin/ls -t 2>/dev/null | /usr/bin/head -n 1)"

if [[ -z "$CLIENT" ]]; then
  echo "No previously signed Bluetooth matrix client found. Run the interactive matrix setup once first." >&2
  exit 2
fi
CLIENT_APP="${CLIENT%/Contents/MacOS/usbip-client-host}"
if ! /usr/bin/codesign --verify --deep --strict "$CLIENT_APP"; then
  echo "The existing signed matrix app is no longer valid; rebuild/sign it through the interactive matrix setup." >&2
  exit 2
fi
if ! /usr/bin/codesign --display --entitlements :- "$CLIENT_APP" 2>/dev/null |
  /usr/bin/grep -Fq '<key>com.apple.developer.usb.host-controller-interface</key>'; then
  echo "The signed matrix app lacks the USB host-controller entitlement." >&2
  exit 2
fi

source "$WORKSPACE_ROOT/.mac-toolchain/env.sh"
SERVER="$(/usr/bin/mktemp "${TMPDIR:-/tmp}/vcom-no-hci-alt-server.XXXXXX")"
trap '/bin/rm -f "$SERVER"' EXIT
(
  cd "$ROOT"
  go build -o "$SERVER" ./src
)

cat <<'MSG'
This focused run tests only the optional HCI interface-0 alternate-setting hypothesis.
It temporarily captures the internal Bluetooth USB device for up to 45 seconds and
releases it automatically. Enter the Mac administrator password at the sudo prompt;
do not send it in chat.
MSG
/usr/bin/sudo -v
/usr/bin/python3 "$MATRIX" \
  --native --quick \
  --case no-hci-alt-full-developer-capture-first-explicit-5s \
  --client "$CLIENT" \
  --server "$SERVER" \
  --restart-bluetoothd-after-capture
