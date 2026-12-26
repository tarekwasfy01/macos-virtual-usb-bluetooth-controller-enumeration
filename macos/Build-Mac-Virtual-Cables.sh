#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
VSPC_ROOT="$PROJECT_ROOT"
IDENTITY="${1:-${MAC_USBIP_SIGN_IDENTITY:-}}"
DEFAULT_PROFILE="$PROJECT_ROOT/Signing/Profiles/Virtual-Audio-Cables-Bluetooth-App-Development.provisionprofile"
if [[ ! -f "$DEFAULT_PROFILE" ]]; then
  DEFAULT_PROFILE="${HOME}/Downloads/Virtual_Audio_Cables_Bluetooth.provisionprofile"
fi
PROFILE="${2:-${VIRTUAL_CABLES_PROFILE:-$DEFAULT_PROFILE}}"
KEYCHAIN="${VIRTUAL_CABLES_KEYCHAIN:-}"
P12=""
KEYCHAIN_LIST_BACKUP=""
BUILD_ROOT="${VIRTUAL_CABLES_BUILD_ROOT:-$PROJECT_ROOT/build}"
OUTPUT="${VIRTUAL_CABLES_APP_OUTPUT:-$BUILD_ROOT/Virtual Audio Cables via Bluetooth.app}"
STAGING="$BUILD_ROOT/Virtual Cables.building.app"
BACKUP="$BUILD_ROOT/Virtual Cables.previous.app"
mkdir -p "$BUILD_ROOT" "$(dirname "$OUTPUT")"
CONTENTS="$STAGING/Contents"
FRAMEWORKS="$CONTENTS/Frameworks"
APP_EXECUTABLE="$CONTENTS/MacOS/VirtualCables"
ENGINE="$FRAMEWORKS/libVirtualCablesEngine.dylib"
BUILD_DIR="$BUILD_ROOT/universal"
SDK="$(xcrun --sdk macosx --show-sdk-path)"
MIN_VERSION=14.0
ENTITLEMENTS="$SCRIPT_DIR/VirtualCables.entitlements"
HELPER_ENTITLEMENTS="$SCRIPT_DIR/Bluetooth-Cable-Helpers.entitlements"
CAPTURE_ENTITLEMENTS="$SCRIPT_DIR/Bluetooth-Capture.entitlements"
SIGNING_ENTITLEMENTS_DIR=""

[[ -f "$PROFILE" ]] || { echo "Missing provisioning profile: $PROFILE" >&2; exit 2; }


