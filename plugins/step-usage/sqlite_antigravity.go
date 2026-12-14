package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

const antigravityStepTypeCheckpoint = 23

type antigravityRawGenRow struct {
	Idx  int
	Data []byte
}

type antigravityDBSnapshot struct {
	GenRows         []antigravityRawGenRow
	CheckpointSteps map[int]bool
}

type dbCacheKey struct {
	modTime    time.Time
	size       int64
	walModTime time.Time
	walSize    int64
}

func statAntigravityDB(path string) (dbCacheKey, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return dbCacheKey{}, false
	}
	key := dbCacheKey{
		modTime: info.ModTime(),
		size:    info.Size(),
	}
	if wInfo, wErr := os.Stat(path + "-wal"); wErr == nil && !wInfo.IsDir() {
		key.walModTime = wInfo.ModTime()
		key.walSize = wInfo.Size()
	}
	return key, true
}

func findAntigravityConversationDB(home, sessionID string) string {
	for _, p := range sessionlog.AntigravityConversationDBCandidates(home, sessionID) {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return p
		}
	}
	return ""
}

// queryAntigravitySQLite opens an Antigravity conversation SQLite database strictly
// read-only via the system `sqlite3` CLI (zero CGO, WAL-safe, 2s timeout).
func queryAntigravitySQLite(ctx context.Context, dbPath string) (*antigravityDBSnapshot, bool) {
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil || sqliteBin == "" {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// Single read-only invocation fetching checkpoint step indices + gen_metadata blobs.
	const query = ".timeout 300\n" +
		"SELECT 'S|' || idx || '|' || step_type FROM steps WHERE step_type = 23 ORDER BY idx ASC;\n" +
		"SELECT 'G|' || idx || '|' || hex(data) FROM gen_metadata WHERE data IS NOT NULL ORDER BY idx ASC;\n"

	cmd := exec.CommandContext(qctx, sqliteBin, "-readonly", "-batch", "-noheader", dbPath)
	cmd.Stdin = strings.NewReader(query)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil && stdout.Len() == 0 {
		// Fallback for older/trimmed schemas where `steps` table may be absent.
		qctx2, cancel2 := context.WithTimeout(ctx, 2*time.Second)
		defer cancel2()
		cmd2 := exec.CommandContext(qctx2, sqliteBin, "-readonly", "-batch", "-noheader", dbPath,
			"SELECT 'G|' || idx || '|' || hex(data) FROM gen_metadata WHERE data IS NOT NULL ORDER BY idx ASC;")
		stdout.Reset()
		cmd2.Stdout = &stdout
		if err2 := cmd2.Run(); err2 != nil && stdout.Len() == 0 {
			return nil, false
		}
	}

	snap := &antigravityDBSnapshot{
		CheckpointSteps: make(map[int]bool),
	}
	for _, rawLine := range strings.Split(stdout.String(), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil {
			continue
		}
		switch parts[0] {
		case "S":
			st, err := strconv.Atoi(strings.TrimSpace(parts[2]))
			if err == nil && st == antigravityStepTypeCheckpoint {
				snap.CheckpointSteps[idx] = true
			}
		case "G":
			hexStr := strings.TrimSpace(parts[2])
			if hexStr == "" {
				continue
			}
			blob, err := hex.DecodeString(hexStr)
			if err != nil || len(blob) == 0 {
				continue
			}
			snap.GenRows = append(snap.GenRows, antigravityRawGenRow{Idx: idx, Data: blob})
		}
	}
	return snap, len(snap.GenRows) > 0
}

// parseAntigravityGenRows decodes Antigravity `gen_metadata` rows into per-step
// token, TPS, TTFT, cache, and cost records (filtering foreign cloned steps).
func parseAntigravityGenRows(sessionID, fallbackModel string, snap *antigravityDBSnapshot) ([]StepRecord, int) {
	if snap == nil || len(snap.GenRows) == 0 {
		return nil, 0
	}
	normSID := strings.ToLower(strings.TrimSpace(sessionID))
	steps := make([]StepRecord, 0, len(snap.GenRows))
	maxCtxWin := 0
	lastKnownModel := strings.TrimSpace(fallbackModel)

	for _, row := range snap.GenRows {
		gm := decodeProtoGeneratorMeta(row.Data)
		if gm == nil || gm.Usage == nil {
			continue
		}
		// Skip historical generator rows cloned from a parent/forked conversation.
		if gm.CascadeID != "" && normSID != "" && gm.CascadeID != normSID {
			continue
		}
		u := gm.Usage
		if gm.MaxContextTokens > maxCtxWin {
			maxCtxWin = gm.MaxContextTokens
		}

		// Reconcile thinking vs response output tokens cleanly.
		thinkTok := u.ThinkingOutputTokens
		respTok := u.ResponseOutputTokens
		if respTok == 0 && u.OutputTokens > 0 {
			if thinkTok > 0 && u.OutputTokens > thinkTok {
				respTok = u.OutputTokens - thinkTok
			} else if thinkTok == 0 {
				respTok = u.OutputTokens
			}
		}
		totalOut := thinkTok + respTok
		if totalOut == 0 {
			totalOut = u.OutputTokens
		}

		// Reconcile context input tokens (total context = input + cache read when separated).
		ctxUsed := u.InputTokens
		if ctxUsed < u.CacheReadTokens {
			ctxUsed = u.InputTokens + u.CacheReadTokens
		}
		uncachedIn := max(0, ctxUsed-u.CacheReadTokens)
		if ctxUsed+totalOut <= 0 {
			continue
		}

		model := gm.resolvedModel(lastKnownModel)
		if model != "" && !strings.HasPrefix(strings.ToUpper(model), "MODEL_PLACEHOLDER_") {
			lastKnownModel = model
		}

		// Determine authentic trajectory step number (1-based display `#N`).
		stepNum := len(steps) + 1
		isCompact := false
		if len(gm.StepIndices) > 0 {
			maxIdx := gm.StepIndices[0]
			for _, si := range gm.StepIndices {
				if si > maxIdx {
					maxIdx = si
				}
				if snap.CheckpointSteps[si] {
					isCompact = true
				}
			}
			stepNum = maxIdx + 1
		} else if gm.HasLastStepIndex {
			stepNum = gm.LastStepIndex + 1
			if snap.CheckpointSteps[gm.LastStepIndex] {
				isCompact = true
			}
		}

		var tps float64
		if gm.StreamingMs >= 50 && totalOut > 0 {
			tps = float64(totalOut) / (float64(gm.StreamingMs) / 1000.0)
		}
		durMs := gm.TTFTMs + gm.StreamingMs
		cost := estimateCostUSD(model, int64(uncachedIn), int64(totalOut), int64(u.CacheReadTokens), 0)

		steps = append(steps, StepRecord{
			StepNumber:     stepNum,
			StepID:         "ag-gen-" + strconv.Itoa(row.Idx),
			AgentRole:      "main",
			AgentLabel:     "主",
			Model:          model,
			ShortModel:     formatShortModel(model),
			TokensPerSec:   tps,
			TTFTMs:         gm.TTFTMs,
			StreamingMs:    gm.StreamingMs,
			DurationMs:     durMs,
			ContextUsed:    ctxUsed,
			InputTokens:    uncachedIn,
			CachedTokens:   u.CacheReadTokens,
			ThinkingTokens: thinkTok,
			OutputTokens:   respTok,
			CachePct:       calcPct(u.CacheReadTokens, ctxUsed),
			CostUSD:        cost,
			IsCompact:      isCompact,
			RetryCount:     gm.RetryCount,
			SourceTag:      "Antigravity SQLite",
		})
	}
	return steps, maxCtxWin
}
