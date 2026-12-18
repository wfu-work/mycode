package sessionlog

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
)

// Pure-Go bounds-checked Protobuf wire decoder and read-only SQLite trajectory
// reader for Antigravity local conversation databases (zero external deps, zero CGO).

const antigravityStepTypeCheckpoint = 23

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

// ProtoModelUsage holds decoded token counters from Antigravity's Protobuf usage submessage.
type ProtoModelUsage struct {
	Model                string
	InputTokens          int
	OutputTokens         int
	CacheReadTokens      int
	ThinkingOutputTokens int
	ResponseOutputTokens int
}

// ProtoGeneratorMeta holds one decoded Antigravity `gen_metadata.data` Protobuf record.
type ProtoGeneratorMeta struct {
	StepIndices      []int
	LastStepIndex    int
	HasLastStepIndex bool
	Model            string
	ResponseModel    string
	ModelDisplayName string
	PlanModel        string
	Usage            *ProtoModelUsage
	TTFTMs           int64
	StreamingMs      int64
	MaxContextTokens int
	RetryCount       int
	Error            string
	CascadeID        string
	ExtraMeta        map[string]string
}

// AntigravityRawGenRow is one raw Protobuf blob row from `gen_metadata`.
type AntigravityRawGenRow struct {
	Idx  int
	Data []byte
}

// AntigravityDBSnapshot captures checkpoint step indices and raw `gen_metadata` rows.
type AntigravityDBSnapshot struct {
	GenRows         []AntigravityRawGenRow
	CheckpointSteps map[int]bool
}

// DBCacheKey tracks file + SQLite WAL modification state for incremental caching.
type DBCacheKey struct {
	ModTime    time.Time
	Size       int64
	WalModTime time.Time
	WalSize    int64
}

type wireReader struct {
	buf []byte
	off int
	end int
}

func (r *wireReader) eof() bool { return r.off >= r.end }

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

// DecodeProtoModelEnum resolves known Antigravity model enum numbers to strings.
func DecodeProtoModelEnum(v uint64) string {
	if v == 0 {
		return ""
	}
	if v >= 1000 && v < 100000 {
		return "MODEL_PLACEHOLDER_M" + strconv.FormatUint(v-1000, 10)
	}
	return protoStaticModels[v]
}

