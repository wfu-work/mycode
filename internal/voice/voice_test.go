package voice

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestNormalizeSpeechLocale(t *testing.T) {
	cases := []struct {
		voiceLang string
		uiLocale  string
		want      string
	}{
		{"auto", "zh-Hans", "zh-CN"},
		{"auto", "zh-Hant", "zh-TW"},
		{"auto", "en", "en-US"},
		{"auto", "ja", "ja-JP"},
		{"en-US", "zh-Hans", "en-US"},
		{"zh-CN", "en", "zh-CN"},
		{"", "", "zh-CN"},
	}
	for _, tc := range cases {
		if got := NormalizeSpeechLocale(tc.voiceLang, tc.uiLocale); got != tc.want {
			t.Errorf("NormalizeSpeechLocale(%q, %q) = %q, want %q", tc.voiceLang, tc.uiLocale, got, tc.want)
		}
	}
}

func TestMergeTranscript(t *testing.T) {
	cases := []struct {
		base   string
		spoken string
		want   string
	}{
		{"", "帮我检查一下登录超时问题", "帮我检查一下登录超时问题"},
		{"请查看", "这个文件的改动", "请查看这个文件的改动"},
		{"Check", "auth timeout", "Check auth timeout"},
		{"Check ", "auth timeout", "Check auth timeout"},
		{"请分析", "auth timeout", "请分析auth timeout"},
		{"fix bug", "   ", "fix bug"},
	}
	for _, tc := range cases {
		if got := MergeTranscript(tc.base, tc.spoken); got != tc.want {
			t.Errorf("MergeTranscript(%q, %q) = %q, want %q", tc.base, tc.spoken, got, tc.want)
		}
	}
}

func TestHelperRecognizerStreamsEventsAndStopsGracefully(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	helperPath := filepath.Join(t.TempDir(), "fake-speech-helper")
	script := `#!/bin/sh
echo '{"type":"ready","on_device":true,"locale":"zh-CN"}'
echo '{"type":"level","rms":0.42}'
echo '{"type":"partial","text":"帮我分析"}'
echo '{"type":"partial","text":"帮我分析这个项目"}'
read line
echo '{"type":"final","text":"帮我分析这个项目的架构"}'
`
	if err := os.WriteFile(helperPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	rec := &HelperRecognizer{HelperPath: helperPath}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := rec.Start(ctx, StartOptions{Locale: "zh-CN"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	var got []Event
	stopped := false
	for ev := range sess.Events() {
		got = append(got, ev)
		if ev.Kind == EventPartial && ev.Text == "帮我分析这个项目" && !stopped {
			stopped = true
			if err := sess.Stop(); err != nil {
				t.Fatalf("Stop: %v", err)
			}
		}
	}

	if len(got) < 5 {
		t.Fatalf("expected >= 5 events, got %+v", got)
	}
	if got[0].Kind != EventReady || !got[0].OnDevice {
		t.Fatalf("unexpected ready event: %+v", got[0])
	}
	if got[1].Kind != EventLevel || got[1].Level < 0.4 {
		t.Fatalf("unexpected level event: %+v", got[1])
	}
	last := got[len(got)-1]
	if last.Kind != EventFinal || last.Text != "帮我分析这个项目的架构" {
		t.Fatalf("unexpected final event: %+v", last)
	}
}