PROFILE_PLIST="$(mktemp "${TMPDIR:-/tmp}/virtual-cables-profile.XXXXXX")"
KEYCHAIN_DIR=""
cleanup() {
  rm -f "$PROFILE_PLIST"
  if [[ -n "$SIGNING_ENTITLEMENTS_DIR" ]]; then rm -rf "$SIGNING_ENTITLEMENTS_DIR"; fi
  if [[ -d "$BACKUP" && ! -e "$OUTPUT" ]]; then mv "$BACKUP" "$OUTPUT"; fi
  rm -rf "$STAGING"
  if [[ -n "$KEYCHAIN_LIST_BACKUP" && -f "$KEYCHAIN_LIST_BACKUP" ]]; then
    RESTORE_KEYCHAINS=()
    while IFS= read -r line; do
      value="$(printf '%s\n' "$line" | sed -e 's/^[[:space:]]*//' -e 's/^"//' -e 's/"$//')"
      [[ -n "$value" ]] && RESTORE_KEYCHAINS+=("$value")
    done < "$KEYCHAIN_LIST_BACKUP"
    if [[ ${#RESTORE_KEYCHAINS[@]} -gt 0 ]]; then
      /usr/bin/security list-keychains -d user -s "${RESTORE_KEYCHAINS[@]}" >/dev/null 2>&1 || true
    fi
  fi
  if [[ -n "$KEYCHAIN_DIR" ]]; then
    /usr/bin/security delete-keychain "$KEYCHAIN" >/dev/null 2>&1 || true
    rm -rf "$KEYCHAIN_DIR"
  fi
  if [[ -n "$P12" ]]; then rm -f "$P12"; fi
}
trap cleanup EXIT
if [[ "${VIRTUAL_CABLES_DEVELOPER_UNSANDBOXED:-0}" == 1 ]]; then
  SIGNING_ENTITLEMENTS_DIR="$(mktemp -d "${TMPDIR:-/tmp}/virtual-cables-entitlements.XXXXXX")"
  ENTITLEMENTS="$SIGNING_ENTITLEMENTS_DIR/app.plist"
  HELPER_ENTITLEMENTS="$SIGNING_ENTITLEMENTS_DIR/helpers.plist"
  CAPTURE_ENTITLEMENTS="$SIGNING_ENTITLEMENTS_DIR/capture.plist"
  cp "$SCRIPT_DIR/VirtualCables.entitlements" "$ENTITLEMENTS"
  cp "$SCRIPT_DIR/Bluetooth-Cable-Helpers.entitlements" "$HELPER_ENTITLEMENTS"
  cp "$SCRIPT_DIR/Bluetooth-Capture.entitlements" "$CAPTURE_ENTITLEMENTS"
  /usr/libexec/PlistBuddy -c 'Delete :com.apple.security.app-sandbox' "$ENTITLEMENTS"
  /usr/libexec/PlistBuddy -c 'Delete :com.apple.security.app-sandbox' "$HELPER_ENTITLEMENTS"
  /usr/libexec/PlistBuddy -c 'Delete :com.apple.security.inherit' "$HELPER_ENTITLEMENTS"
  /usr/libexec/PlistBuddy -c 'Delete :com.apple.security.app-sandbox' "$CAPTURE_ENTITLEMENTS"
  /usr/libexec/PlistBuddy -c 'Delete :com.apple.security.inherit' "$CAPTURE_ENTITLEMENTS"
  echo 'Building developer-only test app without App Sandbox.'
fi
if ! /usr/bin/security cms -D -i "$PROFILE" -o "$PROFILE_PLIST" >/dev/null 2>&1 && \
   ! /usr/bin/openssl cms -verify -noverify -inform DER -in "$PROFILE" -out "$PROFILE_PLIST" >/dev/null 2>&1; then
  echo "The provisioning profile signature could not be decoded; no app was changed." >&2
  exit 2
fi
PROFILE_TEAM="$(/usr/libexec/PlistBuddy -c 'Print :TeamIdentifier:0' "$PROFILE_PLIST" 2>/dev/null || true)"
PROFILE_APP="$(/usr/libexec/PlistBuddy -c 'Print :Entitlements:com.apple.application-identifier' "$PROFILE_PLIST" 2>/dev/null || true)"
if [[ "$PROFILE_TEAM" != "9NND3237CS" || "$PROFILE_APP" != "9NND3237CS.com.tarekwasfy.virtualaudiocables.bluetooth" ]]; then
  echo "Profile must match Team 9NND3237CS and com.tarekwasfy.virtualaudiocables.bluetooth." >&2
  exit 2
fi
PROFILE_CERTIFICATES="$(python3 - "$PROFILE_PLIST" <<'PY'
import hashlib, plistlib, sys
profile = plistlib.load(open(sys.argv[1], 'rb'))
for certificate in profile.get('DeveloperCertificates', []):
    print(hashlib.sha1(certificate).hexdigest().upper())
PY
)"
if [[ -n "$IDENTITY" && "$PROFILE_CERTIFICATES" != *"$IDENTITY"* ]]; then
  echo "The requested signing identity is not included in the provisioning profile." >&2
  exit 2
fi
find_matching_identity() {
  local identities="$1"
  local candidate
  for candidate in $PROFILE_CERTIFICATES; do
    if [[ "$identities" == *"$candidate"* ]]; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  return 1
}
if [[ -n "$KEYCHAIN" ]]; then
  IDENTITIES="$(/usr/bin/security find-identity -v -p codesigning "$KEYCHAIN" 2>&1 || true)"
else
  IDENTITIES="$(/usr/bin/security find-identity -v -p codesigning 2>&1 || true)"
fi
if [[ -z "$IDENTITY" ]]; then
  IDENTITY="$(find_matching_identity "$IDENTITIES" || true)"
fi
if [[ -z "$KEYCHAIN" && -n "$IDENTITY" ]]; then
  LOGIN_KEYCHAIN="$HOME/Library/Keychains/login.keychain-db"
  if [[ -f "$LOGIN_KEYCHAIN" ]] && \
     /usr/bin/security find-identity -v -p codesigning "$LOGIN_KEYCHAIN" 2>&1 | grep -Fq "$IDENTITY"; then
    # Pin codesign to the keychain that owns the matching private key. The
    # system-wide search list can select another same-team certificate and
    # produce an invalid CMS signature for a universal app bundle.
    KEYCHAIN="$LOGIN_KEYCHAIN"
  fi
fi
if [[ -z "$KEYCHAIN" && \
      ( -z "$IDENTITY" || "$IDENTITIES" != *"$IDENTITY"* ) && \
      -f "$HOME/.codex/secrets/apple/usbip-mac-development.key" && \
      -f "$HOME/.codex/secrets/apple/mac_development_9NND3237CS.cer" ]]; then
  SIGN_CERT="$HOME/.codex/secrets/apple/mac_development_9NND3237CS.cer"
  SIGN_KEY="$HOME/.codex/secrets/apple/usbip-mac-development.key"
  CERT_SHA1="$(/usr/bin/openssl x509 -inform DER -in "$SIGN_CERT" -noout -fingerprint -sha1 | /usr/bin/sed 's/.*=//' | /usr/bin/tr -d ':')"
  KEY_PUBLIC_SHA256="$(/usr/bin/openssl pkey -in "$SIGN_KEY" -pubout -outform DER | /usr/bin/shasum -a 256 | /usr/bin/awk '{print $1}')"
  CERT_PUBLIC_SHA256="$(/usr/bin/openssl x509 -inform DER -in "$SIGN_CERT" -pubkey -noout | /usr/bin/openssl pkey -pubin -outform DER | /usr/bin/shasum -a 256 | /usr/bin/awk '{print $1}')"
  if [[ "$KEY_PUBLIC_SHA256" != "$CERT_PUBLIC_SHA256" || "$CERT_SHA1" != "3ABC8EDC37270B6C78CDB5C0EE4EAA0CB803FA41" ]]; then
    echo "The local Development key does not match the authorized certificate." >&2
    exit 2
  fi
  KEYCHAIN_DIR="$(mktemp -d "${TMPDIR:-/tmp}/virtual-cables-signing.XXXXXX")"
  KEYCHAIN="$KEYCHAIN_DIR/signing.keychain-db"
  KEYCHAIN_PASSWORD="$(/usr/bin/openssl rand -hex 24)"
  P12_PASSWORD="$(/usr/bin/openssl rand -hex 24)"
  SIGN_CERT_PEM="$KEYCHAIN_DIR/development-cert.pem"
  P12="$KEYCHAIN_DIR/development-identity.p12"
  /usr/bin/openssl x509 -inform DER -in "$SIGN_CERT" -out "$SIGN_CERT_PEM"
  /usr/bin/openssl pkcs12 -export -inkey "$SIGN_KEY" -in "$SIGN_CERT_PEM" -out "$P12" -passout "pass:$P12_PASSWORD" -name "Virtual Cables Development"
  /usr/bin/security create-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN" >/dev/null
  /usr/bin/security set-keychain-settings -lut 3600 "$KEYCHAIN"
  /usr/bin/security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
  /usr/bin/security import "$P12" -k "$KEYCHAIN" -P "$P12_PASSWORD" -T /usr/bin/codesign -T /usr/bin/security >/dev/null
  /usr/bin/security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KEYCHAIN_PASSWORD" "$KEYCHAIN" >/dev/null
  KEYCHAIN_LIST_BACKUP="$KEYCHAIN_DIR/keychains.list"
  /usr/bin/security list-keychains -d user > "$KEYCHAIN_LIST_BACKUP"
  SEARCH_KEYCHAINS=("$KEYCHAIN")
  while IFS= read -r line; do
    value="$(printf '%s\n' "$line" | /usr/bin/sed -e 's/^[[:space:]]*//' -e 's/^"//' -e 's/"$//')"
    [[ -n "$value" && "$value" != "$KEYCHAIN" ]] && SEARCH_KEYCHAINS+=("$value")
  done < "$KEYCHAIN_LIST_BACKUP"
  /usr/bin/security list-keychains -d user -s "${SEARCH_KEYCHAINS[@]}"
  IDENTITIES="$(/usr/bin/security find-identity -v -p codesigning "$KEYCHAIN" 2>&1 || true)"
  if [[ -z "$IDENTITY" ]]; then IDENTITY="$(find_matching_identity "$IDENTITIES" || true)"; fi
fi
if [[ -z "$IDENTITY" || "$IDENTITIES" != *"$IDENTITY"* ]]; then
  echo "No Apple Development identity included in the provisioning profile is available for signing." >&2
  exit 2
fi

if [[ -f "$VSPC_ROOT/.mac-toolchain/env.sh" ]]; then
  source "$VSPC_ROOT/.mac-toolchain/env.sh"
fi
command -v go >/dev/null || { echo "Install Go 1.25 or newer." >&2; exit 2; }
mkdir -p "$PROJECT_ROOT/build" "$CONTENTS/MacOS" "$CONTENTS/Resources" "$FRAMEWORKS"
rm -rf "$STAGING" "$BUILD_DIR"
mkdir -p "$CONTENTS/MacOS" "$CONTENTS/Resources" "$FRAMEWORKS" "$BUILD_DIR/x86_64" "$BUILD_DIR/arm64"
cp "$SCRIPT_DIR/Info.plist" "$CONTENTS/Info.plist"
cp "$PROFILE" "$CONTENTS/embedded.provisionprofile"
cp "$SCRIPT_DIR/VirtualCablesManual.md" "$CONTENTS/Resources/VirtualCablesManual.md"
cp "$SCRIPT_DIR/Virtual-Cables-CLI.py" "$CONTENTS/Resources/Virtual-Cables-CLI.py"
mkdir -p "$CONTENTS/Resources/ThirdPartyLicenses"
cp "$VSPC_ROOT/LICENSE" "$CONTENTS/Resources/ThirdPartyLicenses/License.txt"
cp "$VSPC_ROOT/THIRD-PARTY-NOTICES.md" "$CONTENTS/Resources/ThirdPartyNotices.md"
cp "$VSPC_ROOT/licenses/"*.txt "$CONTENTS/Resources/ThirdPartyLicenses/"
"$VSPC_ROOT/tools/Build-Mac-Icon.sh" "$VSPC_ROOT/assets/VirtualCables.png" "$CONTENTS/Resources/AppIcon.icns"

for arch in amd64 arm64; do
  if [[ "$arch" == "amd64" ]]; then target=x86_64; else target=arm64; fi
  (
    cd "$VSPC_ROOT"
    CGO_ENABLED=1 GOOS=darwin GOARCH="$arch" MACOSX_DEPLOYMENT_TARGET="$MIN_VERSION" \
      CGO_CFLAGS="-arch $target -isysroot $SDK -mmacosx-version-min=$MIN_VERSION" \
      CGO_LDFLAGS="-arch $target -isysroot $SDK -mmacosx-version-min=$MIN_VERSION" \
      go build -buildmode=c-shared -o "$BUILD_DIR/$target/libVirtualCablesEngine.dylib" ./cmd/bluetooth-host
  )
  swiftc -target "$target-apple-macos$MIN_VERSION" -sdk "$SDK" -parse-as-library -O \
    -module-cache-path "$BUILD_DIR/swift-module-cache-$target" \
    -framework SwiftUI -framework AppKit \
    -L "$BUILD_DIR/$target" -lVirtualCablesEngine \
    -Xlinker -rpath -Xlinker @executable_path/../Frameworks \
    "$SCRIPT_DIR/VirtualCablesApp.swift" -o "$BUILD_DIR/$target/VirtualCables"
done

"$SCRIPT_DIR/Build-Bluetooth-Cable-Helpers.sh" "$CONTENTS/Helpers" "$BUILD_DIR/bluetooth"

/usr/bin/lipo -create "$BUILD_DIR/x86_64/libVirtualCablesEngine.dylib" "$BUILD_DIR/arm64/libVirtualCablesEngine.dylib" -output "$ENGINE"
/usr/bin/lipo -create "$BUILD_DIR/x86_64/VirtualCables" "$BUILD_DIR/arm64/VirtualCables" -output "$APP_EXECUTABLE"
rm -f "$FRAMEWORKS/libVirtualCablesEngine.h"
install_name_tool -id @rpath/libVirtualCablesEngine.dylib "$ENGINE"
install_name_tool -change libVirtualCablesEngine.dylib @rpath/libVirtualCablesEngine.dylib "$APP_EXECUTABLE"

sign_with_identity() {
  if [[ -n "$KEYCHAIN" ]]; then
    /usr/bin/codesign --options runtime --generate-entitlement-der --strip-disallowed-xattrs --keychain "$KEYCHAIN" "$@"
  else
    /usr/bin/codesign --options runtime --generate-entitlement-der --strip-disallowed-xattrs "$@"
  fi
}
for helper in BluetoothCableServer BluetoothCableConnect BluetoothCableProbe IntelBluetoothCapture; do
  HELPER_SIGNING_ENTITLEMENTS="$HELPER_ENTITLEMENTS"
  [[ "$helper" != "IntelBluetoothCapture" ]] || HELPER_SIGNING_ENTITLEMENTS="$CAPTURE_ENTITLEMENTS"
  sign_with_identity --force --sign "$IDENTITY" --identifier "com.tarekwasfy.virtualaudiocables.bluetooth.$helper" --entitlements "$HELPER_SIGNING_ENTITLEMENTS" --timestamp "$CONTENTS/Helpers/$helper"
done
sign_with_identity --force --sign "$IDENTITY" --identifier com.tarekwasfy.virtualaudiocables.bluetooth.engine --timestamp "$ENGINE"
sign_with_identity --force --sign "$IDENTITY" --identifier com.tarekwasfy.virtualaudiocables.bluetooth --entitlements "$ENTITLEMENTS" --timestamp "$STAGING"
/usr/bin/codesign --verify --deep --strict --all-architectures --verbose=2 "$STAGING"
SIGNING_DETAILS="$(/usr/bin/codesign --display --verbose=4 "$STAGING" 2>&1 || true)"
if [[ "$SIGNING_DETAILS" != *"TeamIdentifier=9NND3237CS"* ]]; then
  echo "The signed app does not match Team 9NND3237CS." >&2
  exit 1
fi
SIGNED_ENTITLEMENTS="$(/usr/bin/codesign --display --entitlements - "$STAGING" 2>/dev/null)"
for entitlement in \
  com.apple.application-identifier \
  com.apple.developer.team-identifier \
  com.apple.security.device.audio-input \
  com.apple.security.device.bluetooth \
  com.apple.developer.usb.host-controller-interface; do
  if [[ "$SIGNED_ENTITLEMENTS" != *"$entitlement"* ]]; then
    echo "The signed app is missing expected entitlement '$entitlement'." >&2
    exit 1
  fi
done
if [[ "${VIRTUAL_CABLES_DEVELOPER_UNSANDBOXED:-0}" != 1 && "$SIGNED_ENTITLEMENTS" != *"com.apple.security.app-sandbox"* ]]; then
  echo 'The distribution app is missing App Sandbox.' >&2
  exit 1
fi

if [[ -e "$OUTPUT" ]]; then mv "$OUTPUT" "$BACKUP"; fi
if ! mv "$STAGING" "$OUTPUT"; then
  [[ ! -e "$BACKUP" || -e "$OUTPUT" ]] || mv "$BACKUP" "$OUTPUT"
  echo "Could not install the verified app." >&2
  exit 1
fi
# Re-sign at the final bundle path, then verify the delivered copy. This
# avoids a signature that validates only in the staging tree on current macOS.
for helper in BluetoothCableServer BluetoothCableConnect BluetoothCableProbe IntelBluetoothCapture; do
  HELPER_SIGNING_ENTITLEMENTS="$HELPER_ENTITLEMENTS"
  [[ "$helper" != "IntelBluetoothCapture" ]] || HELPER_SIGNING_ENTITLEMENTS="$CAPTURE_ENTITLEMENTS"
  sign_with_identity --force --sign "$IDENTITY" --identifier "com.tarekwasfy.virtualaudiocables.bluetooth.$helper" --entitlements "$HELPER_SIGNING_ENTITLEMENTS" --timestamp "$OUTPUT/Contents/Helpers/$helper"
done
if ! sign_with_identity --force --sign "$IDENTITY" --identifier com.tarekwasfy.virtualaudiocables.bluetooth.engine --timestamp "$OUTPUT/Contents/Frameworks/libVirtualCablesEngine.dylib" || \
   ! sign_with_identity --force --sign "$IDENTITY" --identifier com.tarekwasfy.virtualaudiocables.bluetooth --entitlements "$ENTITLEMENTS" --timestamp "$OUTPUT" || \
   ! /usr/bin/codesign --verify --deep --strict --all-architectures --verbose=2 "$OUTPUT"; then
  rm -rf "$OUTPUT"
  if [[ -d "$BACKUP" ]]; then mv "$BACKUP" "$OUTPUT"; fi
  echo "Final-path signature verification failed; restored the previous app." >&2
  exit 1
fi
trap - EXIT
cleanup
if ! /usr/bin/codesign --verify --deep --strict --all-architectures --verbose=2 "$OUTPUT"; then
  rm -rf "$OUTPUT"
  if [[ -d "$BACKUP" ]]; then mv "$BACKUP" "$OUTPUT"; fi
  echo "Post-cleanup signature verification failed; restored the previous app." >&2
  exit 1
fi
rm -rf "$BACKUP" "$BUILD_DIR"
printf 'Built and signed universal app: %s\n' "$OUTPUT"
printf 'Bundle ID: com.tarekwasfy.virtualaudiocables.bluetooth\n'
