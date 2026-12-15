// Package plugins coordinates view request lifetimes on the UI thread.
package plugins

// Ticket identifies one particular fetch, even across invalidations that
// reuse a scope and a manifest revision.
type Ticket struct {
	scope    string
	revision int64
}

type Loads struct {
	current map[string]*Ticket
}

// Begin returns nil for a request already in flight or loaded.
func (l *Loads) Begin(scope string, revision int64) *Ticket {
	if t := l.current[scope]; t != nil && t.revision == revision {
		return nil
	}
	if l.current == nil {
		l.current = make(map[string]*Ticket)
	}
	t := &Ticket{scope: scope, revision: revision}
	l.current[scope] = t
	return t
}

func (l *Loads) Current(t *Ticket) bool  { return t != nil && l.current[t.scope] == t }
func (l *Loads) Invalidate(scope string) { delete(l.current, scope) }
func (l *Loads) InvalidateMatching(match func(string) bool) {
	for key := range l.current {
		if match(key) {
			delete(l.current, key)
		}
	}
}
func (l *Loads) Reset() { l.current = nil }
