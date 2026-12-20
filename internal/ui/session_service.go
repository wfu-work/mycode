package mycodeui

import (
	"context"

	"mycode/internal/core"
)

func (a *App) sessionService() core.SessionService {
	return core.SessionService{Capture: a.captureSession}
}

func (a *App) captureSession(ctx context.Context, q core.SessionQuery) (core.SessionCapture, error) {
	var snapshot core.SessionCapture
	if err := a.runOnUISync(ctx, false, func() {
		snapshot = a.captureSessionLocked(q)
	}); err != nil {
		return core.SessionCapture{}, err
	}
	return snapshot, nil
}

// The full workspace stays on its UI owner. Inspect only thread headers until
// the shared query has selected the requested session and its live page.
func (a *App) captureSessionLocked(q core.SessionQuery) core.SessionCapture {
	th, running := core.SelectSession(q, a.Threads, a.ActiveThreadID, func(th *Thread) (string, bool) {
		return th.ID, th.Status == StatusRunning
	})
	if th == nil || th.IsDemo && q.View != core.SessionTelemetry {
		return core.SessionCapture{}
	}
	page := q.Page(th.history, len(th.Messages), func(i int) string {
		if m := th.Messages[i]; m != nil {
			return m.ID
		}
		return ""
	})
	ct := a.projectUIThreadToCore(th, threadProjectOptions{
		page:             &page,
		includeMessages:  true,
		includeActiveRun: q.View == core.SessionTask,
		includeDiffLines: q.View == core.SessionDetail,
		forRemote:        q.View == core.SessionDetail,
	})
	if q.View == core.SessionDetail && page.End == len(th.Messages) && th.RunHandle == nil && len(th.tasks) == 0 {
		ct.NextPrompt = th.nextPrompt
	}
	return core.CaptureSession(ct, a.PrefsPath, page, running)
}
