#!/bin/bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"
BT="$ROOT/MacOS-Virtual-USB-Bluetooth-Controller-Dongle"
if [[ ! -f "$BT/go.mod" ]]; then
  BT="$ROOT/macos-virtual-usb-bluetooth-controller-enumeration"
fi
[[ -f "$BT/go.mod" ]] || { echo "Bluetooth controller source not found: $BT" >&2; exit 2; }
OUT="$1"
BUILD="$2"
mkdir -p "$OUT" "$BUILD"
SDK="$(xcrun --sdk macosx --show-sdk-path)"
for arch in amd64 arm64; do
  target="$arch"; [[ "$arch" != amd64 ]] || target=x86_64
  (cd "$BT" && CGO_ENABLED=1 GOOS=darwin GOARCH="$arch" \
    CGO_CFLAGS="-arch $target -isysroot $SDK -mmacosx-version-min=14.0" \
    CGO_LDFLAGS="-arch $target -isysroot $SDK -mmacosx-version-min=14.0" \
    go build -o "$BUILD/bt-server-$target" ./src)
  xcrun swiftc -target "$target-apple-macos14.0" -sdk "$SDK" \
    -module-cache-path "$BUILD/swift-module-cache-$target" \
    "$HERE/BluetoothCableProbe.swift" -framework AudioToolbox -framework CoreAudio \
    -o "$BUILD/bt-probe-$target"
  xcrun --sdk macosx clang -arch "$target" -isysroot "$SDK" -mmacosx-version-min=14.0 \
    -fobjc-arc "$BT/tools/Bluetooth-Connect.m" -framework Foundation \
    -framework IOBluetooth -framework CoreAudio -o "$BUILD/bt-connect-$target"
done
lipo -create "$BUILD/bt-server-x86_64" "$BUILD/bt-server-arm64" -output "$OUT/BluetoothCableServer"
lipo -create "$BUILD/bt-connect-x86_64" "$BUILD/bt-connect-arm64" -output "$OUT/BluetoothCableConnect"
lipo -create "$BUILD/bt-probe-x86_64" "$BUILD/bt-probe-arm64" -output "$OUT/BluetoothCableProbe"

for arch in x86_64 arm64; do
  xcrun clang -arch "$arch" -fobjc-arc -framework Foundation -framework IOUSBHost -framework IOKit "$BT/tools/Test-Intel-Bluetooth-Capture.m" -o "$BUILD/capture-$arch"
done
lipo -create "$BUILD/capture-x86_64" "$BUILD/capture-arm64" -output "$OUT/IntelBluetoothCapture"
cp "$HERE/BluetoothCaptureBroker.sh" "$OUT/../Resources/BluetoothCaptureBroker.sh"
