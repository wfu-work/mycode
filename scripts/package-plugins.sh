#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

OUT_DIR="${OUT_DIR:-dist/plugins}"
TARGET_GOOS="${GOOS:-$(go env GOOS)}"
TARGET_GOARCH="${GOARCH:-$(go env GOARCH)}"
BASE_URL="${BASE_URL:-}"
SIGN_KEY_HEX="${MYCODE_PLUGIN_SIGNING_KEY_HEX:-}"
SIGN_KEY_FILE="${MYCODE_PLUGIN_SIGNING_KEY_FILE:-}"
DEFAULT_LOCAL_KEY="${HOME}/.config/mycode-signing/mycode-client-ed25519.key"
ALLOW_UNSIGNED=0
USE_EPHEMERAL=0
PRUNE=0
MERGE_CATALOG=0
EXTRA_ARGS=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT_DIR="$2"; shift 2 ;;
    --goos) TARGET_GOOS="$2"; shift 2 ;;
    --goarch) TARGET_GOARCH="$2"; shift 2 ;;
    --base-url) BASE_URL="$2"; shift 2 ;;
    --sign-key-file) SIGN_KEY_FILE="$2"; shift 2 ;;
    --ephemeral-key) USE_EPHEMERAL=1; EXTRA_ARGS+=("-ephemeral-key"); shift ;;
    --unsigned) ALLOW_UNSIGNED=1; shift ;;
    --prune) PRUNE=1; shift ;;
    --merge-catalog) MERGE_CATALOG=1; shift ;;
    --runtime) EXTRA_ARGS+=("-runtime" "$2"); shift 2 ;;
    --only) EXTRA_ARGS+=("-only" "$2"); shift 2 ;;
    *) EXTRA_ARGS+=("$1"); shift ;;
  esac
done

# Auto-pick the operator's local official signing key when present (outside git).
if [[ "$ALLOW_UNSIGNED" -eq 0 && "$USE_EPHEMERAL" -eq 0 && -z "$SIGN_KEY_HEX" && -z "$SIGN_KEY_FILE" && -f "$DEFAULT_LOCAL_KEY" ]]; then
  SIGN_KEY_FILE="$DEFAULT_LOCAL_KEY"
fi

ARGS=(
  -plugins-dir plugins
  -out "$OUT_DIR"
  -goos "$TARGET_GOOS"
  -goarch "$TARGET_GOARCH"
  -verify
)
if [[ "$PRUNE" -eq 1 ]]; then
  ARGS+=(-prune)
fi
if [[ "$MERGE_CATALOG" -eq 1 ]]; then
  ARGS+=(-merge-catalog)
fi
if [[ -n "$BASE_URL" ]]; then
  ARGS+=(-base-url "$BASE_URL")
fi
if [[ -n "$SIGN_KEY_HEX" ]]; then
  ARGS+=(-sign-key-hex "$SIGN_KEY_HEX")
elif [[ -n "$SIGN_KEY_FILE" ]]; then
  ARGS+=(-sign-key-file "$SIGN_KEY_FILE")
fi
if [[ ${#EXTRA_ARGS[@]} -gt 0 ]]; then
  ARGS+=("${EXTRA_ARGS[@]}")
fi

CGO_ENABLED=0 go run ./tools/pluginpack "${ARGS[@]}"
