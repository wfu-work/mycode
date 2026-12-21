package remote

import (
	"io"
	"net/http"
	"strings"

	"mycode/internal/core"
	"mycode/internal/storage"
	"mycode/internal/visualization"
)

func messageVisualization(th core.Thread, messageID, id string) (visualization.Reference, string, bool) {
	for _, msg := range th.Messages {
		if msg.ID != messageID || msg.Role != "assistant" || !strings.Contains(msg.Text, "visualize") {
			continue
		}
		for _, block := range visualization.Blocks(msg.Text) {
			if block.ID() == id {
				profile := th.ProfilePath
				if msg.FinishedAt.IsZero() {
					profile = ""
				}
				return block.Reference, profile, true
			}
		}
		break
	}
	return visualization.Reference{}, "", false
}

// Only an explicit reference in this assistant message may select a file.
// Serve it as inert text. No paired-device credentials enter the preview.
func (s *Server) handleVisualization(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	th, err := s.resourceThread(r, r.PathValue("id"))
	if err == nil {
		ref, profile, ok := messageVisualization(th, r.PathValue("message"), r.PathValue("visualization"))
		if ok {
			if fragment, _, err := core.VisualizationSource(r.Context(), profile, th.ID, r.PathValue("message"), th.WorktreePath, ref); err == nil {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				io.WriteString(w, visualization.Document(fragment, ref, r.URL.Query().Get("theme") == "dark"))
				return
			}
		}
	}
	writeJSONError(w, http.StatusNotFound, "visualization unavailable")
}

func addVisualizationAssets(th core.Thread, m *core.Message) {
	if m.Role != "assistant" {
		return
	}
	for _, block := range visualization.Blocks(m.Text) {
		id := block.ID()
		version, size := "", 0
		if !m.FinishedAt.IsZero() {
			version, size = storage.ArtifactMetadata(th.ProfilePath, th.ID, m.ID, id)
		}
		m.Assets = append(m.Assets, core.MessageAsset{Kind: "visualization", ID: id, Title: block.Title, Mode: block.Mode, Markup: block.Markup, Version: version, Bytes: size})
	}
}
