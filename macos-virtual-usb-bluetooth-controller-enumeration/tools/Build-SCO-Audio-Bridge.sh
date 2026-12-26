#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP="$ROOT/.mac-toolchain/SCO-Audio-Bridge.app"
CONTENTS="$APP/Contents"
SDK="$(xcrun --sdk macosx --show-sdk-path)"
mkdir -p "$CONTENTS/MacOS"

for ARCH in arm64 x86_64; do
  xcrun swiftc -O -sdk "$SDK" -target "$ARCH-apple-macos12.0" \
    -module-cache-path "$ROOT/.mac-toolchain/swift-module-cache" \
    -framework AVFoundation -framework Foundation \
    "$ROOT/tools/SCO-Audio-Bridge.swift" \
    -o "$CONTENTS/MacOS/SCO-Audio-Bridge.$ARCH"
done
xcrun lipo -create "$CONTENTS/MacOS/SCO-Audio-Bridge.arm64" "$CONTENTS/MacOS/SCO-Audio-Bridge.x86_64" \
  -output "$CONTENTS/MacOS/SCO-Audio-Bridge"
rm "$CONTENTS/MacOS/SCO-Audio-Bridge.arm64" "$CONTENTS/MacOS/SCO-Audio-Bridge.x86_64"
chmod 755 "$CONTENTS/MacOS/SCO-Audio-Bridge"

cat > "$CONTENTS/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key><string>SCO-Audio-Bridge</string>
	<key>CFBundleIdentifier</key><string>com.tarekwasfy.virtualbluetoothaudio.sco-audio-bridge</string>
	<key>CFBundleName</key><string>SCO Audio Bridge</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>LSMinimumSystemVersion</key><string>12.0</string>
	<key>NSMicrophoneUsageDescription</key>
	<string>Capture microphone audio for the selected Bluetooth Hands-Free cable.</string>
</dict>
</plist>
PLIST
echo "Built $APP"
