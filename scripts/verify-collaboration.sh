#!/usr/bin/env bash
# Local multi-repository gate. Requires the Android SDK and cached Gradle dependencies.
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0
export MYCODE_ANDROID_PROJECT="${MYCODE_ANDROID_PROJECT:-$PWD/../mycode-app/android}"
export MYCODE_CONSOLE_PROJECT="${MYCODE_CONSOLE_PROJECT:-$PWD/../mycode-server}"
python3 -B contracts/sync.py --app "$MYCODE_ANDROID_PROJECT/.." --server "$MYCODE_CONSOLE_PROJECT"
bash "$MYCODE_ANDROID_PROJECT/../scripts/test-release.sh"
log="$(mktemp)"
trap 'rm -f "$log"' EXIT
go test -v -count=1 -run '^Test(AndroidWorkspace|AndroidWorkflow|ConsoleWorkflow)Loopback$' ./internal/ui | tee "$log"
for client in AndroidWorkspace AndroidWorkflow ConsoleWorkflow; do
  grep -q "^--- PASS: Test${client}Loopback " "$log" || { echo "Missing ${client} loopback" >&2; exit 1; }
done
