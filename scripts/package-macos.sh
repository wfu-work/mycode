#!/usr/bin/env bash
set -euo pipefail

# Packages MyCode as a native macOS MyCode.app bundle, compressed .dmg installer,
# and .zip archive using built-in macOS tools (sips, iconutil, codesign,
# hdiutil, ditto, and optionally xcrun notarytool + stapler).
# Reuse the Makefile cache or download the library. Verify the pin either way.
#
# Usage:
#   ./scripts/package-macos.sh [version] [arch] [out_dir]
#
# Optional signing & notarization environment variables:
#   APPLE_SIGNING_IDENTITY  Developer ID Application identity (defaults to "-" ad-hoc)
#   APPLE_ID                Apple ID email (Mode A: app-specific password)
#   APPLE_TEAM_ID           10-char Apple Developer Team ID (Mode A)
#   APPLE_APP_PASSWORD      App-specific password (Mode A)
#   APPLE_API_KEY_P8        App Store Connect .p8 key as a file path, PEM, or Base64 (Mode B)
#   APPLE_API_KEY_ID        App Store Connect API Key ID (Mode B)
#   APPLE_API_ISSUER_ID     App Store Connect Issuer UUID (Mode B)

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION="${1:-dev}"
RAW_ARCH="${2:-$(uname -m)}"
OUT_DIR="${3:-${ROOT_DIR}/dist}"

case "${RAW_ARCH}" in
  arm64|aarch64) ARCH="arm64"; SWIFT_TARGET="arm64-apple-macos13.0" ;;
  amd64|x86_64)  ARCH="amd64"; SWIFT_TARGET="x86_64-apple-macos13.0" ;;
  *)
    echo "Unsupported macOS arch: ${RAW_ARCH}" >&2
    exit 1
    ;;
esac

# CFBundleShortVersionString must be numeric (strip leading "v" and pre-release suffix).
PLIST_VERSION="${VERSION#v}"
PLIST_VERSION="${PLIST_VERSION%%-*}"
if [[ ! "${PLIST_VERSION}" =~ ^[0-9]+(\.[0-9]+){1,2}$ ]]; then
  PLIST_VERSION="0.0.0"
fi

WORK_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "${WORK_DIR}"
}
trap cleanup EXIT

APP_NAME="MyCode"
APP_DIR="${WORK_DIR}/${APP_NAME}.app"
RESOURCES_DIR="${APP_DIR}/Contents/Resources"
TERMINAL_DYLIB="${RESOURCES_DIR}/libghostty-vt.dylib"
SPEECH_HELPER="${APP_DIR}/Contents/MacOS/mycode-speech-helper"
ENTITLEMENTS="${ROOT_DIR}/scripts/entitlements.plist"
mkdir -p "${APP_DIR}/Contents/MacOS" "${RESOURCES_DIR}" "${OUT_DIR}"
cp "${ROOT_DIR}/LICENSE" "${RESOURCES_DIR}/LICENSE"

bundle_terminal_library() {
  local plugin_dir manifest count i entry url sha256
  plugin_dir="$(cd "${ROOT_DIR}" && CGO_ENABLED=0 go list -f '{{.Dir}}' github.com/egoist/mygo/plugins/terminal)"
  manifest="${plugin_dir}/mygo-plugin.json"
  count="$(plutil -extract libraries raw -expect array -o - "${manifest}")"
  for ((i = 0; i < count; i++)); do
    if [[ "$(plutil -extract "libraries.${i}.name" raw -expect string -o - "${manifest}")" == "libghostty-vt" ]]; then
      entry="libraries.${i}.files.darwin-${ARCH}"
      url="$(plutil -extract "${entry}.url" raw -expect string -o - "${manifest}")"
      sha256="$(plutil -extract "${entry}.sha256" raw -expect string -o - "${manifest}")"
      if [[ ! "${sha256}" =~ ^[a-f0-9]{64}$ ]]; then
        echo "Invalid libghostty-vt SHA-256 for darwin/${ARCH}" >&2
        return 1
      fi
      local cached="${ROOT_DIR}/.cache/libghostty-vt-darwin-${ARCH}.dylib"
      if [[ -f "$cached" ]] && printf '%s  %s\n' "$sha256" "$cached" | shasum -a 256 -c - >/dev/null; then
        cp "$cached" "$TERMINAL_DYLIB"
      else
        echo "==> Downloading libghostty-vt for darwin/${ARCH}"
        curl --fail --silent --show-error --location --max-time 120 --output "${TERMINAL_DYLIB}" "${url}"
      fi
      printf '%s  %s\n' "${sha256}" "${TERMINAL_DYLIB}" | shasum -a 256 -c -
      cp "${ROOT_DIR}/assets/licenses/ghostty.txt" "${RESOURCES_DIR}/LICENSE.libghostty-vt"
      return
    fi
  done
  echo "Missing libghostty-vt in ${manifest}" >&2
  return 1
}

