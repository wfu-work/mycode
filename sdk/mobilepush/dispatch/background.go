package dispatch

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
)

// Background shares the plugin's outbox, but never advances its SSE cursor,
// reconciles pending gates, or writes the pairing and subscription files.
type Background struct {
	db      *outbox
	current func(context.Context) (*mp.Service, func(string) bool, error)
	valid   func(context.Context, mp.Reference) (bool, error)
	wake    chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
}

func StartBackground(dir string, current func(context.Context) (*mp.Service, func(string) bool, error), valid func(context.Context, mp.Reference) (bool, error)) (*Background, error) {
	db, err := openOutbox(filepath.Join(dir, "mypush-outbox.sqlite"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Background{db: db, current: current, valid: valid, wake: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{})}
	go b.run(ctx)
	return b, nil
}

func (b *Background) Close() { b.cancel(); <-b.done }

func (b *Background) Pending() bool {
	var count int
	return b.db.QueryRow("SELECT count(*) FROM notices WHERE due>0 AND expires>? AND id IN (SELECT id FROM background)", time.Now().Unix()).Scan(&count) == nil && count > 0
}

// Capture is called by the journal owner outside its run/engine locks.
func (b *Background) Capture(ctx context.Context, ref mp.Reference) error {
	if ref.Kind != mp.Finished && ref.Kind != mp.Workflow {
		return mp.Invalid
	}
	svc, paired, err := b.current(ctx)
	if err != nil {
		return err
	}
	targets := svc.Subscribers()
	for pair := range targets {
		if !paired(pair) {
			delete(targets, pair)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	if err = b.db.captureBatch(ctx, mp.Feed{Stream: "background", Runs: []mp.Reference{ref}}, targets, time.Now(), true); err == nil {
		signalPush(b.wake)
	}
	return err
}

func (b *Background) run(ctx context.Context) {
	defer close(b.done)
	defer b.db.Close()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		q, err := b.db.claim(ctx, time.Now(), true)
		if err == nil {
			d := b.deliver(ctx, q)
			if ctx.Err() != nil {
				return
			}
			err = b.db.record(q, d, time.Now())
			if err == nil {
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-b.wake:
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

func (b *Background) deliver(ctx context.Context, q queuedNotice) mp.Delivery {
	svc, paired, err := b.current(ctx)
	if err != nil {
		return mp.Delivery{Err: err, Retry: !errors.Is(err, mp.Off)}
	}
	grant := svc.Subscribers()[q.pair]
	if !paired(q.pair) || grant.ID != q.binding || !grant.Preferences.Detached {
		return mp.Delivery{Err: mp.Unbound}
	}
	ok, err := b.valid(ctx, q.Reference)
	if err != nil {
		return mp.Delivery{Err: err, Retry: true}
	}
	if !ok {
		return mp.Delivery{Err: ErrStale}
	}
	return svc.Deliver(ctx, q.pair, q.binding, q.Reference, q.revision)
}
