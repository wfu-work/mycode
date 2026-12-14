// Package voice provides a pure-Go (zero-CGO) streaming speech-to-text
// abstraction for MyCode's desktop composer. On macOS it drives the bundled
// native mycode-speech-helper (AVFoundation + Speech.framework) over stdin/stdout
// JSON Lines, keeping the Go binary 100% CGO_ENABLED=0.
package voice

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// EventKind identifies a streaming event emitted by a live voice recognition session.
type EventKind string

const (
	EventReady   EventKind = "ready"
	EventLevel   EventKind = "level"
	EventPartial EventKind = "partial"
	EventFinal   EventKind = "final"
	EventError   EventKind = "error"
)

// Error codes emitted by the native speech helper for tailored UX guidance.
const (
	ErrCodeMicDenied     = "mic_denied"
	ErrCodeSpeechDenied  = "speech_denied"
	ErrCodeNotAvailable  = "not_available"
	ErrCodeNoMic         = "no_mic"
	ErrCodeAudioError    = "audio_error"
	ErrCodeHelperMissing = "helper_missing"
	ErrCodeUnsupportedOS = "unsupported_os"
)

// Event carries one update from an active voice recognition session.
type Event struct {
	Kind     EventKind `json:"type"`
	Text     string    `json:"text,omitempty"`
	Level    float32   `json:"rms,omitempty"`
	Code     string    `json:"code,omitempty"`
	Message  string    `json:"message,omitempty"`
	OnDevice bool      `json:"on_device,omitempty"`
	Locale   string    `json:"locale,omitempty"`
}

// StartOptions configures a single dictation session.
type StartOptions struct {
	Locale         string // BCP-47 speech locale (e.g. "zh-CN", "en-US")
	PreferOnDevice bool
}

// Session represents one active dictation run.
type Session interface {
	Events() <-chan Event
	Stop() error
	Cancel() error
}

// Recognizer creates streaming voice recognition sessions.
type Recognizer interface {
	Start(ctx context.Context, opts StartOptions) (Session, error)
}

// NormalizeSpeechLocale resolves a user voice preference ("auto", "zh-CN", "en-US", ...)
// and the active MyCode UI locale into a macOS Speech.framework locale identifier.
func NormalizeSpeechLocale(voiceLang, uiLocale string) string {
	v := strings.TrimSpace(voiceLang)
	if v != "" && !strings.EqualFold(v, "auto") {
		return canonicalSpeechLocale(v)
	}
	return canonicalSpeechLocale(uiLocale)
}

func canonicalSpeechLocale(raw string) string {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), "_", "-"))
	switch {
	case strings.HasPrefix(norm, "zh-hant"), strings.HasPrefix(norm, "zh-tw"), strings.HasPrefix(norm, "zh-hk"):
		return "zh-TW"
	case strings.HasPrefix(norm, "zh"):
		return "zh-CN"
	case strings.HasPrefix(norm, "ja"):
		return "ja-JP"
	case strings.HasPrefix(norm, "ko"):
		return "ko-KR"
	case strings.HasPrefix(norm, "de"):
		return "de-DE"
	case strings.HasPrefix(norm, "es"):
		return "es-ES"
	case strings.HasPrefix(norm, "fr"):
		return "fr-FR"
	case strings.HasPrefix(norm, "en"):
		return "en-US"
	default:
		return "zh-CN"
	}
}

// MergeTranscript stitches spoken text cleanly onto an existing composer draft
// without losing user text or injecting awkward spaces between CJK characters.
func MergeTranscript(baseDraft, spoken string) string {
	spoken = strings.TrimSpace(spoken)
	if spoken == "" {
		return baseDraft
	}
	if baseDraft == "" {
		return spoken
	}
	lastRune, _ := utf8.DecodeLastRuneInString(baseDraft)
	firstRune, _ := utf8.DecodeRuneInString(spoken)
	if unicode.IsSpace(lastRune) || unicode.IsSpace(firstRune) {
		return baseDraft + spoken
	}
	if isCJKOrWidePunct(lastRune) || isCJKOrWidePunct(firstRune) {
		return baseDraft + spoken
	}
	return baseDraft + " " + spoken
}

