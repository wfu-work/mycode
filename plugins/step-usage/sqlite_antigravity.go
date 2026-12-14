package main

import (
	"context"

	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

type (
	antigravityRawGenRow  = sessionlog.AntigravityRawGenRow
	antigravityDBSnapshot = sessionlog.AntigravityDBSnapshot
	dbCacheKey            = sessionlog.DBCacheKey
)

func statAntigravityDB(path string) (dbCacheKey, bool) {
	return sessionlog.StatAntigravityDB(path)
}

func findAntigravityConversationDB(home, sessionID string) string {
	return sessionlog.FindAntigravityConversationDB(home, sessionID)
}

func queryAntigravitySQLite(ctx context.Context, dbPath string) (*antigravityDBSnapshot, bool) {
	return sessionlog.QueryAntigravitySQLite(ctx, dbPath)
}

func parseAntigravityGenRows(sessionID, fallbackModel string, snap *antigravityDBSnapshot) ([]StepRecord, int) {
	return sessionlog.ParseAntigravityGenRows(sessionID, fallbackModel, snap)
}
