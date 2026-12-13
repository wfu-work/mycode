#!/usr/bin/env bash
set -euo pipefail

# Build and package the MyCode Android companion APK for GitHub Releases.
# Usage: ./scripts/package-android.sh <tag> [out_dir]
# Example: ./scripts/package-android.sh android-v0.2.0 dist

TAG="${1:-dev}"
OUT_DIR="${2:-dist}"

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ANDROID_DIR="${ROOT_DIR}/mobile/android"
OUT_ABS="${OUT_DIR}"
if [[ "${OUT_ABS}" != /* ]]; then
  OUT_ABS="${ROOT_DIR}/${OUT_ABS}"
fi
mkdir -p "${OUT_ABS}"

# Derive Android versionName (strip leading "android-v", "mobile-v", or "v") and
# strictly monotonic integer versionCode from SemVer MAJOR.MINOR.PATCH[-channel.N].
# Encoding channel order (alpha < beta < rc < final) into the low 3 digits guarantees
# smooth in-place upgrades from prereleases to final releases and satisfies Google Play.
CLEAN_TAG="${TAG#android-}"
CLEAN_TAG="${CLEAN_TAG#mobile-}"
VERSION_NAME="${CLEAN_TAG#v}"
CORE_VER="${VERSION_NAME%%-*}"
VERSION_CODE=1
if [[ -n "${ANDROID_VERSION_CODE:-}" ]]; then
  if [[ ! "${ANDROID_VERSION_CODE}" =~ ^[1-9][0-9]*$ ]]; then
    echo "ANDROID_VERSION_CODE must be a positive integer, got: ${ANDROID_VERSION_CODE}" >&2
    exit 1
  fi
  VERSION_CODE="${ANDROID_VERSION_CODE}"
elif [[ "${CORE_VER}" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  MAJOR=$((10#${BASH_REMATCH[1]}))
  MINOR=$((10#${BASH_REMATCH[2]}))
  PATCH=$((10#${BASH_REMATCH[3]}))
  BASE=$((MAJOR * 10000 + MINOR * 100 + PATCH))
  OFFSET=999
  if [[ "${VERSION_NAME}" == *-* ]]; then
    PRERELEASE="${VERSION_NAME#*-}"
    if [[ "${PRERELEASE}" =~ ^(alpha|beta|rc)(\.([0-9]+))?$ ]]; then
      CHAN="${BASH_REMATCH[1]}"
      NUM="${BASH_REMATCH[3]:-0}"
      NUM=$((10#${NUM}))
      case "${CHAN}" in
        alpha) (( NUM > 299 )) && NUM=299; OFFSET=$((100 + NUM)) ;;
        beta)  (( NUM > 299 )) && NUM=299; OFFSET=$((400 + NUM)) ;;
        rc)    (( NUM > 298 )) && NUM=298; OFFSET=$((700 + NUM)) ;;
      esac
    else
      OFFSET=1
    fi
  fi
  VERSION_CODE=$((BASE * 1000 + OFFSET))
  if (( VERSION_CODE < 1 )); then
    VERSION_CODE=1
  fi
fi

KEYSTORE_TMP=""
cleanup() {
  if [[ -n "${KEYSTORE_TMP}" && -f "${KEYSTORE_TMP}" ]]; then
    rm -f "${KEYSTORE_TMP}"
  fi
}
trap cleanup EXIT

if [[ -n "${ANDROID_KEYSTORE_BASE64:-}" ]]; then
  KEYSTORE_TMP="$(mktemp "${TMPDIR:-/tmp}/mycode-release-keystore.XXXXXX.jks")"
  printf '%s' "${ANDROID_KEYSTORE_BASE64}" | base64 --decode > "${KEYSTORE_TMP}"
  export ANDROID_KEYSTORE_PATH="${KEYSTORE_TMP}"
  echo "Using configured Android release keystore for signing."
else
  unset ANDROID_KEYSTORE_PATH || true
  echo "No ANDROID_KEYSTORE_BASE64 set; falling back to debug signing so APK remains directly installable."
fi

echo "Building MyCode Android ${TAG} (versionName=${VERSION_NAME}, versionCode=${VERSION_CODE})..."
(
  cd "${ANDROID_DIR}"
  chmod +x ./gradlew
  ./gradlew testDebugUnitTest assembleRelease \
    -PmycodeVersionName="${VERSION_NAME}" \
    -PmycodeVersionCode="${VERSION_CODE}" \
    --no-configuration-cache
)

APK_SRC="${ANDROID_DIR}/app/build/outputs/apk/release/app-release.apk"
if [[ ! -f "${APK_SRC}" ]]; then
  echo "Expected release APK not found at ${APK_SRC}" >&2
  exit 1
fi

APK_DST="${OUT_ABS}/MyCode-${TAG}-android.apk"
cp "${APK_SRC}" "${APK_DST}"
ls -lh "${APK_DST}"
