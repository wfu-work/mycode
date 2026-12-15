package plugins

import "testing"

func TestLateResponses(t *testing.T) {
	var l Loads
	old, other := l.Begin("page", 0), l.Begin("sidebar", 0)
	if l.Begin("page", 0) != nil || !l.Current(old) {
		t.Fatal("duplicate fetch")
	}
	current := l.Begin("page", 1)
	if l.Current(old) || !l.Current(current) {
		t.Fatal("manifest replacement")
	}
	l.InvalidateMatching(func(s string) bool { return s == "page" })
	retry := l.Begin("page", 1)
	if l.Current(current) || !l.Current(other) || !l.Current(retry) {
		t.Fatal("scoped retry")
	}
	l.Reset()
	if l.Current(other) || l.Current(retry) {
		t.Fatal("manager detached")
	}
}
