package process

import (
	"sync"
)

// SleepInhibitor prevents system idle sleep while active (for example while
// local coding agents are executing long turns). Safe for concurrent use.
type SleepInhibitor struct {
	mu      sync.Mutex
	active  bool
	stopFn  func()
	startFn func() (func(), error)
}

// NewSleepInhibitor creates a platform-native zero-CGO sleep inhibitor.
func NewSleepInhibitor() *SleepInhibitor {
	return &SleepInhibitor{
		startFn: startPlatformSleepInhibitor,
	}
}

// NewSleepInhibitorWithHook constructs a SleepInhibitor with a custom
// start/stop hook for deterministic unit tests.
func NewSleepInhibitorWithHook(startFn func() (func(), error)) *SleepInhibitor {
	return &SleepInhibitor{startFn: startFn}
}

// SetActive engages or releases the sleep assertion idempotently.
func (s *SleepInhibitor) SetActive(on bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if on == s.active {
		return
	}
	if !on {
		if s.stopFn != nil {
			s.stopFn()
			s.stopFn = nil
		}
		s.active = false
		return
	}
	fn := s.startFn
	if fn == nil {
		fn = startPlatformSleepInhibitor
	}
	stop, err := fn()
	if err != nil {
		return
	}
	s.stopFn = stop
	s.active = true
}

// Active reports whether the inhibitor currently holds a sleep assertion.
func (s *SleepInhibitor) Active() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// Close releases any held sleep assertion.
func (s *SleepInhibitor) Close() {
	s.SetActive(false)
}
