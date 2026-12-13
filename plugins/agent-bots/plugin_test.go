package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestAgentBotsTopicRotationGroupRoomMentionHopsAndPASS(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	mgr := newBotManager()
	mgr.nowFn = func() time.Time { return now }

	// 1. Create custom persona bot.
	custom, err := mgr.CreateBot(BotPersona{
		Name:         "DBA Expert",
		Handle:       "dba",
		Provider:     "codex",
		SystemPrompt: "Optimize SQLite WAL queries.",
	})
	if err != nil || custom.Handle != "dba" {
		t.Fatalf("CreateBot: %+v (%v)", custom, err)
	}

	// 2. 1-on-1 context rotation after 24h idle + searchable archive.
	rotated, seq, err := mgr.RecordBotTurn(custom.ID, "Analyze slow query on sessions table", "Add composite index")
	if err != nil || rotated || seq != 1 {
		t.Fatalf("first turn: rotated=%v seq=%d err=%v", rotated, seq, err)
	}
	now = now.Add(25 * time.Hour)
	rotated, seq, err = mgr.RecordBotTurn(custom.ID, "Check vacuum schedule", "Run pragma optimize")
	if err != nil || !rotated || seq != 2 {
		t.Fatalf("expected rotation after 25h idle, got rotated=%v seq=%d err=%v", rotated, seq, err)
	}
	hits := mgr.SearchArchivedTranscripts(custom.ID, "slow query")
	if len(hits) != 1 || hits[0].Reason != "idle_timeout_24h" {
		t.Fatalf("expected archived transcript hit, got %+v", hits)
	}

	// 3. Group room enforces 2..6 members.
	if _, err := mgr.CreateRoom("too-small", []string{"architect"}); err == nil {
		t.Fatal("expected error for <2 members")
	}
	room, err := mgr.CreateRoom("Arch Council", []string{"architect", "security", "frontend"})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// 4. Test @mention chaining, PASS silent suppression, and MAX_BOT_HOPS anti-loop cutoff!
	mgr.maxBotHops = 3
	mgr.responderFn = func(_ context.Context, bot BotPersona, _ string) (string, error) {
		switch bot.Handle {
		case "architect":
			return "Looks solid; @security please inspect auth, @frontend can skip.", nil
		case "security":
			// Ping-pong back to @architect to prove MAX_BOT_HOPS stops infinite recursion.
			return "Auth is clean, handing back to @architect.", nil
		case "frontend":
			return "PASS", nil
		default:
			return "PASS", nil
		}
	}

	msgs, err := mgr.PostRoomMessage(context.Background(), room.ID, "@architect review our new Noise handshake")
	if err != nil {
		t.Fatalf("PostRoomMessage: %v", err)
	}
	// Hop 1: architect -> mentions security & frontend (hop 2) -> security replies & mentions architect (hop 3);
	// frontend returns PASS (suppressed, zero message emitted, passCount incremented);
	// architect at hop 3 cannot trigger hop 4 because maxBotHops=3!
	if len(msgs) != 3 {
		t.Fatalf("expected 3 delivered messages bounded by maxBotHops=3 (with frontend PASS suppressed), got %d: %+v", len(msgs), msgs)
	}
	for _, m := range msgs {
		if m.Sender == "frontend" {
			t.Fatalf("PASS reply from frontend should have been suppressed")
		}
		if m.Hop > 3 {
			t.Fatalf("exceeded maxBotHops=3: %+v", m)
		}
	}
	rooms := mgr.ListRooms()
	if rooms[0].PassCount != 1 {
		t.Fatalf("expected PassCount=1, got %d", rooms[0].PassCount)
	}

	// 5. PipeHarness: @bot mention search/resolve, /bot command, and Arc SDUI compliance.
	h := plugintest.StartPipeHarness(t, "mycode-agent-bots", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, mgr)
		s.OnInit(nil)
		return s
	})

	var mentionRes sidecar.MentionSearchResponse
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "bot", Query: "sec"}, &mentionRes); err != nil {
		t.Fatalf("composer.mention_search: %v", err)
	}
	if len(mentionRes.Items) != 1 || mentionRes.Items[0].Token != "@bot:security" {
		t.Fatalf("unexpected @bot mention search: %+v", mentionRes.Items)
	}

	var cmdRes sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{
		Name: "bot",
		Args: "architect audit module boundaries",
	}, &cmdRes); err != nil {
		t.Fatalf("composer.invoke_command /bot: %v", err)
	}
	if !cmdRes.Handled || !strings.Contains(cmdRes.Prompt, "System Architect") {
		t.Fatalf("unexpected /bot prompt injection: %+v", cmdRes)
	}

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:bots_panel", Kind: "inspector", PanelID: "bots_panel"})
}
