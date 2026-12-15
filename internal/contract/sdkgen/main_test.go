package main

import (
	"bytes"
	"os"
	"testing"
)

func TestPublishedSDKMatchesWireContracts(t *testing.T) {
	for _, m := range mirrors {
		t.Run(m.target, func(t *testing.T) {
			want, err := m.render()
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(m.output())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(want, bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n"))) {
				t.Fatalf("%s differs from %s, run go generate ./internal/contract/...", m.target, m.source)
			}
		})
	}
}