func isCJKOrWidePunct(r rune) bool {
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
		return true
	}
	switch r {
	case '，', '。', '！', '？', '；', '：', '、', '（', '）', '【', '】', '《', '》', '“', '”':
		return true
	}
	return false
}

// HelperRecognizer launches the bundled native mycode-speech-helper binary via os/exec.
type HelperRecognizer struct {
	HelperPath string
}

// DefaultRecognizer returns the platform default pure-Go voice recognizer.
func DefaultRecognizer() *HelperRecognizer {
	return &HelperRecognizer{}
}

// ResolveHelperPath locates the bundled mycode-speech-helper executable.
func (r *HelperRecognizer) ResolveHelperPath() (string, error) {
	if r != nil && strings.TrimSpace(r.HelperPath) != "" {
		if st, err := os.Stat(r.HelperPath); err == nil && !st.IsDir() {
			return r.HelperPath, nil
		}
		return "", fmt.Errorf("speech helper not found at %s", r.HelperPath)
	}
	const helperName = "mycode-speech-helper"
	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, helperName),
			filepath.Join(exeDir, "..", "Resources", helperName),
		)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates,
			filepath.Join(wd, "build", helperName),
			filepath.Join(wd, "build", "MyCode.app", "Contents", "MacOS", helperName),
		)
	}
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	if p, err := exec.LookPath(helperName); err == nil && p != "" {
		return p, nil
	}
	return "", errors.New("mycode-speech-helper executable not found")
}

// Start spawns mycode-speech-helper and streams live audio-level & transcript events.
func (r *HelperRecognizer) Start(ctx context.Context, opts StartOptions) (Session, error) {
	if runtime.GOOS != "darwin" && (r == nil || strings.TrimSpace(r.HelperPath) == "") {
		return nil, &CodedError{Code: ErrCodeUnsupportedOS, Message: "Native voice input is currently supported on macOS"}
	}
	helperPath, err := r.ResolveHelperPath()
	if err != nil {
		return nil, &CodedError{Code: ErrCodeHelperMissing, Message: err.Error()}
	}
	locale := canonicalSpeechLocale(opts.Locale)
	args := []string{"--locale", locale}
	if opts.PreferOnDevice {
		args = append(args, "--on-device")
	}

	runCtx, cancelCtx := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, helperPath, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancelCtx()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		cancelCtx()
		return nil, err
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		cancelCtx()
		return nil, err
	}

	s := &execSession{
		cmd:       cmd,
		stdin:     stdin,
		cancelCtx: cancelCtx,
		events:    make(chan Event, 32),
	}
	go s.readLoop(stdout)
	return s, nil
}

// CodedError represents a structured voice startup failure with a stable error code.
type CodedError struct {
	Code    string
	Message string
}

func (e *CodedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

type execSession struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	cancelCtx context.CancelFunc
	events    chan Event

	mu      sync.Mutex
	stopped bool
}

func (s *execSession) Events() <-chan Event {
	return s.events
}

func (s *execSession) readLoop(stdout io.ReadCloser) {
	defer close(s.events)
	defer func() {
		_ = s.cmd.Wait()
		s.cancelCtx()
	}()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.Kind == "" {
			continue
		}
		s.events <- ev
	}
}

func (s *execSession) sendCmd(cmdName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil
	}
	s.stopped = true
	if s.stdin != nil {
		_, err := io.WriteString(s.stdin, fmt.Sprintf(`{"cmd":%q}`+"\n", cmdName))
		_ = s.stdin.Close()
		return err
	}
	return nil
}

func (s *execSession) Stop() error {
	return s.sendCmd("stop")
}

func (s *execSession) Cancel() error {
	err := s.sendCmd("cancel")
	s.cancelCtx()
	return err
}
