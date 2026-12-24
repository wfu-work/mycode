package main

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
)

func (a *agent) favorites(ctx context.Context) (map[string]bool, int64, error) {
	fav := map[string]bool{}
	raw, v, found, err := a.host.KVGet(ctx, "settings", "favorites")
	if err == nil && found {
		err = json.Unmarshal(raw, &fav)
	}
	return fav, v, err
}
func (a *agent) toggleFavorite(ctx context.Context, id string) (string, error) {
	fav, v, err := a.favorites(ctx)
	if err != nil {
		return "", err
	}
	status := "★"
	if fav[id] {
		delete(fav, id)
		status = "☆"
	} else {
		fav[id] = true
	}
	data, _ := json.Marshal(fav)
	_, err = a.host.KVPut(ctx, "settings", "favorites", data, &v, 0)
	return status, err
}
func (a *agent) sortModels(ctx context.Context, list []kit.ModelChoice) {
	fav, _, _ := a.favorites(ctx)
	for i := range list {
		if fav[list[i].ID] {
			list[i].Label = "★ " + list[i].Label
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if fav[a.ID] != fav[b.ID] {
			return fav[a.ID]
		}
		return strings.ToLower(a.Label) < strings.ToLower(b.Label)
	})
}
