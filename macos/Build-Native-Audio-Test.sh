#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PROFILE="${1:-$HOME/Downloads/Virtual_Audio_Cables_Bluetooth.provisionprofile}"
IDENTITY="${2:?Pass the matching Apple Development certificate SHA1}"
BT="$ROOT/macos-virtual-usb-bluetooth-controller-enumeration"
OUT="${VIRTUAL_CABLES_APP_OUTPUT:-$ROOT/build/native-test/Virtual Audio Cables via Bluetooth.app}"
WORK="$(mktemp -d /private/tmp/vac-native.XXXXXX)"
trap 'rm -rf "$WORK"' EXIT
SDK="$(xcrun --sdk macosx --show-sdk-path)"
SWIFT_CACHE="${VIRTUAL_CABLES_SWIFT_CACHE:-$WORK/swift-cache}"
ARCH="$(uname -m)"
case "$ARCH" in x86_64) GOARCH=amd64;; arm64) GOARCH=arm64;; *) exit 2;; esac
openssl cms -verify -noverify -inform DER -in "$PROFILE" > "$WORK/profile.plist" 2>/dev/null
python3 - "$WORK" "$IDENTITY" "$ROOT" <<'PY'
import hashlib,plistlib,sys,pathlib
work=pathlib.Path(sys.argv[1]); identity=sys.argv[2].upper()
p=plistlib.loads((work/'profile.plist').read_bytes())
e=p['Entitlements']
assert e['com.apple.application-identifier']=='9NND3237CS.com.tarekwasfy.virtualaudiocables.bluetooth'
assert e.get('com.apple.developer.usb.host-controller-interface') is True
assert identity in [hashlib.sha1(c).hexdigest().upper() for c in p['DeveloperCertificates']]
ent=plistlib.loads((pathlib.Path(sys.argv[3])/'macos/VirtualCables.entitlements').read_bytes())
ent.pop('com.apple.security.app-sandbox',None)
(work/'app.plist').write_bytes(plistlib.dumps(ent))
PY
C="$OUT/Contents"
mkdir -p "$C/MacOS" "$C/Frameworks" "$C/Helpers" "$C/Resources"
cp "$ROOT/macos/Info.plist" "$C/Info.plist"
cp "$PROFILE" "$C/embedded.provisionprofile"
cp "$ROOT/macos/VirtualCablesManual.md" "$ROOT/macos/Virtual-Cables-CLI.py" "$ROOT/macos/BluetoothCaptureBroker.sh" "$C/Resources/"
cp "$ROOT/LICENSE" "$ROOT/THIRD-PARTY-NOTICES.md" "$C/Resources/"
cp -R "$ROOT/licenses" "$C/Resources/"
"$ROOT/tools/Build-Mac-Icon.sh" "$ROOT/assets/VirtualCables.png" "$C/Resources/AppIcon.icns"
export GOCACHE="${GOCACHE:-$WORK/go-cache}" GOPATH="${GOPATH:-$WORK/go-path}"
export CGO_ENABLED=1 GOOS=darwin GOARCH="$GOARCH" MACOSX_DEPLOYMENT_TARGET=14.0
(cd "$ROOT" && go build -buildmode=c-shared -o "$C/Frameworks/libVirtualCablesEngine.dylib" ./cmd/bluetooth-host)
rm -f "$C/Frameworks/libVirtualCablesEngine.h"
install_name_tool -id @rpath/libVirtualCablesEngine.dylib "$C/Frameworks/libVirtualCablesEngine.dylib"
(cd "$BT" && go build -o "$C/Helpers/BluetoothCableServer" ./src)
xcrun swiftc -sdk "$SDK" -module-cache-path "$SWIFT_CACHE" -O "$ROOT/macos/BluetoothCableProbe.swift" -framework AudioToolbox -framework CoreAudio -o "$C/Helpers/BluetoothCableProbe"
xcrun clang -fobjc-arc -framework Foundation -framework IOBluetooth -framework CoreAudio "$BT/tools/Bluetooth-Connect.m" -o "$C/Helpers/BluetoothCableConnect"
xcrun clang -fobjc-arc -framework Foundation -framework IOUSBHost -framework IOKit "$BT/tools/Test-Intel-Bluetooth-Capture.m" -o "$C/Helpers/IntelBluetoothCapture"
xcrun swiftc -sdk "$SDK" -module-cache-path "$SWIFT_CACHE" -parse-as-library -O -framework SwiftUI -framework AppKit \
  -L "$C/Frameworks" -lVirtualCablesEngine -Xlinker -rpath -Xlinker @executable_path/../Frameworks \
  "$ROOT/macos/VirtualCablesApp.swift" -o "$C/MacOS/VirtualCables"
for file in "$C"/Helpers/* "$C"/Frameworks/*.dylib; do
  codesign --force --options runtime --timestamp=none --sign "$IDENTITY" "$file"
done
codesign --force --options runtime --timestamp=none --generate-entitlement-der --sign "$IDENTITY" --entitlements "$WORK/app.plist" "$OUT"
codesign --verify --deep --strict --verbose=2 "$OUT"
printf 'Test app: %s\n' "$OUT"
