package main

import (
	"strconv"
	"strings"
)

// Pure-Go bounds-checked Protobuf wire decoder for Antigravity local SQLite
// `gen_metadata` records (zero external dependencies, zero CGO).

var protoStaticModels = map[uint64]string{
	235: "MODEL_CHAT_20706",
	246: "gemini-2.5-pro",
	269: "MODEL_CHAT_23310",
	281: "claude-4-sonnet",
	282: "claude-4-sonnet-thinking",
	290: "claude-4-opus",
	291: "claude-4-opus-thinking",
	312: "gemini-2.5-flash",
	313: "gemini-2.5-flash-thinking",
	327: "gemini-2.5-pro",
	329: "gemini-2.5-flash-thinking",
	330: "gemini-2.5-flash-lite",
	333: "claude-4.5-sonnet",
	334: "claude-4.5-sonnet-thinking",
	340: "claude-4.5-haiku",
	341: "claude-4.5-haiku-thinking",
	342: "gpt-oss-120b-medium",
}

type protoModelUsage struct {
	Model                string
	InputTokens          int
	OutputTokens         int
	CacheReadTokens      int
	ThinkingOutputTokens int
	ResponseOutputTokens int
}

type protoGeneratorMeta struct {
	StepIndices        []int
	LastStepIndex      int
	HasLastStepIndex   bool
	Model              string
	ResponseModel      string
	ModelDisplayName   string
	PlanModel          string
	Usage              *protoModelUsage
	TTFTMs             int64
	StreamingMs        int64
	MaxContextTokens   int
	RetryCount         int
	Error              string
	CascadeID          string
	ExtraMeta          map[string]string
}

type wireReader struct {
	buf []byte
	off int
	end int
}

func (r *wireReader) eof() bool {
	return r.off >= r.end
}

func (r *wireReader) readVarint() (uint64, bool) {
	var val uint64
	var shift uint
	for i := 0; i < 10 && r.off < r.end; i++ {
		b := r.buf[r.off]
		r.off++
		val |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return val, true
		}
		shift += 7
	}
	return 0, false
}

func (r *wireReader) readBytes() ([]byte, bool) {
	n, ok := r.readVarint()
	if !ok {
		return nil, false
	}
	if n > uint64(r.end-r.off) {
		r.off = r.end
		return nil, false
	}
	out := r.buf[r.off : r.off+int(n)]
	r.off += int(n)
	return out, true
}

func (r *wireReader) readString() (string, bool) {
	b, ok := r.readBytes()
	if !ok {
		return "", false
	}
	return string(b), true
}

func (r *wireReader) skip(wt uint64) bool {
	switch wt {
	case 0:
		_, ok := r.readVarint()
		return ok
	case 1:
		if r.off+8 > r.end {
			r.off = r.end
			return false
		}
		r.off += 8
		return true
	case 2:
		_, ok := r.readBytes()
		return ok
	case 5:
		if r.off+4 > r.end {
			r.off = r.end
			return false
		}
		r.off += 4
		return true
	default:
		r.off = r.end
		return false
	}
}

func decodeProtoModelEnum(v uint64) string {
	if v == 0 {
		return ""
	}
	if v >= 1000 && v < 100000 {
		return "MODEL_PLACEHOLDER_M" + strconv.FormatUint(v-1000, 10)
	}
	return protoStaticModels[v]
}

// decodeProtoDurationMs decodes a google.protobuf.Duration (field 1=seconds int64, field 2=nanos int32).
func decodeProtoDurationMs(raw []byte) int64 {
	r := wireReader{buf: raw, end: len(raw)}
	var secs, nanos int64
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 0:
			v, ok := r.readVarint()
			if ok {
				secs = int64(v)
			}
		case fn == 2 && wt == 0:
			v, ok := r.readVarint()
			if ok {
				nanos = int64(int32(v))
			}
		default:
			if !r.skip(wt) {
				break
			}
		}
	}
	ms := secs*1000 + nanos/1_000_000
	if ms < 0 {
		return 0
	}
	return ms
}

func decodeProtoMapStringEntry(raw []byte) (string, string) {
	r := wireReader{buf: raw, end: len(raw)}
	var k, v string
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 2:
			if s, ok := r.readString(); ok {
				k = s
			}
		case fn == 2 && wt == 2:
			if s, ok := r.readString(); ok {
				v = s
			}
		default:
			if !r.skip(wt) {
				break
			}
		}
	}
	return k, v
}

