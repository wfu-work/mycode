package agent

import (
	"bytes"
	"net/http"
	"testing"
)

func TestHookServerAuthentication(t *testing.T) {
	gotCh := make(chan HookEvent, 4)
	hs, err := StartHookServer("0", func(ev HookEvent) {
		gotCh <- ev
	})
	if err != nil {
		t.Fatalf("StartHookServer: %v", err)
	}
	defer hs.Close()

	body := `{"event":"Stop"}`

	// 1. Unauthenticated POST without capability path token or header must be rejected.
	resp, err := http.Post(hs.BaseURL()+"/hook/th-unauth", "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("post unauth: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated hook POST, got %d", resp.StatusCode)
	}

	// 2. Wrong path token must be rejected.
	respBad, err := http.Post(hs.BaseURL()+"/hook/wrong-token/th-unauth", "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("post bad token: %v", err)
	}
	_ = respBad.Body.Close()
	if respBad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong path token, got %d", respBad.StatusCode)
	}

	// 3. Capability ThreadURL authenticates and preserves clean threadID.
	respCap, err := http.Post(hs.ThreadURL("th-cap"), "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("post ThreadURL: %v", err)
	}
	_ = respCap.Body.Close()
	if respCap.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for ThreadURL, got %d", respCap.StatusCode)
	}
	ev1 := <-gotCh
	if ev1.ThreadID != "th-cap" || ev1.EventName != "Stop" {
		t.Fatalf("unexpected ev1: %+v", ev1)
	}

	// 4. Bearer header authentication against /hook/<threadID> also succeeds.
	req, _ := http.NewRequest(http.MethodPost, hs.BaseURL()+"/hook/th-hdr", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+hs.AuthToken())
	respHdr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post bearer: %v", err)
	}
	_ = respHdr.Body.Close()
	if respHdr.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for bearer auth, got %d", respHdr.StatusCode)
	}
	ev2 := <-gotCh
	if ev2.ThreadID != "th-hdr" || ev2.EventName != "Stop" {
		t.Fatalf("unexpected ev2: %+v", ev2)
	}
}
