package core

import (
	"fmt"
	"testing"
)

// Both a small and a large live session should allocate for the requested
// page, independently of the number of earlier resident messages.
func BenchmarkThreadPage(b *testing.B) {
	for _, n := range []int{100, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			th := &Thread{ID: "live", Messages: make([]Message, n)}
			for i := range th.Messages {
				th.Messages[i] = Message{ID: fmt.Sprintf("m-%d", i), Role: "assistant", Text: "live reply", Tools: []ToolCall{{ID: "t", Kind: "command"}}}
			}
			e := &Engine{threads: []*Thread{th}}
			b.ReportAllocs()
			for b.Loop() {
				page, err := e.ThreadPage(b.Context(), "live", 25, "")
				if err != nil || len(page.Messages) != 25 || page.TotalMessages != n || page.Messages[0].ID != th.Messages[n-25].ID {
					b.Fatal("incorrect page", err)
				}
			}
		})
	}
}