func decodeProtoModelUsage(raw []byte) *protoModelUsage {
	r := wireReader{buf: raw, end: len(raw)}
	u := &protoModelUsage{}
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 0:
			if v, ok := r.readVarint(); ok {
				if m := decodeProtoModelEnum(v); m != "" {
					u.Model = m
				}
			}
		case fn == 1 && wt == 2:
			if s, ok := r.readString(); ok && strings.TrimSpace(s) != "" {
				u.Model = strings.TrimSpace(s)
			}
		case fn == 2 && wt == 0:
			if v, ok := r.readVarint(); ok {
				u.InputTokens = int(v)
			}
		case fn == 3 && wt == 0:
			if v, ok := r.readVarint(); ok {
				u.OutputTokens = int(v)
			}
		case fn == 5 && wt == 0:
			if v, ok := r.readVarint(); ok {
				u.CacheReadTokens = int(v)
			}
		case fn == 9 && wt == 0:
			if v, ok := r.readVarint(); ok {
				u.ThinkingOutputTokens = int(v)
			}
		case fn == 10 && wt == 0:
			if v, ok := r.readVarint(); ok {
				u.ResponseOutputTokens = int(v)
			}
		default:
			if !r.skip(wt) {
				break
			}
		}
	}
	return u
}

func decodeProtoChatStartMaxContext(raw []byte) int {
	r := wireReader{buf: raw, end: len(raw)}
	maxCtx := 0
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		if fn == 10 && wt == 2 {
			cwmRaw, ok := r.readBytes()
			if !ok {
				break
			}
			cr := wireReader{buf: cwmRaw, end: len(cwmRaw)}
			for !cr.eof() {
				cTag, ok := cr.readVarint()
				if !ok {
					break
				}
				cFn, cWt := cTag>>3, cTag&7
				if cFn == 4 && cWt == 0 {
					if v, ok := cr.readVarint(); ok && int(v) > maxCtx {
						maxCtx = int(v)
					}
				} else if !cr.skip(cWt) {
					break
				}
			}
		} else if !r.skip(wt) {
			break
		}
	}
	return maxCtx
}

func decodeProtoPlannerConfigModel(raw []byte) string {
	r := wireReader{buf: raw, end: len(raw)}
	var planModel, reqAlias, reqModel, modelName string
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 0:
			if v, ok := r.readVarint(); ok {
				planModel = decodeProtoModelEnum(v)
			}
		case fn == 15 && wt == 2:
			rmRaw, ok := r.readBytes()
			if !ok {
				break
			}
			rr := wireReader{buf: rmRaw, end: len(rmRaw)}
			for !rr.eof() {
				rTag, ok := rr.readVarint()
				if !ok {
					break
				}
				rFn, rWt := rTag>>3, rTag&7
				if rFn == 1 && rWt == 0 {
					if v, ok := rr.readVarint(); ok {
						reqModel = decodeProtoModelEnum(v)
					}
				} else if rFn == 2 && rWt == 2 {
					if s, ok := rr.readString(); ok {
						reqAlias = strings.TrimSpace(s)
					}
				} else if !rr.skip(rWt) {
					break
				}
			}
		case fn == 28 && wt == 2:
			if s, ok := r.readString(); ok {
				modelName = strings.TrimSpace(s)
			}
		default:
			if !r.skip(wt) {
				break
			}
		}
	}
	return firstNonEmpty(modelName, reqAlias, reqModel, planModel)
}

