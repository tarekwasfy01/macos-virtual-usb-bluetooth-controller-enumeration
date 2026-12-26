#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$ROOT/.mac-toolchain/bluetooth-adoption-matrix"
CLIENT="$WORK/usbip-client-host-live-20261215-025638"
SERVER="$WORK/usbip-server-live-20261215-025638"
APP="$ROOT/../Virtual Cables/build/Virtual Cables Bluetooth Preview.app"
CASE="generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"
for file in "$CLIENT" "$SERVER"; do
  [[ -x "$file" ]] || { echo "Missing recorded executable: $file"; exit 1; }
done
/usr/bin/codesign --verify --strict "$CLIENT"
echo "Local diagnostic replay. Bluetooth may disconnect temporarily."
echo "Authenticate in this Terminal. No signing keychain is needed."
/usr/bin/sudo -v
# The persistent Bluetooth lab may already use the historical port 43393.
# Reserve a free loopback port for this bounded replay without stopping it.
VCOM_MATRIX_ADDRESS="$(/usr/bin/python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print("127.0.0.1:"+str(s.getsockname()[1])); s.close()')"
export VCOM_MATRIX_ADDRESS
echo "Replay endpoint: $VCOM_MATRIX_ADDRESS"
reopen=0
cleanup() {
  if [[ "$reopen" == 1 ]]; then /usr/bin/open -a "$APP" || true; fi
}
trap cleanup EXIT
if /usr/bin/pgrep -f 'Virtual Cables Bluetooth Preview.app/Contents/MacOS/VirtualCables' >/dev/null; then
  /usr/bin/osascript -e "tell application \"$APP\" to quit"
  reopen=1
  /bin/sleep 3
fi
cd "$ROOT"
/usr/bin/python3 tools/Run-Bluetooth-Switch-Matrix.py \
  --case "$CASE" --native --client "$CLIENT" --server "$SERVER" \
  --quick --audio-only --observe-seconds 20 --skip-interface-probes \
  --restart-bluetoothd-after-capture
