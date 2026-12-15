// Package diff holds immutable turn diffs independently of the editor and UI.
package diff

import (
	"bytes"
	"compress/flate"
	"io"
)

// Snapshot keeps the original pair together so a later working tree change
// can release all rendering and syntax caches.
type Snapshot struct {
	data       []byte
	split      int
	compressed bool
}

func (s *Snapshot) Size() int { return len(s.data) }

// Encoder reuses the compression tables within a single batch of files.
// Each snapshot owns its bytes, including after the encoder is reset.
type Encoder struct{ writer *flate.Writer }

func (e *Encoder) Capture(old, next string) *Snapshot {
	s := &Snapshot{split: len(old)}
	size := len(old) + len(next)
	if size >= 4096 {
		var buf bytes.Buffer
		if e.writer == nil {
			e.writer, _ = flate.NewWriter(&buf, flate.BestSpeed)
		} else {
			e.writer.Reset(&buf)
		}
		_, first := io.WriteString(e.writer, old)
		_, second := io.WriteString(e.writer, next)
		if err := e.writer.Close(); err == nil && first == nil && second == nil && buf.Len() < size {
			s.data = buf.Bytes()
			s.compressed = true
			return s
		}
	}
	s.data = append(make([]byte, 0, size), old...)
	s.data = append(s.data, next...)
	return s
}

func (s *Snapshot) Restore() (old, next string, ok bool) {
	if s == nil {
		return "", "", false
	}
	data := s.data
	if s.compressed {
		r := flate.NewReader(bytes.NewReader(data))
		defer r.Close()
		var err error
		if data, err = io.ReadAll(r); err != nil {
			return "", "", false
		}
	}
	if s.split < 0 || s.split > len(data) {
		return "", "", false
	}
	return string(data[:s.split]), string(data[s.split:]), true
}