# MyGo resolves the terminal library from Resources in a packaged app.
bundle_terminal_library

echo "==> Packaging bundled MyCode plugins (darwin/${ARCH})"
(
  cd "${ROOT_DIR}"
  ./scripts/package-plugins.sh \
    --out "${RESOURCES_DIR}/catalog" \
    --goos darwin \
    --goarch "${ARCH}" \
    --prune
)

echo "==> Building ${APP_NAME} ${VERSION} (darwin/${ARCH})"
(
  cd "${ROOT_DIR}"
  CGO_ENABLED=0 GOOS=darwin GOARCH="${ARCH}" \
    go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o "${APP_DIR}/Contents/MacOS/${APP_NAME}" .
)
chmod +x "${APP_DIR}/Contents/MacOS/${APP_NAME}"

if [[ -f "${ROOT_DIR}/tools/speech-helper/main.swift" ]]; then
  if ! command -v swiftc >/dev/null 2>&1; then
    echo "swiftc is required to build mycode-speech-helper" >&2
    exit 1
  fi
  echo "==> Building mycode-speech-helper (darwin/${ARCH}, target=${SWIFT_TARGET})"
  swiftc -O -target "${SWIFT_TARGET}" -framework AVFoundation -framework Speech \
    "${ROOT_DIR}/tools/speech-helper/main.swift" \
    -o "${SPEECH_HELPER}"
  chmod +x "${SPEECH_HELPER}"
fi

# Generate AppIcon.icns from assets/icon.png when present.
ICON_SRC="${ROOT_DIR}/assets/icon.png"
if [[ -f "${ICON_SRC}" ]]; then
  ICONSET_DIR="${WORK_DIR}/AppIcon.iconset"
  mkdir -p "${ICONSET_DIR}"
  sips -z 16 16     "${ICON_SRC}" --out "${ICONSET_DIR}/icon_16x16.png"      >/dev/null
  sips -z 32 32     "${ICON_SRC}" --out "${ICONSET_DIR}/icon_16x16@2x.png"   >/dev/null
  sips -z 32 32     "${ICON_SRC}" --out "${ICONSET_DIR}/icon_32x32.png"      >/dev/null
  sips -z 64 64     "${ICON_SRC}" --out "${ICONSET_DIR}/icon_32x32@2x.png"   >/dev/null
  sips -z 128 128   "${ICON_SRC}" --out "${ICONSET_DIR}/icon_128x128.png"    >/dev/null
  sips -z 256 256   "${ICON_SRC}" --out "${ICONSET_DIR}/icon_128x128@2x.png" >/dev/null
  sips -z 256 256   "${ICON_SRC}" --out "${ICONSET_DIR}/icon_256x256.png"    >/dev/null
  sips -z 512 512   "${ICON_SRC}" --out "${ICONSET_DIR}/icon_256x256@2x.png" >/dev/null
  sips -z 512 512   "${ICON_SRC}" --out "${ICONSET_DIR}/icon_512x512.png"    >/dev/null
  iconutil -c icns "${ICONSET_DIR}" -o "${APP_DIR}/Contents/Resources/AppIcon.icns"
fi

cat > "${APP_DIR}/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleDisplayName</key>
  <string>MyCode</string>
  <key>CFBundleExecutable</key>
  <string>MyCode</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>com.xiaoxi.mycode</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>MyCode</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${PLIST_VERSION}</string>
  <key>CFBundleVersion</key>
  <string>${PLIST_VERSION}</string>
  <key>LSMinimumSystemVersion</key>
  <string>13.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSMicrophoneUsageDescription</key>
  <string>MyCode uses the microphone for real-time voice input in the chat composer.</string>
  <key>NSSpeechRecognitionUsageDescription</key>
  <string>MyCode uses Apple Speech Recognition to transcribe your voice into prompt text.</string>
  <key>NSSupportsAutomaticGraphicsSwitching</key>
  <true/>
</dict>
</plist>
EOF

SIGN_IDENTITY="${APPLE_SIGNING_IDENTITY:--}"
IS_DEVELOPER_ID=false
if [[ -n "${SIGN_IDENTITY}" && "${SIGN_IDENTITY}" != "-" ]]; then
  IS_DEVELOPER_ID=true
fi

