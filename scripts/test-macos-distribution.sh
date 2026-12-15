#!/usr/bin/env bash
# The macOS runner uses fake commands throughout. No keychain or upload.
set -euo pipefail
cd "$(dirname "$0")"
source ./macos-distribution.sh
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
unset APPLE_TEAM_ID APPLE_API_KEY_P8 APPLE_API_KEY_ID APPLE_API_ISSUER_ID \
  APPLE_ID APPLE_APP_PASSWORD MACOS_CERTIFICATE_P12 MACOS_CERTIFICATE_PASSWORD

security() { echo 'Unexpected keychain access' >&2; exit 90; }
codesign() {
  if [[ "$1" == --display ]]; then
    printf '%s\n' "TeamIdentifier=$team" "Authority=$authority" "Timestamp=test" "flags=$runtime"
  fi
}
xcrun() {
  [[ "$1" == notarytool && "$2" == submit ]] || exit 91
  printf '{"status":"%s"}\n' "$notary"
}

reject() {
  if ("$@") >/dev/null 2>"$tmp/error"; then
    echo "Unexpected distribution success in $1" >&2
    exit 1
  fi
  test -s "$tmp/error"
}

MYCODE_REQUIRE_DISTRIBUTION=0
GITHUB_EVENT_NAME=workflow_dispatch
macos_prepare "$tmp" -
[[ "${MAC_SIGN_ARGS[1]}" == - && ${#NOTARY_ARGS[@]} == 0 ]]
GITHUB_ACTIONS=true
GITHUB_EVENT_NAME=push
GITHUB_REF=refs/tags/v0.2.0
reject macos_prepare "$tmp" -
APPLE_TEAM_ID=QA12345678
reject macos_prepare "$tmp" fixture
GITHUB_ACTIONS=false
MYCODE_REQUIRE_DISTRIBUTION=1
reject macos_prepare "$tmp" fixture
APPLE_ID=fixture
APPLE_APP_PASSWORD=fixture
macos_prepare "$tmp" fixture
team="$APPLE_TEAM_ID"
authority="Developer ID Application: Test"
runtime="0x10000(runtime)"
macos_sign fixture
team=OTHER12345 reject macos_sign fixture
authority='Apple Development: Test' reject macos_sign fixture
runtime='adhoc' reject macos_sign fixture
notary=Accepted macos_notarize fixture
notary=Invalid reject macos_notarize fixture
notary="In Progress" reject macos_notarize fixture
echo 'macOS distribution checks passed with simulated identities and notarization responses.'
