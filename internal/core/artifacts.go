package core

import (
	"context"

	"mycode/internal/storage"
	"mycode/internal/visualization"
)

// NewWorkspaceWriter installs the same archive policy on both hosts. The
// storage layer does not need to know about Markdown or native rendering.
func NewWorkspaceWriter(path string, revision int64) *storage.Writer {
	w := storage.NewWriter(path, revision)
	w.Artifacts = func(text string) []storage.ArtifactSource {
		var out []storage.ArtifactSource
		seen := map[string]bool{}
		for _, block := range visualization.Blocks(text) {
			id := block.ID()
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, storage.ArtifactSource{ID: id, Read: func(root string) (string, error) { return visualization.Read(root, block.Reference) }})
			if len(out) == 16 {
				break
			}
		}
		return out
	}
	return w
}

func VisualizationSource(ctx context.Context, profile, thread, message, root string, ref visualization.Reference) (string, bool, error) {
	if data, ok := storage.ReadArtifact(ctx, profile, thread, message, ref.ID()); ok {
		return data, true, nil
	}
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	body, err := visualization.Read(root, ref)
	return body, false, err
}
