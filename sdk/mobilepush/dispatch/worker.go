// Package dispatch owns one durable MyPush sender per mobile pairing store.
package dispatch

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
)

// Source reads only notification metadata. Headless uses the in-process
// EventBus, the desktop plugin uses its private loopback bridge.
type Source interface {
	ReadFeed(context.Context, string, uint64, bool) (mp.Feed, error)
	Check(context.Context, mp.Reference) (mp.Reference, error)
}

type Host struct {
	Service *mp.Service
	Current func(context.Context) (*mp.Service, error)
	Paired  func(string) bool
	Source  Source
	Report  func(string)
}

type Worker struct {
	host                  Host
	db                    *outbox
	cancel                context.CancelFunc
	changed, queued, done chan struct{}
	feedMu                sync.Mutex
}

func Start(dir string, h Host) (*Worker, error) {
	if dir == "" || h.Service == nil || h.Current == nil || h.Paired == nil || h.Source == nil || h.Report == nil {
		return nil, mp.Invalid
	}
	db, err := openOutbox(filepath.Join(dir, "mypush-outbox.sqlite"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &Worker{host: h, db: db, cancel: cancel, changed: make(chan struct{}, 1), queued: make(chan struct{}, 1), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		defer db.Close()
		sent := make(chan struct{})
		go func() { defer close(sent); w.send(ctx) }()
		w.consume(ctx)
		<-sent
	}()
	return w, nil
}

// Stop is non-blocking so a plugin may call it while holding its gateway lock.
func (w *Worker) Stop()  { w.cancel() }
func (w *Worker) Close() { w.Stop(); <-w.done }
func (w *Worker) Wake()  { signalPush(w.changed) }

func signalPush(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

var ErrStale = errors.New("stale notice")

func (w *Worker) check(ctx context.Context, q queuedNotice) (mp.Reference, error) {
	ref, err := w.host.Source.Check(ctx, q.Reference)
	if err == nil && (ref.ID(q.binding) != q.id || ref.Outcome != q.Outcome) {
		err = ErrStale
	}
	return ref, err
}

// Establish the first watermark before acknowledging the first subscription.
func (w *Worker) baseline(ctx context.Context) error {
	w.feedMu.Lock()
	defer w.feedMu.Unlock()
	stream, _, err := w.db.cursor()
	if err != nil || stream != "" {
		return err
	}
	feed, err := w.host.Source.ReadFeed(ctx, "", 0, true)
	if err != nil {
		return err
	}
	return w.db.capture(ctx, feed, nil, time.Now())
}

func (w *Worker) consume(ctx context.Context) {
	refresh := true
	var last time.Time
	for ctx.Err() == nil {
		svc := w.host.Service
		if !svc.HasSubscriptions() {
			_ = w.db.prune(ctx, nil)
			select {
			case <-ctx.Done():
				return
			case <-w.changed:
			}
			refresh = true
			continue
		}
		svc, err := w.host.Current(ctx)
		var targets map[string]mp.Binding
		if err == nil {
			targets = svc.Subscribers()
			if refresh || time.Since(last) > time.Minute {
				if err := w.db.prune(ctx, targets); err != nil && ctx.Err() == nil {
					w.host.Report("mypush_storage")
				}
			}
		}
		if len(targets) > 0 {
			stream, seq, err := w.db.cursor()
			var feed mp.Feed
			if err == nil {
				feed, err = w.host.Source.ReadFeed(ctx, stream, seq, refresh || time.Since(last) > time.Minute)
			}
			if err == nil && feed.Stream != "" {
				if feed.Pending != nil {
					last = time.Now()
				}
				if feed.Pending != nil || feed.Seq != seq || stream != feed.Stream {
					err = w.db.capture(ctx, feed, svc.Subscribers(), time.Now())
					if err == nil {
						signalPush(w.queued)
					} else if ctx.Err() == nil {
						w.host.Report("mypush_storage")
					}
				}
				if err == nil {
					refresh = false
					select {
					case <-w.changed:
						refresh = true
					default:
					}
					continue
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-w.changed:
		case <-time.After(15 * time.Second):
		}
		refresh = true
	}
}

func (w *Worker) send(ctx context.Context) {
	for ctx.Err() == nil {
		q, err := w.db.claim(ctx, time.Now(), false)
		if err == nil {
			d := w.deliver(ctx, q)
			if ctx.Err() != nil {
				return
			}
			err = w.db.record(q, d, time.Now())
			if d.Err == mp.Unmatched {
				w.host.Report("mypush_target_mismatch")
			}
			if d.Err == mp.Unavailable && !d.Retry {
				w.host.Report("mypush_rejected")
			}
			if err == nil {
				continue
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			w.host.Report("mypush_storage")
		}
		select {
		case <-ctx.Done():
			return
		case <-w.queued:
		case <-time.After(5 * time.Second):
		}
	}
}

func (w *Worker) deliver(ctx context.Context, q queuedNotice) mp.Delivery {
	if !w.host.Paired(q.pair) {
		return mp.Delivery{Err: mp.Unbound}
	}
	if q.revision == 1 {
		if _, err := w.check(ctx, q); err != nil {
			return mp.Delivery{Err: err, Retry: err != ErrStale}
		}
	}
	svc, err := w.host.Current(ctx)
	if err != nil {
		return mp.Delivery{Err: err, Retry: true}
	}
	if !w.host.Paired(q.pair) || svc.Subscribers()[q.pair].ID != q.binding {
		return mp.Delivery{Err: mp.Unbound}
	}
	if q.revision == 1 {
		if _, err := w.db.lookup(ctx, time.Now(), q.id, q.pair); err != nil {
			return mp.Delivery{Err: err, Retry: !errors.Is(err, sql.ErrNoRows)}
		}
	}
	return svc.Deliver(ctx, q.pair, q.binding, q.Reference, q.revision)
}

func (w *Worker) resolve(rw http.ResponseWriter, r *http.Request, svc *mp.Service, pair, id string) {
	rw.Header().Set("Cache-Control", "no-store")
	if _, err := hex.DecodeString(id); len(id) != 64 || err != nil {
		failJSON(rw, 400, "invalid_notice")
		return
	}
	q, err := w.db.lookup(r.Context(), time.Now(), id, pair)
	if err != nil || q.binding != svc.Subscribers()[pair].ID {
		failJSON(rw, 410, "stale_notice")
		return
	}
	ref, err := w.check(r.Context(), q)
	if err != nil && err != ErrStale {
		failJSON(rw, 503, "mypush_unavailable")
		return
	}
	if err != nil || !w.host.Paired(pair) || svc.Subscribers()[pair].ID != q.binding || !q.Deadline().After(time.Now()) {
		failJSON(rw, 410, "stale_notice")
		return
	}
	writeJSON(rw, 200, ref)
}

func writeJSON(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(data)
}
func failJSON(w http.ResponseWriter, code int, reason string) {
	writeJSON(w, code, map[string]string{"error": reason})
}

// Handle must be called after authenticating the device against the outer pairing
// store. A nil worker only permits binding and direct tests during startup.
func (worker *Worker) Handle(w http.ResponseWriter, r *http.Request, svc *mp.Service, pair string) {
	path := strings.TrimPrefix(r.URL.Path, mp.Prefix)
	if path == "bindings/current" && r.Method == "DELETE" && worker != nil {
		defer signalPush(worker.changed)
	}
	if path == "bindings/preferences" && r.Method == "POST" {
		if !svc.Bound(pair) {
			failJSON(w, 409, "not_bound")
			return
		}
		if worker == nil || worker.baseline(r.Context()) != nil {
			failJSON(w, 503, "mypush_unavailable")
			return
		}
		defer signalPush(worker.changed)
	}
	if strings.HasPrefix(path, "notices/") && r.Method == "GET" && worker != nil {
		worker.resolve(w, r, svc, pair, strings.TrimPrefix(path, "notices/"))
		return
	}
	svc.Handle(w, r, pair)
}