# Resolve optional Apple notarization credentials (supports API key or Apple ID).
NOTARY_ARGS=()
if [[ "${IS_DEVELOPER_ID}" == "true" ]]; then
  if [[ -n "${APPLE_API_KEY_P8:-}" && -n "${APPLE_API_KEY_ID:-}" && -n "${APPLE_API_ISSUER_ID:-}" ]]; then
    API_KEY_FILE="${WORK_DIR}/AuthKey.p8"
    if [[ -f "${APPLE_API_KEY_P8}" ]]; then
      cp "${APPLE_API_KEY_P8}" "${API_KEY_FILE}"
    elif [[ "${APPLE_API_KEY_P8}" == *"BEGIN PRIVATE KEY"* ]]; then
      # The same secret serves iOS, which also accepts inline PEM.
      printf '%s\n' "${APPLE_API_KEY_P8}" > "${API_KEY_FILE}"
    else
      printf '%s' "${APPLE_API_KEY_P8}" | base64 --decode > "${API_KEY_FILE}"
    fi
    chmod 600 "${API_KEY_FILE}"
    NOTARY_ARGS=(--key "${API_KEY_FILE}" --key-id "${APPLE_API_KEY_ID}" --issuer "${APPLE_API_ISSUER_ID}")
  elif [[ -n "${APPLE_ID:-}" && -n "${APPLE_TEAM_ID:-}" && -n "${APPLE_APP_PASSWORD:-}" ]]; then
    NOTARY_ARGS=(--apple-id "${APPLE_ID}" --team-id "${APPLE_TEAM_ID}" --password "${APPLE_APP_PASSWORD}")
  fi
fi

notarize_file() {
  local target="$1"
  echo "==> Submitting $(basename "${target}") for Apple notarization"
  xcrun notarytool submit "${target}" "${NOTARY_ARGS[@]}" --wait
}

if [[ "${IS_DEVELOPER_ID}" == "true" ]]; then
  echo "==> Signing ${APP_NAME}.app with Developer ID (Hardened Runtime)"
  # codesign --deep leaves code under Resources unsigned.
  codesign --force --options runtime --timestamp --sign "${SIGN_IDENTITY}" "${TERMINAL_DYLIB}"
  if [[ -f "${SPEECH_HELPER}" ]]; then
    codesign --force --options runtime --timestamp \
      --entitlements "${ENTITLEMENTS}" \
      --sign "${SIGN_IDENTITY}" \
      "${SPEECH_HELPER}"
  fi
  codesign --force --deep --options runtime --timestamp \
    --entitlements "${ENTITLEMENTS}" \
    --sign "${SIGN_IDENTITY}" \
    "${APP_DIR}"
else
  echo "==> Ad-hoc signing ${APP_NAME}.app (no APPLE_SIGNING_IDENTITY configured)"
  codesign --force --sign - "${TERMINAL_DYLIB}"
  if [[ -f "${SPEECH_HELPER}" ]]; then
    codesign --force --sign - "${SPEECH_HELPER}"
  fi
  codesign --force --deep --sign - "${APP_DIR}"
fi
codesign --verify --strict "${TERMINAL_DYLIB}"
if [[ -f "${SPEECH_HELPER}" ]]; then
  codesign --verify --strict "${SPEECH_HELPER}"
fi
codesign --verify --deep --strict "${APP_DIR}"

ZIP_PATH="${OUT_DIR}/${APP_NAME}-${VERSION}-macos-${ARCH}.zip"
DMG_PATH="${OUT_DIR}/${APP_NAME}-${VERSION}-macos-${ARCH}.dmg"
rm -f "${ZIP_PATH}" "${DMG_PATH}"

echo "==> Creating ${ZIP_PATH}"
ditto -c -k --sequesterRsrc --keepParent "${APP_DIR}" "${ZIP_PATH}"

if [[ "${#NOTARY_ARGS[@]}" -gt 0 ]]; then
  notarize_file "${ZIP_PATH}"
  echo "==> Stapling notarization ticket to ${APP_NAME}.app"
  xcrun stapler staple "${APP_DIR}"
  xcrun stapler validate "${APP_DIR}"
  # Re-archive the stapled .app so .zip downloads also pass Gatekeeper offline.
  rm -f "${ZIP_PATH}"
  ditto -c -k --sequesterRsrc --keepParent "${APP_DIR}" "${ZIP_PATH}"
fi

echo "==> Creating ${DMG_PATH}"
DMG_STAGE="${WORK_DIR}/dmg-stage"
mkdir -p "${DMG_STAGE}"
cp -R "${APP_DIR}" "${DMG_STAGE}/${APP_NAME}.app"
ln -s /Applications "${DMG_STAGE}/Applications"
hdiutil create \
  -volname "${APP_NAME}" \
  -srcfolder "${DMG_STAGE}" \
  -ov \
  -format UDZO \
  "${DMG_PATH}" >/dev/null

if [[ "${IS_DEVELOPER_ID}" == "true" ]]; then
  echo "==> Signing $(basename "${DMG_PATH}") with Developer ID"
  codesign --force --timestamp --sign "${SIGN_IDENTITY}" "${DMG_PATH}"
  if [[ "${#NOTARY_ARGS[@]}" -gt 0 ]]; then
    notarize_file "${DMG_PATH}"
    echo "==> Stapling notarization ticket to $(basename "${DMG_PATH}")"
    xcrun stapler staple "${DMG_PATH}"
    xcrun stapler validate "${DMG_PATH}"
  fi
fi

echo "==> Packaged:"
ls -lh "${ZIP_PATH}" "${DMG_PATH}"
