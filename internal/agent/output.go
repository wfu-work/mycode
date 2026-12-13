package agent

import "strings"

// Only completed commands carry the optional expanded output. Bound memory
// per command and keep the tail moving even after the full buffer fills.
const maxCommandOutput = 256 << 10

type commandBuffer struct {
	full    strings.Builder
	preview string
	clipped bool
}

func (b *commandBuffer) append(delta string) {
	b.preview = clipBlock(b.preview+delta, 6000)
	if b.clipped {
		return
	}
	if b.full.Len()+len(delta) > maxCommandOutput {
		b.full.Reset()
		b.clipped = true
		return
	}
	b.full.WriteString(delta)
}

func (b *commandBuffer) output() string {
	if b.clipped {
		return b.preview
	}
	return b.full.String()
}

func commandOutput(output string) (string, string) {
	normalized := normalizeBlock(output)
	preview := clipBlock(normalized, 6000)
	if len(output) <= maxCommandOutput && preview != normalized {
		return preview, output
	}
	return preview, ""
}
