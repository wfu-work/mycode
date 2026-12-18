#!/usr/bin/env bash
# Run the repeatable, offline performance suite for the desktop workspace.
# The suite uses synthetic fixtures and never contacts Git, a relay, or a model.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_FILE="${1:-${ROOT_DIR}/build/performance/$(date -u +%Y%m%dT%H%M%SZ).txt}"
mkdir -p "$(dirname "$OUT_FILE")"

export CGO_ENABLED=0
export GOMAXPROCS="${GOMAXPROCS:-2}"
export GOPROXY=off

cat > "$OUT_FILE" <<EOF
MyCode performance baseline
date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)
go=$(go version)
goos=$(go env GOOS)
goarch=$(go env GOARCH)
gomaxprocs=$GOMAXPROCS

EOF

run_benchmark() {
  local package_path="$1"
  local pattern="$2"
  local duration="$3"
  printf '## %s %s %s\n' "$package_path" "$pattern" "$duration" >> "$OUT_FILE"
  (cd "$ROOT_DIR" && go test -run '^$' -bench "$pattern" -benchmem -benchtime="$duration" -count=3 "$package_path") >> "$OUT_FILE"
  printf '\n' >> "$OUT_FILE"
}

run_benchmark ./internal/storage '^BenchmarkWorkspace(Startup|TailEdit)$' 5x
run_benchmark ./internal/ui '^BenchmarkWorkspaceSaveDispatch$' 25x
run_benchmark ./internal/ui '^BenchmarkWorkspaceSettingsCommit$' 15x
run_benchmark ./internal/ui '^BenchmarkWorkspaceTailDispatch$' 15x
run_benchmark ./internal/ui '^BenchmarkWorkspaceTailCommit$' 5x
run_benchmark ./internal/ui '^BenchmarkWorkspaceDeepEdit$' 3x
run_benchmark ./internal/ui '^BenchmarkWorkspaceLoad$' 1x
run_benchmark ./internal/ui '^BenchmarkWorkspaceVerifyCheckpoint$' 5x
run_benchmark ./internal/ui '^BenchmarkWorkspaceDeepClose$' 1x
run_benchmark ./internal/core '^BenchmarkWorktreeDiff$' 3x
run_benchmark ./internal/remote '^BenchmarkWorkspaceSSEReplay$' 3x
run_benchmark ./internal/core '^BenchmarkThreadPage$' 30x

printf 'Wrote %s\n' "$OUT_FILE"
