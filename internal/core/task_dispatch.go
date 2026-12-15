package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"mycode/internal/contract/plugin"
)

type TaskDispatcher interface {
	SendMessage(context.Context, string, SendMessageInput) (Message, error)
	CreateThread(context.Context, CreateThreadInput) (Thread, error)
}

// DispatchScheduledTask uses the host's normal prompt and workspace admission
// paths. The host is responsible for granting plugin dispatch capabilities.
func DispatchScheduledTask(ctx context.Context, adapter TaskDispatcher, req plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("%w: prompt is required", plugin.ErrInvalidInput)
	}

	if tid := strings.TrimSpace(req.ThreadID); tid != "" {
		if _, err := adapter.SendMessage(ctx, tid, SendMessageInput{Text: prompt}); err != nil {
			return nil, err
		}
		return &plugin.TaskDispatchResult{ThreadID: tid}, nil
	}
	in := CreateThreadInput{
		WorkspaceMode:     "quick",
		Provider:          strings.TrimSpace(req.Agent),
		Prompt:            prompt,
		Title:             strings.TrimSpace(req.Title),
		SidebarGroup:      strings.TrimSpace(req.GroupKey),
		SidebarBadge:      strings.TrimSpace(req.Badge),
		SourcePlugin:      strings.TrimSpace(req.SourcePlugin),
		PersonaEntityID:   strings.TrimSpace(req.PersonaEntityID),
		HiddenFromSidebar: req.HiddenFromSidebar,
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		in.Model = m
		in.ModelID = &m
	}
	if proj := strings.TrimSpace(req.Project); proj != "" {
		in.WorkspaceMode = "main"
		if strings.HasPrefix(proj, "/") || strings.HasPrefix(proj, "~") || strings.Contains(proj, string(filepath.Separator)) {
			in.RepoPath = proj
		} else {
			in.RepoName = proj
		}
	}
	th, err := adapter.CreateThread(ctx, in)
	if err != nil {
		return nil, err
	}
	return &plugin.TaskDispatchResult{ThreadID: th.ID}, nil
}
