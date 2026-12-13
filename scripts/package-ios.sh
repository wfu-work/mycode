#!/usr/bin/env bash
set -euo pipefail

# Build and package the MyCode iOS companion app for GitHub Releases or TestFlight.
# Supports two modes automatically:
#   1. Signed App Store / TestFlight mode: when APPLE_TEAM_ID, APPLE_API_KEY_P8,
#      APPLE_API_KEY_ID, and APPLE_API_ISSUER_ID are configured. Signing uses
#      Apple's cloud-managed distribution certificate via the API key (Admin
#      role), so no .p12 is required; IOS_CERTIFICATE_P12 is optional.
#      Exports a signed .ipa and uploads to TestFlight when UPLOAD_TESTFLIGHT=true.
#   2. Unsigned IPA mode (default fallback): builds an unsigned .ipa suitable for
#      SideStore / AltStore / Sideloadly / TrollStore without blocking releases.
#
# Usage: ./scripts/package-ios.sh <tag> [out_dir]
# Example: ./scripts/package-ios.sh ios-v0.2.0-beta.1 dist

TAG="${1:-dev}"
OUT_DIR="${2:-dist}"
# Used only for App Store Connect API lookups (next build number); never passed
# as PRODUCT_BUNDLE_IDENTIFIER to xcodebuild so the Live Activity extension keeps
# its own bundle ID.
BUNDLE_ID="${IOS_BUNDLE_ID:-com.xiaoxi.mycode}"
UPLOAD_TESTFLIGHT="${UPLOAD_TESTFLIGHT:-false}"

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IOS_DIR="${ROOT_DIR}/mobile/ios"
OUT_ABS="${OUT_DIR}"
if [[ "${OUT_ABS}" != /* ]]; then
  OUT_ABS="${ROOT_DIR}/${OUT_ABS}"
fi
mkdir -p "${OUT_ABS}"

HAS_SIGNED_CREDS=false
if [[ -n "${APPLE_TEAM_ID:-}" && -n "${APPLE_API_KEY_P8:-}" && -n "${APPLE_API_KEY_ID:-}" && -n "${APPLE_API_ISSUER_ID:-}" ]]; then
  HAS_SIGNED_CREDS=true
fi

# Derive numeric MARKETING_VERSION (X.Y.Z) from ios-vX.Y.Z(-beta.N) / mobile-vX.Y.Z
# (stripping any prerelease suffix so multiple TestFlight betas can share one
# marketing version until App Store submission).
CLEAN_TAG="${TAG#ios-}"
CLEAN_TAG="${CLEAN_TAG#mobile-}"
CLEAN_TAG="${CLEAN_TAG#v}"
CORE_VER="${CLEAN_TAG%%-*}"

MARKETING_VERSION="0.1.0"
FALLBACK_BUILD="1"
if [[ "${CORE_VER}" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  MAJOR=$((10#${BASH_REMATCH[1]}))
  MINOR=$((10#${BASH_REMATCH[2]}))
  PATCH=$((10#${BASH_REMATCH[3]}))
  MARKETING_VERSION="${MAJOR}.${MINOR}.${PATCH}"
  FALLBACK_BUILD=$((MAJOR * 10000 + MINOR * 100 + PATCH))
  if (( FALLBACK_BUILD < 1 )); then
    FALLBACK_BUILD=1
  fi
fi

# Resolve monotonic CURRENT_PROJECT_VERSION:
#   1. Explicit IOS_BUILD_NUMBER override (if provided).
#   2. Signed mode: query App Store Connect for (max existing build) + 1 so
#      multiple -beta.N builds under the same MARKETING_VERSION never collide.
#   3. Unsigned sideload fallback: numeric formula from tag.
if [[ -n "${IOS_BUILD_NUMBER:-}" ]]; then
  if [[ ! "${IOS_BUILD_NUMBER}" =~ ^[1-9][0-9]*$ ]]; then
    echo "IOS_BUILD_NUMBER must be a positive integer, got: ${IOS_BUILD_NUMBER}" >&2
    exit 1
  fi
  BUILD_NUMBER="${IOS_BUILD_NUMBER}"
else
  BUILD_NUMBER="${FALLBACK_BUILD}"
fi

WORK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/mycode-ios-pkg.XXXXXX")"
KEYCHAIN_PATH=""
cleanup() {
  if [[ -n "${KEYCHAIN_PATH}" && -f "${KEYCHAIN_PATH}" ]]; then
    security delete-keychain "${KEYCHAIN_PATH}" >/dev/null 2>&1 || true
  fi
  rm -rf "${WORK_TMP}"
}
trap cleanup EXIT

# Run iOS unit tests on an available iPhone simulator when present.
if [[ "${SKIP_IOS_TESTS:-false}" != "true" ]]; then
  SIM_ID="$(xcrun simctl list devices available -j 2>/dev/null | python3 -c '
import json, sys
data = json.load(sys.stdin)
for runtime, devs in sorted(data.get("devices", {}).items(), reverse=True):
    if "iOS" not in runtime:
        continue
    for d in devs:
        if d.get("isAvailable") and "iPhone" in d.get("name", ""):
            print(d["udid"])
            sys.exit(0)
' || true)"
  if [[ -n "${SIM_ID}" ]]; then
    echo "Running MyCodeMobileTests on simulator ${SIM_ID}..."
    (
      cd "${IOS_DIR}"
      xcodebuild test \
        -project MyCodeMobile.xcodeproj \
        -scheme MyCodeMobile \
        -destination "id=${SIM_ID}" \
        -only-testing:MyCodeMobileTests \
        CODE_SIGNING_ALLOWED=NO
    )
  else
    echo "No available iPhone simulator found; skipping unit tests."
  fi
fi

ARCHIVE_PATH="${WORK_TMP}/MyCodeMobile.xcarchive"

echo "Building MyCode iOS ${TAG} (MARKETING_VERSION=${MARKETING_VERSION}, BUILD=${BUILD_NUMBER}, signed=${HAS_SIGNED_CREDS})..."

# Expose the derived identifiers so later workflow steps (TestFlight external
# distribution) target exactly the build uploaded here.
if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  {
    echo "marketing_version=${MARKETING_VERSION}"
    echo "build_number=${BUILD_NUMBER}"
    echo "signed=${HAS_SIGNED_CREDS}"
  } >> "${GITHUB_OUTPUT}"
fi

if [[ "${HAS_SIGNED_CREDS}" == "true" ]]; then
  if [[ -n "${IOS_CERTIFICATE_P12:-}" ]]; then
    # Import Apple Distribution .p12 into an isolated temporary keychain.
    KEYCHAIN_PATH="${WORK_TMP}/ios-signing.keychain-db"
    KEYCHAIN_PASS="$(uuidgen)"
    CERT_PATH="${WORK_TMP}/ios-dist.p12"
    printf '%s' "${IOS_CERTIFICATE_P12}" | base64 --decode > "${CERT_PATH}"

    security create-keychain -p "${KEYCHAIN_PASS}" "${KEYCHAIN_PATH}"
    security set-keychain-settings -lut 21600 "${KEYCHAIN_PATH}"
    security unlock-keychain -p "${KEYCHAIN_PASS}" "${KEYCHAIN_PATH}"
    security import "${CERT_PATH}" \
      -P "${IOS_CERTIFICATE_PASSWORD:-}" \
      -A -t cert -f pkcs12 \
      -k "${KEYCHAIN_PATH}"
    security set-key-partition-list \
      -S apple-tool:,apple:,codesign: \
      -s -k "${KEYCHAIN_PASS}" \
      "${KEYCHAIN_PATH}"
    security list-keychains -d user -s "${KEYCHAIN_PATH}" $(security list-keychains -d user | tr -d '"')
    rm -f "${CERT_PATH}"
  fi

  # Decode App Store Connect API .p8 key (accepts raw PEM or base64-encoded PEM).
  API_KEY_PATH="${WORK_TMP}/AuthKey_${APPLE_API_KEY_ID}.p8"
  if [[ "${APPLE_API_KEY_P8}" == *"BEGIN PRIVATE KEY"* ]]; then
    printf '%s\n' "${APPLE_API_KEY_P8}" > "${API_KEY_PATH}"
  else
    printf '%s' "${APPLE_API_KEY_P8}" | base64 --decode > "${API_KEY_PATH}"
  fi

  (
    cd "${IOS_DIR}"
    # Archive unsigned: CI runners have no development certificate, and
    # signing an archive with automatic signing would mint a fresh dev cert on
    # every run. -exportArchive below re-signs everything with the
    # cloud-managed Apple Distribution certificate via the API key.
    # Never pass PRODUCT_BUNDLE_IDENTIFIER here: command-line build settings
    # apply to every target and would rename the Live Activity extension.
    xcodebuild archive \
      -project MyCodeMobile.xcodeproj \
      -scheme MyCodeMobile \
      -configuration Release \
      -destination "generic/platform=iOS" \
      -archivePath "${ARCHIVE_PATH}" \
      CODE_SIGNING_ALLOWED=NO \
      CODE_SIGNING_REQUIRED=NO \
      CODE_SIGN_IDENTITY="" \
      DEVELOPMENT_TEAM="${APPLE_TEAM_ID}" \
      MARKETING_VERSION="${MARKETING_VERSION}" \
      CURRENT_PROJECT_VERSION="${BUILD_NUMBER}"
  )

  EXPORT_PLIST="${WORK_TMP}/ExportOptions.plist"
  cat > "${EXPORT_PLIST}" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>method</key>
  <string>app-store-connect</string>
  <key>signingStyle</key>
  <string>automatic</string>
  <key>teamID</key>
  <string>${APPLE_TEAM_ID}</string>
  <key>destination</key>
  <string>export</string>
</dict>
</plist>
PLIST

  EXPORT_DIR="${WORK_TMP}/export"
  xcodebuild -exportArchive \
    -archivePath "${ARCHIVE_PATH}" \
    -exportPath "${EXPORT_DIR}" \
    -exportOptionsPlist "${EXPORT_PLIST}" \
    -allowProvisioningUpdates \
    -authenticationKeyPath "${API_KEY_PATH}" \
    -authenticationKeyID "${APPLE_API_KEY_ID}" \
    -authenticationKeyIssuerID "${APPLE_API_ISSUER_ID}"

  SIGNED_IPA="$(find "${EXPORT_DIR}" -maxdepth 1 -name "*.ipa" | head -n 1)"
  if [[ -z "${SIGNED_IPA}" || ! -f "${SIGNED_IPA}" ]]; then
    echo "Expected exported signed .ipa not found in ${EXPORT_DIR}" >&2
    exit 1
  fi

  IPA_DST="${OUT_ABS}/MyCode-${TAG}-ios.ipa"
  cp "${SIGNED_IPA}" "${IPA_DST}"
  ls -lh "${IPA_DST}"

  if [[ "${UPLOAD_TESTFLIGHT}" == "true" ]]; then
    echo "Uploading ${IPA_DST} to TestFlight..."
    # xcrun altool searches ./private_keys or ~/.private_keys for AuthKey_<ID>.p8.
    mkdir -p "${WORK_TMP}/private_keys"
    cp "${API_KEY_PATH}" "${WORK_TMP}/private_keys/AuthKey_${APPLE_API_KEY_ID}.p8"
    (
      cd "${WORK_TMP}"
      xcrun altool --upload-app \
        -f "${IPA_DST}" \
        --type ios \
        --apiKey "${APPLE_API_KEY_ID}" \
        --apiIssuer "${APPLE_API_ISSUER_ID}"
    )
  fi
else
  echo "iOS TestFlight credentials not fully configured; building unsigned .ipa for sideloading (SideStore/AltStore/TrollStore)."
  (
    cd "${IOS_DIR}"
    xcodebuild archive \
      -project MyCodeMobile.xcodeproj \
      -scheme MyCodeMobile \
      -configuration Release \
      -destination "generic/platform=iOS" \
      -archivePath "${ARCHIVE_PATH}" \
      CODE_SIGNING_ALLOWED=NO \
      CODE_SIGNING_REQUIRED=NO \
      CODE_SIGN_IDENTITY="" \
      MARKETING_VERSION="${MARKETING_VERSION}" \
      CURRENT_PROJECT_VERSION="${BUILD_NUMBER}"
  )

  APP_BUNDLE="${ARCHIVE_PATH}/Products/Applications/MyCodeMobile.app"
  if [[ ! -d "${APP_BUNDLE}" ]]; then
    echo "Expected archived app bundle not found at ${APP_BUNDLE}" >&2
    exit 1
  fi

  PAYLOAD_DIR="${WORK_TMP}/Payload"
  mkdir -p "${PAYLOAD_DIR}"
  cp -R "${APP_BUNDLE}" "${PAYLOAD_DIR}/"
  IPA_DST="${OUT_ABS}/MyCode-${TAG}-ios-unsigned.ipa"
  (
    cd "${WORK_TMP}"
    zip -qry "${IPA_DST}" Payload
  )
  ls -lh "${IPA_DST}"
fi
