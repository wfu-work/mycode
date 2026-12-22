package mycodeui

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash"
	"time"

	"mycode/internal/config"
)

// Stamps are process-local and detached from the mutable message. Never keep
// references to tool output or nested fields after comparing a row.
type rowStamp struct {
	id   string
	hash [sha256.Size]byte
}

// One digester per reader or serial writer. Use the same canonical projection
// at import, commit and close. Only the input to SHA-256 changes, never the
// SQLite payload. Rich rows retain the full JSON encoding.
type rowDigester struct {
	buf     []byte
	hash    hash.Hash
	encoder *json.Encoder
	sum     [sha256.Size]byte
}

func (d *rowDigester) stamp(m *config.SavedMessage) rowStamp {
	if d.hash == nil {
		d.hash = sha256.New()
		d.encoder = json.NewEncoder(d.hash)
	}
	d.hash.Reset()
	if len(m.ImageAttachments) == 0 && len(m.Queue) == 0 && len(m.ReasoningSteps) == 0 && len(m.Plan) == 0 &&
		m.Usage == nil && len(m.UsageSteps) == 0 && len(m.Questions) == 0 &&
		len(m.Approvals) == 0 && len(m.ChangedFiles) == 0 && len(m.CI) == 0 &&
		m.CreatedPR == nil && m.BackgroundRun == nil && m.Recovery == nil &&
		m.StartedAt.Location() == time.UTC && m.SentAt.Location() == time.UTC && m.FinishedAt.Location() == time.UTC {
		d.writeTextAndTools(m)
	} else if err := d.encoder.Encode(m); err != nil {
		return rowStamp{}
	}
	d.hash.Sum(d.sum[:0])
	return rowStamp{id: m.ID, hash: d.sum}
}

func (d *rowDigester) matches(r rowStamp, m *config.SavedMessage) bool {
	return r.id == m.ID && r.hash != ([sha256.Size]byte{}) && r == d.stamp(m)
}

func (d *rowDigester) flush() {
	d.hash.Write(d.buf)
	clear(d.buf)
	d.buf = d.buf[:0]
}

func (d *rowDigester) strings(fields ...string) {
	// Historical tool results can be much larger than the current export
	// limit. Feed them in pieces without allocating another payload-sized buffer.
	const chunk = 16 << 10
	for _, s := range fields {
		d.buf = binary.AppendUvarint(d.buf, uint64(len(s)))
		for len(s) >= chunk {
			d.buf = append(d.buf, s[:chunk]...)
			d.flush()
			s = s[chunk:]
		}
		d.buf = append(d.buf, s...)
		if len(d.buf) >= chunk {
			d.flush()
		}
	}
}

func (d *rowDigester) flag(v bool) {
	if v {
		d.buf = append(d.buf, 1)
	} else {
		d.buf = append(d.buf, 0)
	}
}

// The leading zero separates this representation from JSON. Strings and
// lists have explicit lengths, so arbitrary text (including NUL) is safe.
// ID is already compared independently in rowStamp.
func (d *rowDigester) writeTextAndTools(m *config.SavedMessage) {
	d.buf = append(d.buf[:0], 0)
	d.flag(m.IsUser)
	d.flag(m.AutoHandoff)
	d.flag(m.TimelineRecorded)
	d.strings(m.Text, m.Execution.ID, m.Execution.Provider, m.Execution.Model, m.Execution.RetryOf,
		m.HandoffFrom, m.HandoffTo, m.Outcome, m.WorkDuration, m.ReasoningDuration)
	for _, t := range [...]time.Time{m.StartedAt, m.SentAt, m.FinishedAt} {
		d.flag(!t.IsZero())
		if t.IsZero() {
			continue
		}
		d.buf = binary.AppendVarint(d.buf, t.Unix())
		d.buf = binary.AppendUvarint(d.buf, uint64(t.Nanosecond()))
	}
	d.buf = binary.AppendUvarint(d.buf, uint64(len(m.Tools)))
	for i := range m.Tools {
		t := &m.Tools[i]
		d.strings(t.ID, t.ParentID, t.Kind, t.Action, t.Target, t.Summary, t.Command,
			t.Label, t.HookName, t.Meta, t.Detail, t.Approval)
		d.strings(t.StagePlan)
		d.flag(t.PublicSummary)
		d.flag(t.Retry)
		d.flag(t.Failed)
		d.buf = binary.AppendVarint(d.buf, int64(t.TextOffset))
		d.flag(t.ExitCode != nil)
		if t.ExitCode != nil {
			d.buf = binary.AppendVarint(d.buf, int64(*t.ExitCode))
		}
		d.buf = binary.AppendUvarint(d.buf, uint64(len(t.Images)))
		d.strings(t.Images...)
		d.flag(t.Browser != nil)
		if b := t.Browser; b != nil {
			d.strings(b.Title, b.Action, b.Scope, b.Frame)
			d.flag(b.Paused)
		}
	}
	d.flush()
}
