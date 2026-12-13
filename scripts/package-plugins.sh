#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

OUT_DIR="${OUT_DIR:-dist/plugins}"
TARGET_GOOS="${GOOS:-$(go env GOOS)}"
TARGET_GOARCH="${GOARCH:-$(go env GOARCH)}"
BASE_URL="${BASE_URL:-}"
SIGN_KEY_HEX="${MYCODE_PLUGIN_SIGNING_KEY_HEX:-}"
EXTRA_ARGS=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT_DIR="$2"; shift 2 ;;
    --goos) TARGET_GOOS="$2"; shift 2 ;;
    --goarch) TARGET_GOARCH="$2"; shift 2 ;;
    --base-url) BASE_URL="$2"; shift 2 ;;
    --ephemeral-key) EXTRA_ARGS+=("-ephemeral-key"); shift ;;
    --only) EXTRA_ARGS+=("-only" "$2"); shift 2 ;;
    *) EXTRA_ARGS+=("$1"); shift ;;
  esac
done

ARGS=(
  -plugins-dir plugins
  -out "$OUT_DIR"
  -goos "$TARGET_GOOS"
  -goarch "$TARGET_GOARCH"
  -verify
)
if [[ -n "$BASE_URL" ]]; then
  ARGS+=(-base-url "$BASE_URL")
fi
if [[ -n "$SIGN_KEY_HEX" ]]; then
  ARGS+=(-sign-key-hex "$SIGN_KEY_HEX")
fi
if [[ ${#EXTRA_ARGS[@]} -gt 0 ]]; then
  ARGS+=("${EXTRA_ARGS[@]}")
fi

CGO_ENABLED=0 go run ./tools/pluginpack "${ARGS[@]}"
