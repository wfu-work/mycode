package remote

import (
	"io"
	"net/http"
	"strings"

	"mycode/internal/core"
	"mycode/internal/visualization"

	"github.com/egoist/mygo/ui/markdown/parser"
)

func messageVisualization(th core.Thread, messageID, id string) (visualization.Reference, bool) {
	for _, msg := range th.Messages {
		if msg.ID != messageID || msg.Role != "assistant" || !strings.Contains(msg.Text, "visualize") {
			continue
		}
		doc := parser.Parse(msg.Text)
		for i := 0; i < doc.Len(); i++ {
			for _, ref := range visualization.ParagraphReferences(doc, i) {
				if ref.Path != "" && ref.ID() == id {
					return ref, true
				}
			}
		}
		break
	}
	return visualization.Reference{}, false
}

// Only an explicit reference in this assistant message may select a file.
// Serve it as inert text. No paired-device credentials enter the preview.
func (s *Server) handleVisualization(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	th, err := s.engine.ThreadByID(r.PathValue("id"))
	if err == nil {
		ref, ok := messageVisualization(th, r.PathValue("message"), r.PathValue("visualization"))
		if ok {
			if fragment, err := visualization.Read(th.WorktreePath, ref); err == nil {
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
