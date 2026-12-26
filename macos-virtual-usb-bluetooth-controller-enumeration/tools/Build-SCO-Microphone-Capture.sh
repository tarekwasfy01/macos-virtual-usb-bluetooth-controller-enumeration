#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP="$ROOT/.mac-toolchain/SCO-Microphone-Capture.app"
CONTENTS="$APP/Contents"
SDK="$(xcrun --sdk macosx --show-sdk-path)"
mkdir -p "$CONTENTS/MacOS"

xcrun swiftc -O -sdk "$SDK" -target arm64-apple-macos12.0 \
  -module-cache-path "$ROOT/.mac-toolchain/swift-module-cache" \
  -framework AVFoundation \
  -framework Foundation \
  "$ROOT/tools/SCO-Microphone-Capture.swift" \
  -o "$CONTENTS/MacOS/SCO-Microphone-Capture.arm64"
xcrun swiftc -O -sdk "$SDK" -target x86_64-apple-macos12.0 \
  -module-cache-path "$ROOT/.mac-toolchain/swift-module-cache" \
  -framework AVFoundation \
  -framework Foundation \
  "$ROOT/tools/SCO-Microphone-Capture.swift" \
  -o "$CONTENTS/MacOS/SCO-Microphone-Capture.x86_64"
xcrun lipo -create \
  "$CONTENTS/MacOS/SCO-Microphone-Capture.arm64" \
  "$CONTENTS/MacOS/SCO-Microphone-Capture.x86_64" \
  -output "$CONTENTS/MacOS/SCO-Microphone-Capture"
rm "$CONTENTS/MacOS/SCO-Microphone-Capture.arm64" "$CONTENTS/MacOS/SCO-Microphone-Capture.x86_64"
chmod 755 "$CONTENTS/MacOS/SCO-Microphone-Capture"
cat > "$CONTENTS/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key>
	<string>SCO-Microphone-Capture</string>
	<key>CFBundleIdentifier</key>
	<string>com.tarekwasfy.virtualbluetoothaudio.sco-microphone-capture</string>
	<key>CFBundleName</key>
	<string>SCO Microphone Capture</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSMicrophoneUsageDescription</key>
	<string>Capture microphone audio and send it as Bluetooth SCO audio to the selected USB/IP radio.</string>
</dict>
</plist>
PLIST
echo "Built $APP"
