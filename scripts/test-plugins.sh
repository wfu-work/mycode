#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

echo "==> Testing sdk/mobilepush"
(cd sdk/mobilepush && CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test -count=1 -v ./...)

echo "==> Testing sdk/plugin-go"
(cd sdk/plugin-go && CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test -count=1 -v ./...)

for mod in plugins/*/go.mod; do
  dir="$(dirname "$mod")"
  echo "==> Testing $dir"
  (cd "$dir" && CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test -count=1 -v ./...)
done

TMP_OUT="$(mktemp -d)"
trap 'rm -rf "$TMP_OUT"' EXIT
echo "==> Packaging & verifying all official plugins into $TMP_OUT"
./scripts/package-plugins.sh --out "$TMP_OUT" --ephemeral-key
echo "==> All official plugins tested, packaged, signed, and verified."