func decodeProtoChatModelMeta(raw []byte, dst *protoGeneratorMeta) {
	r := wireReader{buf: raw, end: len(raw)}
	if dst.ExtraMeta == nil {
		dst.ExtraMeta = make(map[string]string)
	}
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 3 && wt == 0:
			if v, ok := r.readVarint(); ok {
				if m := decodeProtoModelEnum(v); m != "" && dst.Model == "" {
					dst.Model = m
				}
			}
		case fn == 4 && wt == 2:
			if b, ok := r.readBytes(); ok {
				dst.Usage = decodeProtoModelUsage(b)
			}
		case fn == 9 && wt == 2:
			if b, ok := r.readBytes(); ok {
				if mc := decodeProtoChatStartMaxContext(b); mc > dst.MaxContextTokens {
					dst.MaxContextTokens = mc
				}
			}
		case fn == 11 && wt == 2:
			if b, ok := r.readBytes(); ok {
				dst.TTFTMs = decodeProtoDurationMs(b)
			}
		case fn == 12 && wt == 2:
			if b, ok := r.readBytes(); ok {
				dst.StreamingMs = decodeProtoDurationMs(b)
			}
		case fn == 14 && wt == 0:
			if v, ok := r.readVarint(); ok {
				dst.RetryCount = int(v)
			}
		case fn == 19 && wt == 2:
			if s, ok := r.readString(); ok {
				dst.ResponseModel = strings.TrimSpace(s)
			}
		case fn == 20 && wt == 2:
			if b, ok := r.readBytes(); ok {
				k, v := decodeProtoMapStringEntry(b)
				if k != "" && v != "" {
					dst.ExtraMeta[k] = v
				}
			}
		case fn == 21 && wt == 2:
			if s, ok := r.readString(); ok {
				dst.ModelDisplayName = strings.TrimSpace(s)
			}
		default:
			if !r.skip(wt) {
				break
			}
		}
	}
	if cid := strings.ToLower(strings.TrimSpace(dst.ExtraMeta["cascade_id"])); cid != "" {
		dst.CascadeID = cid
	}
	if me := strings.TrimSpace(dst.ExtraMeta["model_enum"]); me != "" && me != "0" && !strings.EqualFold(me, "MODEL_UNSPECIFIED") && !strings.EqualFold(me, "MODEL_UNKNOWN") {
		dst.Model = me
	}
	if lsi := strings.TrimSpace(dst.ExtraMeta["last_step_index"]); lsi != "" {
		if n, err := strconv.Atoi(lsi); err == nil && n >= 0 {
			dst.LastStepIndex = n
			dst.HasLastStepIndex = true
		}
	}
}

// decodeProtoGeneratorMeta decodes one Antigravity `gen_metadata.data` Protobuf blob.
func decodeProtoGeneratorMeta(raw []byte) *protoGeneratorMeta {
	if len(raw) == 0 {
		return nil
	}
	r := wireReader{buf: raw, end: len(raw)}
	out := &protoGeneratorMeta{}
	hasChat := false
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 2:
			if b, ok := r.readBytes(); ok {
				hasChat = true
				decodeProtoChatModelMeta(b, out)
			}
		case fn == 2 && wt == 0:
			if v, ok := r.readVarint(); ok {
				out.StepIndices = append(out.StepIndices, int(v))
			}
		case fn == 2 && wt == 2:
			if b, ok := r.readBytes(); ok {
				pr := wireReader{buf: b, end: len(b)}
				for !pr.eof() {
					v, ok := pr.readVarint()
					if !ok {
						break
					}
					out.StepIndices = append(out.StepIndices, int(v))
				}
			}
		case fn == 3 && wt == 2:
			if b, ok := r.readBytes(); ok {
				out.PlanModel = decodeProtoPlannerConfigModel(b)
			}
		case fn == 5 && wt == 2:
			if s, ok := r.readString(); ok {
				out.Error = truncateRunes(s, 240)
			}
		default:
			if !r.skip(wt) {
				break
			}
		}
	}
	if !hasChat && out.PlanModel == "" {
		return nil
	}
	return out
}

func (g *protoGeneratorMeta) resolvedModel(fallback string) string {
	// Prefer explicit human-readable model identifiers over raw placeholder enums.
	candidates := []string{
		g.ResponseModel,
		g.ModelDisplayName,
		g.PlanModel,
	}
	if g.Usage != nil {
		candidates = append(candidates, g.Usage.Model)
	}
	candidates = append(candidates, g.Model, fallback)
	for _, c := range candidates {
		t := strings.TrimSpace(c)
		if t == "" || strings.HasPrefix(strings.ToUpper(t), "MODEL_PLACEHOLDER_") {
			continue
		}
		return t
	}
	for _, c := range candidates {
		if t := strings.TrimSpace(c); t != "" {
			return t
		}
	}
	return ""
}
