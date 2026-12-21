package core

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

const ProjectMemoryLimit = 2000

var ErrMemoryConflict = errors.New("project memory changed")
var ErrMemoryInvalid = errors.New("invalid project memory")

// An explicit edit is separate from all transcript and workspace projections.
// A stale editor must reload rather than overwrite another client's update.
type MemoryEdit struct {
	Previous string `json:"previous"`
	Text     string `json:"text"`
}

func (in MemoryEdit) Apply(current string) (string, error) {
	if current != in.Previous {
		return current, ErrMemoryConflict
	}
	if !utf8.ValidString(in.Text) || utf8.RuneCountInString(in.Text) > ProjectMemoryLimit || strings.ContainsRune(in.Text, 0) {
		return current, ErrMemoryInvalid
	}
	return strings.TrimSpace(in.Text), nil
}

func (e *Engine) ProjectNote(ctx context.Context, id string, in *MemoryEdit) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	for i, r := range e.workspace.repos {
		if id == "" || r.ID != id {
			continue
		}
		if in == nil {
			return r.ProjectMemory, nil
		}
		note, err := in.Apply(r.ProjectMemory)
		if err != nil || r.ProjectMemory == note {
			return note, err
		}
		next := WorkspaceService{repos: e.workspace.Repos()}
		next.repos[i].ProjectMemory = note
		return note, e.installWorkspaceLocked(next)
	}
	return "", ErrRepoNotFound
}
