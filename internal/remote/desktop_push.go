package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
	"mycode/internal/agent"
	"mycode/internal/core"
)

// A desktop worker may read but must never migrate or overwrite the live
// gateway's pairing files. Recheck authorization after a retry or restart.
func backgroundAccess(dir string, config func(context.Context) (mp.Config, error)) func(context.Context) (*mp.Service, func(string) bool, error) {
	var mu sync.Mutex
	var svc *mp.Service
	return func(ctx context.Context) (*mp.Service, func(string) bool, error) {
		mu.Lock()
		defer mu.Unlock()
		if svc == nil {
			var err error
			svc, err = mp.Open(filepath.Join(dir, "mypush-bindings.json"))
			if err != nil {
				return nil, nil, err
			}
		}
		enabled, err := svc.RefreshDetached()
		if err != nil {
			return nil, nil, err
		}
		if !enabled {
			return nil, nil, mp.Off
		}
		cfg, err := config(ctx)
		if err != nil {
			return nil, nil, err
		}
		svc.Configure(cfg)
		raw, err := os.ReadFile(filepath.Join(dir, "remote-devices.json"))
		if err != nil {
			return nil, nil, err
		}
		var devices []PairedDevice
		if err = json.Unmarshal(raw, &devices); err != nil {
			return nil, nil, err
		}
		paired := func(id string) bool {
			for _, dev := range devices {
				if dev.ID == id && id != "" && dev.TokenHash != "" {
					return true
				}
			}
			return false
		}
		return svc, paired, nil
	}
}

func (s *desktopRuns) startPush(dir string, config func(context.Context) (mp.Config, error)) error {
	ready := make(chan struct{})
	defer close(ready)
	worker, err := dispatch.StartBackground(dir, backgroundAccess(dir, config), func(ctx context.Context, ref mp.Reference) (bool, error) {
		if ref.Kind == mp.Finished {
			return true, nil
		}
		<-ready
		engine, err := s.workflowEngine()
		if err != nil {
			return false, err
		}
		if err = engine.Workflows().WaitReady(ctx); err != nil {
			return false, err
		}
		wf, err := engine.Workflows().Get(ref.WorkflowID)
		if errors.Is(err, core.ErrWorkflowNotFound) {
			return false, nil
		}
		return wf.FinishedAt.UTC().Format(mp.WorkflowTime) == ref.Object && string(wf.Status) == ref.Outcome, err
	})
	if err == nil {
		s.push = worker
	}
	return err
}

func (s *desktopRuns) recordResult(ref mp.Reference) {
	if s.push == nil || ref.Object == "" || ref.Outcome == "cancelled" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.push.Capture(ctx, ref); err != nil && !errors.Is(err, mp.Off) {
		fmt.Fprintln(os.Stderr, "MyPush: background capture unavailable")
	}
}

func (s *desktopRuns) recordTurn(thread, execution string, ev agent.Event) {
	outcome := string(ev.Outcome)
	if outcome == "" {
		outcome = "succeeded"
	}
	s.recordResult(mp.Reference{Kind: mp.Finished, Thread: thread, Object: execution, Outcome: outcome, At: time.Now().UTC()})
}

type desktopResultNotifier struct{ runs *desktopRuns }

func (desktopResultNotifier) OnApprovalRequested(core.Approval, int, int) {}
func (desktopResultNotifier) OnThreadStatusChanged(core.Thread, int, int) {}
func (n desktopResultNotifier) OnWorkflowFinished(ev core.WorkflowFinished) {
	s := n.runs
	// The scheduler calls this under its own lifecycle. Do not re-enter it.
	s.pushWG.Go(func() { s.recordResult(workflowReference(ev)) })
}
