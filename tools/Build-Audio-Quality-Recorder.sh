#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP="${1:-$ROOT/.mac-toolchain/Audio-Quality-Recorder.app}"
CONTENTS="$APP/Contents"
mkdir -p "$CONTENTS/MacOS"
SDK="$(xcrun --sdk macosx --show-sdk-path)"
MODULE_CACHE="${TMPDIR:-/private/tmp}/vcom-audio-recorder-module-cache"
mkdir -p "$MODULE_CACHE"
xcrun --sdk macosx swiftc -sdk "$SDK" -module-cache-path "$MODULE_CACHE" -target x86_64-apple-macos12.0 \
  "$ROOT/tools/Audio-Quality-Recorder.swift" -framework AVFoundation \
  -o "$CONTENTS/MacOS/Audio-Quality-Recorder"
cat > "$CONTENTS/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>Audio-Quality-Recorder</string>
<key>CFBundleIdentifier</key><string>com.virtualbluetoothaudiocables.AudioQualityRecorder</string>
<key>CFBundleName</key><string>Audio Quality Recorder</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSMinimumSystemVersion</key><string>12.0</string>
<key>LSUIElement</key><true/>
<key>NSMicrophoneUsageDescription</key><string>Measure the selected Bluetooth Cable input audio during a local diagnostic run.</string>
</dict></plist>
PLIST
/usr/bin/codesign --force --sign - "$APP"
printf 'Built %s\n' "$APP"
