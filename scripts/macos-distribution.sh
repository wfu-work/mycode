# Sourced by the macOS packagers. Use a job-local keychain on hosted runners.
# Keep this file identical in the client and relay repositories.
MAC_KEYCHAIN=""
MAC_SIGN_ARGS=()
NOTARY_ARGS=()

macos_distribution_required() {
  [[ "${MYCODE_REQUIRE_DISTRIBUTION:-0}" == 1 ||
     ( "${GITHUB_ACTIONS:-}" == true && "${GITHUB_EVENT_NAME:-}" == push && "${GITHUB_REF:-}" == refs/tags/* ) ]]
}

macos_cleanup() {
  if [[ -n "$MAC_KEYCHAIN" ]]; then
    security delete-keychain "$MAC_KEYCHAIN" >/dev/null 2>&1 || true
  fi
}

macos_prepare() {
  local dir="$1" identity="$2" key="$1/AuthKey.p8" temp_password
  if macos_distribution_required; then
    [[ -n "$identity" && "$identity" != - && "${APPLE_TEAM_ID:-}" =~ ^[A-Z0-9]{10}$ ]] ||
      { echo "Distribution requires a Developer ID Application identity and team" >&2; return 1; }
    if [[ "${GITHUB_ACTIONS:-}" == true && -z "${MACOS_CERTIFICATE_P12:-}" ]]; then
      echo "Missing MACOS_CERTIFICATE_P12 on the signing runner" >&2
      return 1
    fi
  fi
  if [[ "$identity" == - ]]; then
    MAC_SIGN_ARGS=(--sign -)
    return
  fi

  if [[ -n "${APPLE_API_KEY_P8:-}" && -n "${APPLE_API_KEY_ID:-}" && -n "${APPLE_API_ISSUER_ID:-}" ]]; then
    if [[ -f "$APPLE_API_KEY_P8" ]]; then
      cp "$APPLE_API_KEY_P8" "$key"
    elif [[ "$APPLE_API_KEY_P8" == *"BEGIN PRIVATE KEY"* ]]; then
      printf '%s\n' "$APPLE_API_KEY_P8" > "$key"
    else
      printf '%s' "$APPLE_API_KEY_P8" | base64 --decode > "$key"
    fi
    chmod 600 "$key"
    NOTARY_ARGS=(--key "$key" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER_ID")
  elif [[ -n "${APPLE_ID:-}" && -n "${APPLE_TEAM_ID:-}" && -n "${APPLE_APP_PASSWORD:-}" ]]; then
    NOTARY_ARGS=(--apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" --password "$APPLE_APP_PASSWORD")
  elif macos_distribution_required; then
    echo "Distribution requires complete Apple notarization credentials" >&2
    return 1
  fi

  MAC_SIGN_ARGS=(--sign "$identity" --timestamp)
  if [[ -n "${MACOS_CERTIFICATE_P12:-}" ]]; then
    MAC_KEYCHAIN="$dir/signing.keychain-db"
    temp_password="$(openssl rand -hex 24)"
    printf '%s' "$MACOS_CERTIFICATE_P12" | base64 --decode > "$dir/identity.p12"
    security create-keychain -p "$temp_password" "$MAC_KEYCHAIN"
    security unlock-keychain -p "$temp_password" "$MAC_KEYCHAIN"
    security import "$dir/identity.p12" -P "${MACOS_CERTIFICATE_PASSWORD:-}" -T /usr/bin/codesign -k "$MAC_KEYCHAIN"
    rm -f "$dir/identity.p12"
    security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$temp_password" "$MAC_KEYCHAIN" >/dev/null
    MAC_SIGN_ARGS+=(--keychain "$MAC_KEYCHAIN")
  fi
  unset MACOS_CERTIFICATE_P12 MACOS_CERTIFICATE_PASSWORD APPLE_API_KEY_P8 APPLE_APP_PASSWORD
}

macos_sign() {
  local target="$1" report
  shift
  if [[ "${MAC_SIGN_ARGS[1]}" == - ]]; then
    codesign --force --sign - "$target"
  else
    codesign --force --options runtime "${MAC_SIGN_ARGS[@]}" "$@" "$target"
  fi
  codesign --verify --strict "$target"
  if macos_distribution_required; then
    report="$(codesign --display --verbose=4 "$target" 2>&1)"
    if ! grep -Fxq "TeamIdentifier=$APPLE_TEAM_ID" <<<"$report" ||
       ! grep -q '^Authority=Developer ID Application:' <<<"$report" ||
       ! grep -q '^Timestamp=' <<<"$report" ||
       ! grep -q 'flags=.*runtime' <<<"$report"; then
      echo "Invalid Developer ID, team, timestamp or hardened runtime for $(basename "$target")" >&2
      return 1
    fi
  fi
}

macos_notarize() {
  local result
  result="$(xcrun notarytool submit "$1" "${NOTARY_ARGS[@]}" --wait --output-format json)"
  if [[ "$(plutil -extract status raw -o - - <<<"$result")" != Accepted ]]; then
    echo "Notarization not accepted for $(basename "$1")" >&2
    return 1
  fi
}
