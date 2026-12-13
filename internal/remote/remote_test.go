package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/git"
)

type stubRunner struct {
	requests chan<- agent.RunRequest
}

func (r stubRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	if r.requests != nil {
		r.requests <- req
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventText, Text: "Synthetic remote reply"})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

type worktreeDeleteBackend struct {
	WorkspaceBackend
	discardIgnored bool
}

func (b *worktreeDeleteBackend) DeleteThread(_ context.Context, _ string, _, discardIgnored bool) error {
	b.discardIgnored = discardIgnored
	if !discardIgnored {
		return &git.WorktreeIgnoredError{Count: 3}
	}
	return nil
}

func TestDeleteThreadIgnoredPathsConfirmation(t *testing.T) {
	backend := &worktreeDeleteBackend{}
	server := &Server{engine: backend}

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/threads/mock-thread?remove_worktree=1", nil)
	request.SetPathValue("id", "mock-thread")
	response := httptest.NewRecorder()
	server.handleDeleteThread(response, request, PairedDevice{})
	var conflict struct {
		IgnoredPaths int `json:"ignored_paths"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusConflict || conflict.IgnoredPaths != 3 || backend.discardIgnored {
		t.Fatalf("expected ignored-path conflict, got %d %s", response.Code, response.Body)
	}

	request.URL.RawQuery += "&discard_ignored=1"
	response = httptest.NewRecorder()
	server.handleDeleteThread(response, request, PairedDevice{})
	if response.Code != http.StatusOK || !backend.discardIgnored {
		t.Fatalf("expected confirmed deletion, got %d %s", response.Code, response.Body)
	}
}

func TestPairingAuthAndRESTEndpoints(t *testing.T) {
	tmp := t.TempDir()
	eng, err := core.NewEngine(core.Options{
		PrefsPath:     filepath.Join(tmp, "prefs.json"),
		HostName:      "Lab Mini",
		TailscaleHost: "lab-mini.tail.ts.net",
		Version:       "v0.4.0",
		HookPort:      "0",
		Runner:        stubRunner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	auth, err := NewAuthStore(filepath.Join(tmp, "remote-devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(5 * time.Minute)

	ts := httptest.NewServer(NewServer(eng, auth))
	defer ts.Close()

	// 1. Health check is unauthenticated
	resp, err := http.Get(ts.URL + "/api/v1/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("health failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 2. Snapshot without token returns 401
	resp, err = http.Get(ts.URL + "/api/v1/snapshot")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %v %v", err, resp)
	}
	resp.Body.Close()

	// 3. Pair with valid one-time code -> receive token
	pairResp, err := http.Post(ts.URL+"/api/v1/pair", "application/json", strings.NewReader(`{"code":"`+code+`","device_name":"Synthetic Phone"}`))
	if err != nil || pairResp.StatusCode != http.StatusOK {
		t.Fatalf("pair failed: %v %v", err, pairResp)
	}
	var paired struct {
		DeviceID string `json:"device_id"`
		Token    string `json:"token"`
	}
	_ = json.NewDecoder(pairResp.Body).Decode(&paired)
	pairResp.Body.Close()
	if paired.Token == "" || paired.DeviceID == "" {
		t.Fatalf("expected device_id and token, got %+v", paired)
	}

	// 4. Reusing one-time pairing code is rejected
	reuseResp, _ := http.Post(ts.URL+"/api/v1/pair", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if reuseResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused pair code, got %d", reuseResp.StatusCode)
	}
	reuseResp.Body.Close()

	// 5. Authenticated snapshot succeeds (including ?refresh=1 and agent catalog)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/snapshot?refresh=1", nil)
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	snapResp, err := http.DefaultClient.Do(req)
	if err != nil || snapResp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot failed: %v %v", err, snapResp)
	}
	var snap core.Snapshot
	_ = json.NewDecoder(snapResp.Body).Decode(&snap)
	snapResp.Body.Close()
	if snap.Host.Name != "Lab Mini" {
		t.Fatalf("unexpected host: %+v", snap.Host)
	}
	if len(snap.Agents) != len(eng.Snapshot().Agents) {
		t.Fatalf("incomplete agents catalog in snapshot: %+v", snap.Agents)
	}

	// 5b. Directory listing endpoint works for authenticated devices
	fsReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/fs/list?path="+tmp, nil)
	fsReq.Header.Set("Authorization", "Bearer "+paired.Token)
	fsResp, err := http.DefaultClient.Do(fsReq)
	if err != nil || fsResp.StatusCode != http.StatusOK {
		t.Fatalf("fs/list failed: %v %v", err, fsResp)
	}
	var listing core.DirListing
	_ = json.NewDecoder(fsResp.Body).Decode(&listing)
	fsResp.Body.Close()
	if listing.CurrentPath != tmp {
		t.Fatalf("unexpected current_path: %q want %q", listing.CurrentPath, tmp)
	}

	// 6. Register APNs & Live Activity push tokens
	ptReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/devices/push-tokens",
		strings.NewReader(`{"apns_device_token":"deadbeef01","live_activity_push_token":"cafebabe02"}`))
	ptReq.Header.Set("Authorization", "Bearer "+paired.Token)
	ptResp, err := http.DefaultClient.Do(ptReq)
	if err != nil || ptResp.StatusCode != http.StatusOK {
		t.Fatalf("push token update failed: %v %v", err, ptResp)
	}
	ptResp.Body.Close()

	targets := auth.SnapshotPushTargets()
	if len(targets) != 1 || targets[0].APNSDeviceToken != "deadbeef01" || targets[0].LiveActivityPushToken != "cafebabe02" {
		t.Fatalf("unexpected push targets: %+v", targets)
	}

	// 7. Revoking device immediately invalidates token
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/devices/"+paired.DeviceID, nil)
	delReq.Header.Set("Authorization", "Bearer "+paired.Token)
	delResp, _ := http.DefaultClient.Do(delReq)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on revoke, got %d", delResp.StatusCode)
	}
	delResp.Body.Close()

	req2, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/snapshot", nil)
	req2.Header.Set("Authorization", "Bearer "+paired.Token)
	afterRevoke, _ := http.DefaultClient.Do(req2)
	if afterRevoke.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", afterRevoke.StatusCode)
	}
	afterRevoke.Body.Close()
}

func TestSSEReplayAndLiveEventDelivery(t *testing.T) {
	eng, err := core.NewEngine(core.Options{HostName: "SSE Mini", HookPort: "0", Runner: stubRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	auth, _ := NewAuthStore("")
	code := auth.CreatePairingCode(time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "Test Phone")
	if err != nil {
		t.Fatal(err)
	}

	ev1 := eng.Bus().Publish("thread.status", map[string]string{"status": "running"})
	eng.Bus().Publish("message.delta", map[string]string{"delta": "hello"})

	ts := httptest.NewServer(NewServer(eng, auth))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events?since=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE connect failed: %v %v", err, resp)
	}
	defer resp.Body.Close()

	// Publish one live event while stream is open
	go func() {
		time.Sleep(40 * time.Millisecond)
		eng.Bus().Publish("thread.finished", map[string]string{"id": "th-1"})
	}()

	scanner := bufio.NewScanner(resp.Body)
	var seen []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			seen = append(seen, strings.TrimPrefix(line, "event: "))
			if len(seen) >= 2 {
				cancel()
				break
			}
		}
	}
	_ = ev1
	if len(seen) < 2 || seen[0] != "message.delta" || seen[1] != "thread.finished" {
		t.Fatalf("unexpected SSE events: %v", seen)
	}
}

func TestAPNSDirectClientSignsValidES256JWTAndSendsAlertAndLiveActivity(t *testing.T) {
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(privKey)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	var mu sync.Mutex
	var captured []struct {
		path     string
		pushType string
		topic    string
		authHdr  string
		body     []byte
	}
	mockAPNS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		mu.Lock()
		captured = append(captured, struct {
			path     string
			pushType string
			topic    string
			authHdr  string
			body     []byte
		}{
			path:     r.URL.Path,
			pushType: r.Header.Get("apns-push-type"),
			topic:    r.Header.Get("apns-topic"),
			authHdr:  r.Header.Get("authorization"),
			body:     buf.Bytes(),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer mockAPNS.Close()

	auth, _ := NewAuthStore("")
	cli, err := NewAPNSClient(APNSConfig{
		KeyPEM:     pemBytes,
		KeyID:      "KEY1234567",
		TeamID:     "TEAM123456",
		BundleID:   "com.xiaoxi.mycode",
		BaseURL:    mockAPNS.URL,
		HTTPClient: mockAPNS.Client(),
	}, auth)
	if err != nil {
		t.Fatal(err)
	}

	err = cli.SendApprovalAlert(context.Background(), "tok-device-1", core.Approval{
		ID:       "appr-9",
		ThreadID: "th-9",
		RepoName: "mycode",
		Branch:   "fix/race",
		Provider: "claude",
		Command:  "git push origin fix/race",
	})
	if err != nil {
		t.Fatalf("SendApprovalAlert failed: %v", err)
	}

	err = cli.SendLiveActivityUpdate(context.Background(), "tok-live-1", map[string]any{
		"runningCount":         2,
		"pendingApprovalCount": 1,
	})
	if err != nil {
		t.Fatalf("SendLiveActivityUpdate failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(captured) != 2 {
		t.Fatalf("expected 2 APNs requests, got %d", len(captured))
	}
	if captured[0].pushType != "alert" || captured[0].topic != "com.xiaoxi.mycode" {
		t.Fatalf("unexpected alert headers: %+v", captured[0])
	}
	if captured[1].pushType != "liveactivity" || captured[1].topic != "com.xiaoxi.mycode.push-type.liveactivity" {
		t.Fatalf("unexpected liveactivity headers: %+v", captured[1])
	}

	// Cryptographically verify the ES256 JWT signature (RFC 7515 raw r||s format)
	jwtToken := strings.TrimPrefix(captured[0].authHdr, "bearer ")
	parts := strings.Split(jwtToken, ".")
	if len(parts) != 3 {
		t.Fatalf("invalid JWT format: %q", jwtToken)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		t.Fatalf("expected 64-byte raw ES256 signature, got len=%d err=%v", len(sigBytes), err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	rVal := new(big.Int).SetBytes(sigBytes[:32])
	sVal := new(big.Int).SetBytes(sigBytes[32:])
	if !ecdsa.Verify(&privKey.PublicKey, digest[:], rVal, sVal) {
		t.Fatal("ES256 JWT signature failed cryptographic verification")
	}
}

func TestRePairingSameClientIDDeduplicatesDevice(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "devices.json")
	auth, err := NewAuthStore(storePath)
	if err != nil {
		t.Fatal(err)
	}

	c1 := auth.CreatePairingCode(5 * time.Minute)
	dev1, tok1, err := auth.ExchangePairingCodeForClient(c1, "iPhone 17 Pro", "client-uuid-1")
	if err != nil {
		t.Fatal(err)
	}

	c2 := auth.CreatePairingCode(5 * time.Minute)
	dev2, tok2, err := auth.ExchangePairingCodeForClient(c2, "iPhone 17 Pro", "client-uuid-1")
	if err != nil {
		t.Fatal(err)
	}

	if dev1.ID == dev2.ID {
		t.Fatalf("expected fresh device ID on re-pair")
	}
	if devs := auth.ListDevices(); len(devs) != 1 || devs[0].ID != dev2.ID {
		t.Fatalf("expected deduplicated single device, got %+v", devs)
	}
	if _, err := auth.Authenticate(tok1); err == nil {
		t.Fatalf("expected previous token from same client to be revoked")
	}
	if _, err := auth.Authenticate(tok2); err != nil {
		t.Fatalf("expected new token to authenticate, got %v", err)
	}
}

type imageThreadBackend struct {
	WorkspaceBackend
	thread core.Thread
}

func (b imageThreadBackend) ThreadByID(id string) (core.Thread, error) {
	return b.thread, nil
}

func TestMarkdownImageReferences(t *testing.T) {
	root := t.TempDir()
	images := messageImages(core.Thread{WorktreePath: root}, core.Message{
		Role: "assistant", ImageFiles: []string{filepath.Join(root, "mock.png")},
		Text: "示例\n\n![same](mock.png) and ![same](https://example.test/mock.png)",
	})
	if len(images) != 2 || images[0].Markdown != "![same](mock.png)" || images[1].Markdown != "![same](https://example.test/mock.png)" {
		t.Fatalf("unexpected references: %+v", images)
	}
}

func TestThreadMessageImages(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.png")
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/Z1sAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.png")
	if err := os.WriteFile(path, png, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, png, 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias.png")
	symlinkCreated := os.Symlink(outside, alias) == nil
	auth, err := NewAuthStore(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Test Phone")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(imageThreadBackend{thread: core.Thread{
		ID: "thread", WorktreePath: dir, Messages: []core.Message{
			{ID: "assistant", Role: "assistant", Text: "![Synthetic](fixture.png)\n\n```md\n![Example](ignored.png)\n```"},
			{ID: "user", Role: "user", Text: "Synthetic prompt", ImageFiles: []string{path}},
			{ID: "outside", Role: "assistant", Text: "![Outside](<" + filepath.ToSlash(outside) + ">)"},
			{ID: "symlink", Role: "assistant", Text: "![Alias](alias.png)"},
			{ID: "link", Role: "assistant", Text: "[Preview](fixture.png) [Documentation](https://example.test/docs)"},
		},
	}}, auth)
	request := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, req)
		return recorder
	}

	detail := request("/api/v1/threads/thread", token)
	var thread core.Thread
	if err := json.Unmarshal(detail.Body.Bytes(), &thread); err != nil {
		t.Fatal(err)
	}
	if len(thread.Messages) != 5 {
		t.Fatalf("messages = %+v", thread.Messages)
	}
	for _, index := range []int{0, 1, 4} {
		message := thread.Messages[index]
		if len(message.Images) != 1 {
			t.Fatalf("%s images = %+v", message.ID, message.Images)
		}
		endpoint := "/api/v1/threads/thread/messages/" + message.ID + "/images/" + message.Images[0].ID
		if got := request(endpoint, ""); got.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated status = %d", got.Code)
		}
		got := request(endpoint, token)
		if got.Code != http.StatusOK || got.Header().Get("Content-Type") != "image/png" || !bytes.Equal(got.Body.Bytes(), png) {
			t.Fatalf("image response: status=%d, content type=%q", got.Code, got.Header().Get("Content-Type"))
		}
	}
	if thread.Messages[0].Images[0].Markdown != "![Synthetic](fixture.png)" {
		t.Error("missing original Markdown for inline placement")
	}
	if len(thread.Messages[2].Images) != 0 {
		t.Fatal("absolute reference outside the workspace must not be shared")
	}
	if symlinkCreated {
		images := thread.Messages[3].Images
		if len(images) != 1 {
			t.Fatalf("symlink images = %+v", images)
		}
		if got := request("/api/v1/threads/thread/messages/symlink/images/"+images[0].ID, token); got.Code != http.StatusNotFound {
			t.Fatalf("symlink outside workspace status = %d", got.Code)
		}
	}
	if got := request("/api/v1/threads/thread/messages/assistant/images/other", token); got.Code != http.StatusNotFound {
		t.Fatalf("unknown image status = %d", got.Code)
	}
}

func TestPhoneAttachmentMessage(t *testing.T) {
	root := t.TempDir()
	requests := make(chan agent.RunRequest, 1)
	engine, err := core.NewEngine(core.Options{
		PrefsPath: filepath.Join(root, "prefs.json"),
		Runner:    stubRunner{requests: requests},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	thread, err := engine.CreateThread(t.Context(), core.CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Synthetic Phone")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewServer(engine, auth)
	post := func(suffix, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/threads/"+thread.ID+"/messages"+suffix, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	payload := `{"attached_summary":"[screen.png] · [trace.log]","attachments":[{"name":"screen.png","data":"iVBORw0KGgo="},{"name":"trace.log","data":"c3ludGhldGlj"}]}`
	if res := post("/attachments", "", payload); res.Code != http.StatusUnauthorized {
		t.Fatalf("unpaired upload returned %d", res.Code)
	}
	if res := post("", token, payload); res.Code != http.StatusBadRequest {
		t.Fatalf("legacy endpoint returned %d", res.Code)
	}
	if res := post("/attachments", token, payload+"{}"); res.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON returned %d", res.Code)
	}
	res := post("/attachments", token, payload)
	if res.Code != http.StatusAccepted {
		t.Fatalf("upload returned %d: %s", res.Code, res.Body.String())
	}
	var msg core.Message
	if err := json.Unmarshal(res.Body.Bytes(), &msg); err != nil || msg.Text != "" || msg.AttachedSummary != "[screen.png] · [trace.log]" {
		t.Fatalf("unexpected attachment-only user turn: %+v, %v", msg, err)
	}
	detail := httptest.NewRecorder()
	detailReq := httptest.NewRequest(http.MethodGet, "/api/v1/threads/"+thread.ID, nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(detail, detailReq)
	var transcript core.Thread
	if err := json.Unmarshal(detail.Body.Bytes(), &transcript); err != nil || len(transcript.Messages) == 0 || len(transcript.Messages[0].Images) != 1 {
		t.Fatalf("expected uploaded image in the transcript: %s", detail.Body)
	}

	select {
	case req := <-requests:
		if len(req.Images) != 1 || len(req.Files) != 1 || !strings.Contains(req.Prompt, req.Files[0]) {
			t.Fatalf("runner did not receive attachments: %+v", req)
		}
		if data, err := os.ReadFile(req.Files[0]); err != nil || string(data) != "synthetic" {
			t.Fatalf("runner attachment contents: %q, %v", data, err)
		}
	default:
		t.Fatal("runner did not receive a turn")
	}
}

type imageResponse struct {
	*httptest.ResponseRecorder
	largestWrite int
}

func (w *imageResponse) Write(data []byte) (int, error) {
	w.largestWrite = max(w.largestWrite, len(data))
	return w.ResponseRecorder.Write(data)
}

func TestMessageImageStreamsBoundedChunks(t *testing.T) {
	dir := t.TempDir()
	data := make([]byte, 256<<10)
	copy(data, "\x89PNG\r\n\x1a\n")
	if err := os.WriteFile(filepath.Join(dir, "preview.png"), data, 0600); err != nil {
		t.Fatal(err)
	}
	response := &imageResponse{ResponseRecorder: httptest.NewRecorder()}
	if !serveMessageImage(response, messageImage{root: dir, path: "preview.png"}) {
		t.Fatal("image was not served")
	}
	if response.largestWrite > 32<<10 || !bytes.Equal(response.Body.Bytes(), data) {
		t.Fatalf("largest write = %d bytes, received %d bytes", response.largestWrite, response.Body.Len())
	}
}

func TestLoadKeepsNewestPairingPerKnownClient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	var records []PairedDevice
	for i, client := range []string{"a", "", "b", "", "a", "a"} {
		id := string(rune('a' + i))
		records = append(records, PairedDevice{ID: id, ClientID: client, Name: "Synthetic Phone",
			TokenHash: hashToken(id), PairedAt: time.Unix(int64(i), 0)})
	}
	records[0], records[5] = records[5], records[0]
	raw, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewAuthStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "e"} {
		if _, err := store.Authenticate(id); err == nil {
			t.Fatalf("superseded token %s accepted", id)
		}
	}
	for _, id := range []string{"b", "c", "d", "f"} {
		if _, err := store.Authenticate(id); err != nil {
			t.Fatalf("expected valid token %s", id)
		}
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &records); err != nil || len(records) != 4 {
		t.Fatalf("persisted records = %d, err = %v", len(records), err)
	}
}

func TestFailedPairingWritePreservesPreviousAuthorization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	store, err := NewAuthStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pair := func() (PairedDevice, string, error) {
		return store.ExchangePairingCodeForClient(store.CreatePairingCode(time.Minute), "Synthetic Phone", "client-a")
	}
	first, token, err := pair()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pair(); err == nil {
		t.Fatal("reported success without persisting replacement")
	}
	if dev, err := store.Authenticate(token); err != nil || dev.ID != first.ID {
		t.Fatal("lost original pairing after failed replacement")
	}
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+first.ID, nil)
	req.SetPathValue("id", first.ID)
	rec := httptest.NewRecorder()
	server := &Server{auth: store}
	server.handleRevokeDevice(rec, req, first)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("revocation returned %d on storage failure", rec.Code)
	}
	if _, err := store.Authenticate(token); err != nil {
		t.Fatal("in-memory state diverged from disk")
	}
}
