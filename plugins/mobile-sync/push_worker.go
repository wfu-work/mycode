package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
)

func (g *mobileGateway) startPushWorker() {
	g.mu.Lock()
	defer g.mu.Unlock()
	ep := g.upstream
	if g.worker != nil || g.readPushSettings == nil || g.push == nil || ep == nil || ep.Token == "" || ep.DevicesPath == "" || g.server == nil && g.relayTunnel == nil {
		return
	}
	feed := bridgeFeed{base: strings.TrimRight(ep.BaseURL, "/") + mp.Prefix, token: ep.Token, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	worker, err := dispatch.Start(filepath.Dir(ep.DevicesPath), dispatch.Host{Service: g.push, Current: g.pushService, Paired: g.auth.paired, Source: feed, Report: g.setError})
	if err != nil {
		g.lastErr = "mypush_storage"
		return
	}
	g.worker = worker
}

func (g *mobileGateway) stopPushLocked() {
	if g.worker != nil {
		g.worker.Stop()
		g.worker = nil
	}
}

type bridgeFeed struct {
	base, token string
	http        *http.Client
}

func (w bridgeFeed) ReadFeed(ctx context.Context, stream string, seq uint64, pending bool) (mp.Feed, error) {
	query := url.Values{"stream_id": {stream}, "since": {strconv.FormatUint(seq, 10)}}
	if pending {
		query.Set("pending", "1")
	}
	var feed mp.Feed
	err := w.get(ctx, "feed", query, &feed)
	return feed, err
}
func (w bridgeFeed) Check(ctx context.Context, r mp.Reference) (mp.Reference, error) {
	var ref mp.Reference
	err := w.get(ctx, "check", url.Values{"kind": {r.Kind}, "thread_id": {r.Thread}, "workflow_id": {r.WorkflowID}, "object_id": {r.Object}}, &ref)
	return ref, err
}

func (w bridgeFeed) get(ctx context.Context, path string, query url.Values, dst any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", w.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.token)
	resp, err := w.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 410 {
		return dispatch.ErrStale
	}
	if resp.StatusCode != 200 {
		return mp.Unavailable
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst)
}