// DecodeProtoDurationMs decodes a google.protobuf.Duration into milliseconds.
func DecodeProtoDurationMs(raw []byte) int64 {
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
			if v, ok := r.readVarint(); ok {
				secs = int64(v)
			}
		case fn == 2 && wt == 0:
			if v, ok := r.readVarint(); ok {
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

func decodeProtoModelUsage(raw []byte) *ProtoModelUsage {
	r := wireReader{buf: raw, end: len(raw)}
	u := &ProtoModelUsage{}
	for !r.eof() {
		tag, ok := r.readVarint()
		if !ok {
			break
		}
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 0:
			if v, ok := r.readVarint(); ok {
				if m := DecodeProtoModelEnum(v); m != "" {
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
				planModel = DecodeProtoModelEnum(v)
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
						reqModel = DecodeProtoModelEnum(v)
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
	return pricing.FirstNonEmpty(modelName, reqAlias, reqModel, planModel)
}

func decodeProtoChatModelMeta(raw []byte, dst *ProtoGeneratorMeta) {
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
				if m := DecodeProtoModelEnum(v); m != "" && dst.Model == "" {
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
				dst.TTFTMs = DecodeProtoDurationMs(b)
			}
		case fn == 12 && wt == 2:
			if b, ok := r.readBytes(); ok {
				dst.StreamingMs = DecodeProtoDurationMs(b)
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

// DecodeProtoGeneratorMeta decodes one Antigravity `gen_metadata.data` Protobuf blob.
func DecodeProtoGeneratorMeta(raw []byte) *ProtoGeneratorMeta {
	if len(raw) == 0 {
		return nil
	}
	r := wireReader{buf: raw, end: len(raw)}
	out := &ProtoGeneratorMeta{}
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
				out.Error = pricing.TruncateRunes(s, 240)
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

// ResolvedModel returns the most human-readable non-placeholder model identifier in g.
func (g *ProtoGeneratorMeta) ResolvedModel(fallback string) string {
	candidates := []string{g.ResponseModel, g.ModelDisplayName, g.PlanModel}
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

// ResolvedDisplayModel returns a clean human-readable model display name
// without effort suffixes (e.g. "Gemini 4 Neon").
func (g *ProtoGeneratorMeta) ResolvedDisplayModel(rawModel string) string {
	if g != nil {
		if disp := strings.TrimSpace(g.ModelDisplayName); disp != "" && !strings.HasPrefix(strings.ToUpper(disp), "MODEL_PLACEHOLDER_") {
			if formatted := pricing.FormatDisplayModel(disp); formatted != "" && formatted != "—" {
				return formatted
			}
		}
	}
	return pricing.FormatDisplayModel(rawModel)
}

// ResolvedEffort extracts any canonical reasoning effort recorded on g (via
// ExtraMeta, PlanModel, ModelDisplayName, or model ID suffix).
func (g *ProtoGeneratorMeta) ResolvedEffort() string {
	if g == nil {
		return ""
	}
	for _, k := range []string{"reasoning_effort", "effort", "thinking_level", "thinking_effort"} {
		if eff := pricing.NormalizeEffort(g.ExtraMeta[k]); eff != "" {
			return eff
		}
	}
	candidates := []string{g.PlanModel, g.ModelDisplayName, g.ResponseModel, g.Model}
	if g.Usage != nil {
		candidates = append(candidates, g.Usage.Model)
	}
	for _, c := range candidates {
		if _, eff := pricing.SplitModelAndEffort(c, ""); eff != "" {
			return eff
		}
	}
	return ""
}

// StatAntigravityDB computes a WAL-aware cache key for an Antigravity SQLite DB.
func StatAntigravityDB(path string) (DBCacheKey, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return DBCacheKey{}, false
	}
	key := DBCacheKey{ModTime: info.ModTime(), Size: info.Size()}
	if wInfo, wErr := os.Stat(path + "-wal"); wErr == nil && !wInfo.IsDir() {
		key.WalModTime = wInfo.ModTime()
		key.WalSize = wInfo.Size()
	}
	return key, true
}

// FindAntigravityConversationDB returns the first existing Antigravity SQLite conversation DB.
func FindAntigravityConversationDB(home, sessionID string) string {
	for _, p := range AntigravityConversationDBCandidates(home, sessionID) {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return p
		}
	}
	return ""
}

// sqliteReadOnlyImmutableURI builds a SQLite URI (`file:<path>?mode=ro&immutable=1`)
// suitable for reading an idle WAL-mode SQLite database when no `-wal`/`-shm` sidecars
// exist on disk (avoiding SQLITE_CANTOPEN error 14 from `-readonly` refusing to create `-shm`).
func sqliteReadOnlyImmutableURI(dbPath string) string {
	slash := filepath.ToSlash(dbPath)
	var b strings.Builder
	b.Grow(len(slash) + 32)
	b.WriteString("file:")
	// Windows drive-letter paths (e.g. C:/...) need a leading slash in file: URIs.
	if len(slash) >= 2 && slash[1] == ':' && ((slash[0] >= 'A' && slash[0] <= 'Z') || (slash[0] >= 'a' && slash[0] <= 'z')) {
		b.WriteByte('/')
	}
	for i := 0; i < len(slash); i++ {
		switch slash[i] {
		case '%':
			b.WriteString("%25")
		case '?':
			b.WriteString("%3F")
		case '#':
			b.WriteString("%23")
		default:
			b.WriteByte(slash[i])
		}
	}
	b.WriteString("?mode=ro&immutable=1")
	return b.String()
}

func hasLiveWALSidecars(dbPath string) (hasWal, hasShm bool) {
	if info, err := os.Stat(dbPath + "-wal"); err == nil && !info.IsDir() && info.Size() > 0 {
		hasWal = true
	}
	if info, err := os.Stat(dbPath + "-shm"); err == nil && !info.IsDir() && info.Size() > 0 {
		hasShm = true
	}
	return hasWal, hasShm
}

func parseAntigravitySQLiteOutput(raw string) *AntigravityDBSnapshot {
	snap := &AntigravityDBSnapshot{CheckpointSteps: make(map[int]bool)}
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil {
			continue
		}
		switch parts[0] {
		case "S":
			if st, err := strconv.Atoi(strings.TrimSpace(parts[2])); err == nil && st == antigravityStepTypeCheckpoint {
				snap.CheckpointSteps[idx] = true
			}
		case "G":
			hexStr := strings.TrimSpace(parts[2])
			if hexStr == "" {
				continue
			}
			if blob, err := hex.DecodeString(hexStr); err == nil && len(blob) > 0 {
				snap.GenRows = append(snap.GenRows, AntigravityRawGenRow{Idx: idx, Data: blob})
			}
		}
	}
	return snap
}

// QueryAntigravitySQLite reads checkpoint step indices and `gen_metadata` blobs
// read-only via the system `sqlite3` CLI (zero CGO, WAL-safe for both active and
// idle closed WAL databases, 4s timeout per attempt).
func QueryAntigravitySQLite(ctx context.Context, dbPath string) (*AntigravityDBSnapshot, bool) {
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil || sqliteBin == "" {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	const (
		fullBody = "SELECT 'S|' || idx || '|' || step_type FROM steps WHERE step_type = 23 ORDER BY idx ASC;\n" +
			"SELECT 'G|' || idx || '|' || hex(data) FROM gen_metadata WHERE data IS NOT NULL ORDER BY idx ASC;\n"
		genOnlyBody = "SELECT 'G|' || idx || '|' || hex(data) FROM gen_metadata WHERE data IS NOT NULL ORDER BY idx ASC;\n"
	)

	type queryMode struct {
		args      []string
		queryOnly bool
	}

	immutableURI := sqliteReadOnlyImmutableURI(dbPath)
	hasWal, hasShm := hasLiveWALSidecars(dbPath)

	var modes []queryMode
	switch {
	case !hasWal && !hasShm:
		// Idle WAL DB without -wal/-shm sidecars: `-readonly` fails with SQLITE_CANTOPEN (14)
		// because SQLite refuses to create a missing `-shm` file in read-only mode.
		modes = []queryMode{
			{args: []string{"-batch", "-noheader", immutableURI}},
			{args: []string{"-readonly", "-batch", "-noheader", dbPath}},
		}
	case hasWal && hasShm:
		// Active WAL DB held by running writer: `-readonly` attaches to the live `-shm` and sees
		// fresh uncommitted `-wal` frames; immutable fallback handles a close/checkpoint race.
		modes = []queryMode{
			{args: []string{"-readonly", "-batch", "-noheader", dbPath}},
			{args: []string{"-batch", "-noheader", immutableURI}},
		}
	default:
		// Uncheckpointed `-wal` without `-shm` (or vice versa): PRAGMA query_only prevents writes
		// while allowing SQLite to read uncommitted WAL frames.
		modes = []queryMode{
			{args: []string{"-batch", "-noheader", dbPath}, queryOnly: true},
			{args: []string{"-readonly", "-batch", "-noheader", dbPath}},
			{args: []string{"-batch", "-noheader", immutableURI}},
		}
	}

	runQuery := func(m queryMode, body string) (*AntigravityDBSnapshot, bool) {
		qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		var script strings.Builder
		script.WriteString(".timeout 800\n")
		if m.queryOnly {
			script.WriteString("PRAGMA query_only = ON;\n")
		}
		script.WriteString(body)

		cmd := exec.CommandContext(qctx, sqliteBin, m.args...)
		cmd.Stdin = strings.NewReader(script.String())
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		_ = cmd.Run()
		if stdout.Len() == 0 {
			return nil, false
		}
		snap := parseAntigravitySQLiteOutput(stdout.String())
		return snap, len(snap.GenRows) > 0
	}

	for _, m := range modes {
		if snap, ok := runQuery(m, fullBody); ok {
			return snap, true
		}
		if snap, ok := runQuery(m, genOnlyBody); ok {
			return snap, true
		}
	}
	return nil, false
}

// ParseAntigravityGenRows decodes Antigravity `gen_metadata` rows into per-step
// StepRecords (filtering cloned rows from foreign parent cascades).
func ParseAntigravityGenRows(sessionID, fallbackModel string, snap *AntigravityDBSnapshot) ([]StepRecord, int) {
	if snap == nil || len(snap.GenRows) == 0 {
		return nil, 0
	}
	normSID := strings.ToLower(strings.TrimSpace(sessionID))
	steps := make([]StepRecord, 0, len(snap.GenRows))
	maxCtxWin := 0
	lastKnownModel := strings.TrimSpace(fallbackModel)

	for _, row := range snap.GenRows {
		gm := DecodeProtoGeneratorMeta(row.Data)
		if gm == nil || gm.Usage == nil {
			continue
		}
		if gm.CascadeID != "" && normSID != "" && gm.CascadeID != normSID {
			continue
		}
		u := gm.Usage
		if gm.MaxContextTokens > maxCtxWin {
			maxCtxWin = gm.MaxContextTokens
		}

		thinkTok := u.ThinkingOutputTokens
		respTok := u.ResponseOutputTokens
		if respTok == 0 && u.OutputTokens > 0 {
			if thinkTok > 0 && u.OutputTokens > thinkTok {
				respTok = u.OutputTokens - thinkTok
			} else if thinkTok == 0 {
				respTok = u.OutputTokens
			}
		}
		totalOut := thinkTok + respTok
		if totalOut == 0 {
			totalOut = u.OutputTokens
		}

		ctxUsed := u.InputTokens
		if ctxUsed < u.CacheReadTokens {
			ctxUsed = u.InputTokens + u.CacheReadTokens
		}
		uncachedIn := max(0, ctxUsed-u.CacheReadTokens)
		if ctxUsed+totalOut <= 0 {
			continue
		}

		model := gm.ResolvedModel(lastKnownModel)
		if model != "" && !strings.HasPrefix(strings.ToUpper(model), "MODEL_PLACEHOLDER_") {
			lastKnownModel = model
		}

		stepNum := len(steps) + 1
		isCompact := false
		if len(gm.StepIndices) > 0 {
			maxIdx := gm.StepIndices[0]
			for _, si := range gm.StepIndices {
				if si > maxIdx {
					maxIdx = si
				}
				if snap.CheckpointSteps[si] {
					isCompact = true
				}
			}
			stepNum = maxIdx + 1
		} else if gm.HasLastStepIndex {
			stepNum = gm.LastStepIndex + 1
			if snap.CheckpointSteps[gm.LastStepIndex] {
				isCompact = true
			}
		}

		tps, bufferedBurst := ComputeStreamingTPS(totalOut, gm.StreamingMs)
		durMs := gm.TTFTMs + gm.StreamingMs
		cost := pricing.EstimateCostUSD(model, int64(uncachedIn), int64(totalOut), int64(u.CacheReadTokens), 0)
		effort := gm.ResolvedEffort()
		if effort == "" && pricing.SameModelFamily(model, fallbackModel) {
			_, effort = pricing.SplitModelAndEffort(fallbackModel, "")
		}

		steps = append(steps, StepRecord{
			StepNumber:     stepNum,
			StepID:         "ag-gen-" + strconv.Itoa(row.Idx),
			AgentRole:      "main",
			AgentLabel:     "主",
			Model:          model,
			ShortModel:     pricing.FormatShortModel(model),
			DisplayModel:   gm.ResolvedDisplayModel(model),
			Effort:         effort,
			TokensPerSec:   tps,
			BufferedBurst:  bufferedBurst,
			TTFTMs:         gm.TTFTMs,
			StreamingMs:    gm.StreamingMs,
			DurationMs:     durMs,
			ContextUsed:    ctxUsed,
			InputTokens:    uncachedIn,
			CachedTokens:   u.CacheReadTokens,
			ThinkingTokens: thinkTok,
			OutputTokens:   respTok,
			CachePct:       pricing.CalcPercent(u.CacheReadTokens, ctxUsed),
			CostUSD:        cost,
			IsCompact:      isCompact,
			RetryCount:     gm.RetryCount,
			SourceTag:      "Antigravity SQLite",
		})
	}
	return steps, maxCtxWin
}
