package agent

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TextStream assembles append-only deltas and keeps activity outside interrupted prose.
type TextStream struct {
	lastID string
}

func (s *TextStream) Append(text string, ev Event, count int, activity func(int) (string, *int)) string {
	if ev.Text == "" {
		return text
	}
	previousID := s.lastID
	s.lastID = ev.TextID
	if count == 0 || text == "" || strings.HasSuffix(text, "\n") || strings.HasPrefix(ev.Text, "\n") {
		return text + ev.Text
	}

	first := count
	statusOnly := true
	for first > 0 {
		kind, offset := activity(first - 1)
		if *offset != len(text) {
			break
		}
		statusOnly = statusOnly && kind == "status"
		first--
	}
	if first == count || strings.TrimSpace(text) == "" {
		return text + ev.Text
	}

	// A hook or parallel command can arrive between two deltas of one message.
	// Without message IDs, only join a word interrupted by status updates.
	continues := previousID != "" && previousID == ev.TextID
	if previousID == "" && ev.TextID == "" && statusOnly {
		left, _ := utf8.DecodeLastRuneInString(text)
		right, _ := utf8.DecodeRuneInString(ev.Text)
		continues = unicode.IsLetter(left) && unicode.IsLetter(right)
	}
	if !continues {
		return text + "\n\n" + ev.Text
	}

	// Move the whole interruption before the paragraph so the Markdown renderer
	// and saved history both see one uninterrupted span.
	start := max(0, strings.LastIndex(text, "\n\n"))
	if first > 0 {
		_, previous := activity(first - 1)
		start = max(start, *previous)
	}
	for i := first; i < count; i++ {
		_, offset := activity(i)
		*offset = start
	}
	return text + ev.Text
}

type textBlock struct {
	id   string
	text string
	end  int
}

// TextBlocks assembles provider text blocks that can be corrected by a final snapshot.
type TextBlocks []textBlock

func (b *TextBlocks) Apply(current string, ev Event) string {
	index, found := slices.BinarySearchFunc(*b, ev.BlockID, compareTextBlockID)
	if !ev.ReplaceBlock && found && index == len(*b)-1 && (*b)[index].text != "" {
		(*b)[index].text += ev.Text
		current += ev.Text
		(*b)[index].end = len(current)
		return current
	}
	if !found {
		*b = slices.Insert(*b, index, textBlock{id: ev.BlockID, text: ev.Text})
	} else if ev.ReplaceBlock {
		(*b)[index].text = ev.Text
	} else {
		(*b)[index].text += ev.Text
	}

	var text strings.Builder
	endsInNewline := false
	for i := range *b {
		block := &(*b)[i]
		if block.text != "" {
			if text.Len() > 0 && !endsInNewline && !strings.HasPrefix(block.text, "\n") {
				text.WriteString("\n\n")
			}
			text.WriteString(block.text)
			endsInNewline = strings.HasSuffix(block.text, "\n")
		}
		block.end = text.Len()
	}
	return text.String()
}

func (b TextBlocks) LastID() string {
	if len(b) == 0 {
		return ""
	}
	return b[len(b)-1].id
}

// EndAt finds the latest text boundary at a content position. A Pi snapshot
// may supply a block after later ones arrived, so use provider position here.
func (b TextBlocks) EndAt(id string) int {
	i, found := slices.BinarySearchFunc(b, id, compareTextBlockID)
	if found {
		return b[i].end
	}
	if i > 0 {
		return b[i-1].end
	}
	return 0
}

func compareTextBlockID(block textBlock, id string) int {
	return strings.Compare(block.id, id)
}
