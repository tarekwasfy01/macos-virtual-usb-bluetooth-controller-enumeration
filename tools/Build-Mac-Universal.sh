#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TOOLCHAIN_ENV="$ROOT/../../.mac-toolchain/env.sh"
if ! command -v go >/dev/null 2>&1 && [[ -f "$TOOLCHAIN_ENV" ]]; then
  # shellcheck disable=SC1090
  source "$TOOLCHAIN_ENV"
fi
if ! command -v go >/dev/null 2>&1; then
  echo "Go was not found. Install Go or provide the project .mac-toolchain setup." >&2
  exit 1
fi
if ! command -v xcrun >/dev/null 2>&1; then
  echo "Xcode Command Line Tools are required (xcrun is missing)." >&2
  exit 1
fi

BUILD="$ROOT/.mac-toolchain/mac-universal"
APP="$ROOT/Release/Virtual Bluetooth Device Studio.app"
mkdir -p "$BUILD" "$ROOT/Release"
export GOCACHE="$ROOT/.mac-toolchain/go-cache"
cd "$ROOT"

bash "$ROOT/tools/Build-SCO-Audio-Bridge.sh"

for ARCH in amd64 arm64; do
  if [[ "$ARCH" == "amd64" ]]; then
    CLANG_ARCH=x86_64
  else
    CLANG_ARCH=arm64
  fi
  echo "Building macOS $CLANG_ARCH server..."
  CGO_ENABLED=1 GOOS=darwin GOARCH="$ARCH" \
    CC="xcrun --sdk macosx clang -arch $CLANG_ARCH" \
    go build -trimpath -o "$BUILD/VirtualBluetoothDeviceStudio.$CLANG_ARCH" ./src
done

xcrun lipo -create \
  "$BUILD/VirtualBluetoothDeviceStudio.x86_64" \
  "$BUILD/VirtualBluetoothDeviceStudio.arm64" \
  -output "$ROOT/Release/VirtualBluetoothDeviceStudio"
chmod 755 "$ROOT/Release/VirtualBluetoothDeviceStudio"
xcrun lipo -info "$ROOT/Release/VirtualBluetoothDeviceStudio"
echo "Built universal macOS server: $ROOT/Release/VirtualBluetoothDeviceStudio"
echo "Core Audio helper: $ROOT/.mac-toolchain/SCO-Audio-Bridge.app"

echo "Building SwiftUI macOS app..."
for ARCH in arm64 x86_64; do
  xcrun swiftc -O -sdk "$(xcrun --sdk macosx --show-sdk-path)" \
    -parse-as-library \
    -target "$ARCH-apple-macos12.0" \
    -module-cache-path "$ROOT/.mac-toolchain/swift-module-cache" \
    -framework SwiftUI -framework AppKit \
    "$ROOT/tools/MacApp.swift" -o "$BUILD/MacApp.$ARCH"
done

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Helpers/SCO-Audio-Bridge.app/Contents" "$APP/Contents/Resources/Licenses"
xcrun lipo -create "$BUILD/MacApp.arm64" "$BUILD/MacApp.x86_64" -output "$APP/Contents/MacOS/VirtualBluetoothDeviceStudio"
cp "$ROOT/Release/VirtualBluetoothDeviceStudio" "$APP/Contents/Helpers/VirtualBluetoothDeviceStudioServer"
cp -R "$ROOT/.mac-toolchain/SCO-Audio-Bridge.app/Contents" "$APP/Contents/Helpers/SCO-Audio-Bridge.app/"
cp "$ROOT"/LICENSES/* "$APP/Contents/Resources/Licenses/"
cat > "$APP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>VirtualBluetoothDeviceStudio</string>
<key>CFBundleIdentifier</key><string>com.tarekwasfy.virtualbluetoothaudio</string>
<key>CFBundleName</key><string>Virtual Bluetooth Device Studio</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSMinimumSystemVersion</key><string>12.0</string>
<key>NSHighResolutionCapable</key><true/>
</dict></plist>
PLIST
chmod 755 "$APP/Contents/MacOS/VirtualBluetoothDeviceStudio" "$APP/Contents/Helpers/VirtualBluetoothDeviceStudioServer" "$APP/Contents/Helpers/SCO-Audio-Bridge.app/Contents/MacOS/SCO-Audio-Bridge"
echo "Built macOS app bundle: $APP"
