#!/usr/bin/env bash
# Exercise the actual CLI on an isolated profile. Never touch a live MYCODE_HOME.
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
export MYCODE_HOME="$tmp/profile"
mkdir -m 700 "$MYCODE_HOME"
bin="$tmp/mycode-serve"
tag="${MYCODE_CANDIDATE_TAG:-v0.0.0-rc.1}"
[[ "$tag" =~ ^v[0-9]+[.][0-9]+[.][0-9]+(-(alpha|beta|rc)[.][0-9]+)?$ ]]
go build -trimpath -ldflags "-s -w -X main.version=$tag" -o "$bin" ./cmd/mycode-serve
[[ "$("$bin" --version)" == "mycode-serve $tag" ]]
baseline=(--sqlite-v1)
if [[ -n "${MYCODE_PREVIOUS_SERVE:-}" ]]; then
  baseline=(--previous "$MYCODE_PREVIOUS_SERVE")
fi
python3 -B scripts/rehearse-rollout.py "${baseline[@]}" --candidate "$bin"
go test -count=10 -run '^Test(WorkflowPauseConcurrentResumeAndCancel|WorkflowResumeAfterRestart|WorkflowResumeAfterOfflineRestore|WorkflowResumeReconcilesCompletedSession|WorkflowListConcurrentDevices|WorkflowPairedDevices|BackupRestoreOfflineLayouts)$' ./internal/core ./internal/remote ./internal/storage
