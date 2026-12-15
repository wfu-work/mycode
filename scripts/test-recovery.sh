#!/usr/bin/env bash
# Exercise the actual CLI on an isolated profile. Never touch a live MYCODE_HOME.
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
export MYCODE_HOME="$tmp/profile"
mkdir -m 700 "$MYCODE_HOME"
printf '%s\n' '{"workspace_name":"rollback-fixture","threads":[{"id":"fixture","title":"sample-session","provider":"codex","messages":[{"id":"entry","text":"synthetic-message","role":"user"}]}]}' > "$MYCODE_HOME/preferences.json"
bin="$tmp/mycode-serve"
tag="${MYCODE_CANDIDATE_TAG:-v0.0.0-rc.1}"
[[ "$tag" =~ ^v[0-9]+[.][0-9]+[.][0-9]+(-(alpha|beta|rc)[.][0-9]+)?$ ]]
go build -trimpath -ldflags "-s -w -X main.version=$tag" -o "$bin" ./cmd/mycode-serve
[[ "$("$bin" --version)" == "mycode-serve $tag" ]]
"$bin" workspace backup --out "$tmp/before"
[[ ! -e "$MYCODE_HOME/preferences.json.sqlite" ]]
"$bin" workspace migrate
"$bin" workspace backup --out "$tmp/after"
"$bin" workspace restore --from "$tmp/before" --out "$tmp/legacy"
"$bin" workspace restore --from "$tmp/after" --out "$tmp/current"
cmp "$tmp/legacy/preferences.json" "$tmp/before/workspace/preferences.json"
cmp "$tmp/current/preferences.json.sqlite" "$MYCODE_HOME/preferences.json.sqlite"
MYCODE_HOME="$tmp/current" "$bin" workspace export --out "$tmp/export"
grep -q rollback-fixture "$tmp/export/preferences.json"
grep -q synthetic-message "$tmp/export/threads/fixture.json"
# Optional adjacent-version check. Keep the original backup and migrated
# profile untouched even if the previous binary changes its test copy.
baseline=(--legacy-json)
if [[ -n "${MYCODE_PREVIOUS_SERVE:-}" ]]; then
  baseline=(--previous "$MYCODE_PREVIOUS_SERVE")
  MYCODE_HOME="$tmp/legacy" "$MYCODE_PREVIOUS_SERVE" workspace migrate
  MYCODE_HOME="$tmp/legacy" "$bin" workspace backup --out "$tmp/previous"
  "$bin" workspace restore --from "$tmp/previous" --out "$tmp/previous-copy"
  MYCODE_HOME="$tmp/previous-copy" "$MYCODE_PREVIOUS_SERVE" workspace export --out "$tmp/old-export"
  MYCODE_HOME="$tmp/export" "$MYCODE_PREVIOUS_SERVE" workspace migrate
  MYCODE_HOME="$tmp/export" "$MYCODE_PREVIOUS_SERVE" workspace export --out "$tmp/downgrade"
  for dir in old-export downgrade; do
    grep -q sample-session "$tmp/$dir/preferences.json"
    grep -q synthetic-message "$tmp/$dir/threads/fixture.json"
  done
  echo 'Previous binary read the restored workspace and downgrade export.'
fi
printf x >> "$tmp/before/workspace/preferences.json"
if "$bin" workspace restore --from "$tmp/before" --out "$tmp/broken" 2>"$tmp/rejected"; then
  echo "Accepted modified backup" >&2
  exit 1
fi
grep -q 'SHA-256 mismatch' "$tmp/rejected"
[[ ! -e "$tmp/broken" ]]
echo 'Version injection, migration, rollback and tamper rejection passed.'
python3 -B scripts/rehearse-rollout.py "${baseline[@]}" --candidate "$bin"
go test -count=10 -run '^Test(WorkflowPauseConcurrentResumeAndCancel|WorkflowResumeAfterRestart|WorkflowResumeAfterOfflineRestore|WorkflowResumeReconcilesCompletedSession|WorkflowListConcurrentDevices|WorkflowPairedDevices|BackupRestoreOfflineLayouts)$' ./internal/core ./internal/remote ./internal/storage
