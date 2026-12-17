package mycodeui

import (
	"fmt"
	"regexp"
	"strings"

	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type agentErrorKind int

const (
	agentErrorGeneric agentErrorKind = iota
	agentErrorModelCapacity
	agentErrorModel
	agentErrorNetwork
	agentErrorAuth
)

type parsedAgentError struct {
	Kind   agentErrorKind
	Detail string
}

var agentErrorPrefixes = []string{
	"Agent 出错：",
	"Agent 出错:",
	"Agent 發生錯誤：",
	"Agent 發生錯誤:",
	"Agent error:",
	"Agent エラー:",
	"Agent エラー：",
	"Agent-Fehler:",
	"Erreur de l'agent :",
	"Erreur de l'agent:",
	"Agent 오류:",
	"Error del agente:",
}

var (
	reErrCapacityCodes = regexp.MustCompile(`\b(429|529)\b`)
	reErrNetworkCodes  = regexp.MustCompile(`\b(502|504)\b`)
	reErrAuthCodes     = regexp.MustCompile(`\b(401|403)\b`)
	reErrModelCodes    = regexp.MustCompile(`\b(500|503)\b`)
)

func parseAgentErrorParagraph(raw string) (parsedAgentError, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedAgentError{}, false
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range agentErrorPrefixes {
		if strings.HasPrefix(lower, strings.ToLower(prefix)) {
			detail := strings.TrimSpace(trimmed[len(prefix):])
			if detail != "" {
				return parsedAgentError{
					Kind:   classifyAgentError(detail),
					Detail: detail,
				}, true
			}
		}
	}
	if strings.HasPrefix(trimmed, "Error: ") {
		detail := strings.TrimSpace(trimmed[len("Error: "):])
		if detail != "" {
			if kind := classifyAgentError(detail); kind != agentErrorGeneric {
				return parsedAgentError{Kind: kind, Detail: detail}, true
			}
		}
	}
	return parsedAgentError{}, false
}

func classifyAgentError(detail string) agentErrorKind {
	lower := strings.ToLower(detail)
	if strings.Contains(lower, "at capacity") ||
		strings.Contains(lower, "try a different model") ||
		strings.Contains(lower, "overloaded") ||
		strings.Contains(lower, "overload") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "too many requests") ||
		strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "resource exhausted") ||
		strings.Contains(lower, "insufficient_quota") ||
		strings.Contains(lower, "quota exceeded") ||
		strings.Contains(lower, "quota limit") ||
		strings.Contains(lower, "usage limit") ||
		reErrCapacityCodes.MatchString(lower) {
		return agentErrorModelCapacity
	}
	if strings.Contains(lower, "network") ||
		strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "timeout") ||
		strings.Contains(lower, "deadline exceeded") ||
		strings.Contains(lower, "econnrefused") ||
		strings.Contains(lower, "econnreset") ||
		strings.Contains(lower, "enotfound") ||
		strings.Contains(lower, "etimedout") ||
		strings.Contains(lower, "ehostunreach") ||
		strings.Contains(lower, "enetunreach") ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "connection closed") ||
		strings.Contains(lower, "unexpected eof") ||
		strings.HasSuffix(lower, ": eof") ||
		strings.HasSuffix(lower, " eof") ||
		strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "dial tcp") ||
		strings.Contains(lower, "tls") ||
		strings.Contains(lower, "ssl") ||
		strings.Contains(lower, "x509") ||
		strings.Contains(lower, "handshake") ||
		strings.Contains(lower, "dns") ||
		strings.Contains(lower, "proxy") ||
		strings.Contains(lower, "socket") ||
		strings.Contains(lower, "unreachable") ||
		strings.Contains(lower, "offline") ||
		strings.Contains(lower, "fetch failed") ||
		strings.Contains(lower, "stream disconnected") ||
		strings.Contains(lower, "disconnected") ||
		strings.Contains(lower, "gateway timeout") ||
		strings.Contains(lower, "bad gateway") ||
		reErrNetworkCodes.MatchString(lower) {
		return agentErrorNetwork
	}
	if strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "forbidden") ||
		strings.Contains(lower, "invalid api key") ||
		strings.Contains(lower, "invalid_api_key") ||
		strings.Contains(lower, "authentication") ||
		strings.Contains(lower, "auth failed") ||
		strings.Contains(lower, "token expired") ||
		strings.Contains(lower, "login required") ||
		strings.Contains(lower, "not logged in") ||
		strings.Contains(lower, "permission_denied") ||
		strings.Contains(lower, "permission denied") ||
		reErrAuthCodes.MatchString(lower) {
		return agentErrorAuth
	}
	if strings.Contains(lower, "model not found") ||
		strings.Contains(lower, "model_not_found") ||
		strings.Contains(lower, "invalid model") ||
		strings.Contains(lower, "unsupported model") ||
		strings.Contains(lower, "context_length_exceeded") ||
		strings.Contains(lower, "context length") ||
		strings.Contains(lower, "context window") ||
		strings.Contains(lower, "maximum context") ||
		strings.Contains(lower, "service unavailable") ||
		strings.Contains(lower, "service_unavailable") ||
		strings.Contains(lower, "internal server error") ||
		strings.Contains(lower, "model error") ||
		strings.Contains(lower, "bad request") ||
		strings.Contains(lower, "upstream") ||
		reErrModelCodes.MatchString(lower) {
		return agentErrorModel
	}
	return agentErrorGeneric
}

func (a *App) renderMarkdownAgentErrorBlock(d *parser.Document, i int) bool {
	b := d.Block(i)
	if b.Kind != parser.Paragraph || b.Parent != 0 {
		return false
	}
	cur, ok := parseAgentErrorParagraph(d.Lines(i))
	if !ok {
		return false
	}
	// Collapse consecutive identical error paragraphs into a single card with a ×N badge.
	for prev := i - 1; prev >= 1; prev-- {
		pb := d.Block(prev)
		if pb.Parent != 0 {
			continue
		}
		if pb.Next == i && pb.Kind == parser.Paragraph {
			if prevErr, pok := parseAgentErrorParagraph(d.Lines(prev)); pok && prevErr == cur {
				return true
			}
		}
		break
	}
	repeatCount := 1
	for next := b.Next; next < d.Len(); {
		nb := d.Block(next)
		if nb.Parent != 0 || nb.Kind != parser.Paragraph {
			break
		}
		nextErr, nok := parseAgentErrorParagraph(d.Lines(next))
		if !nok || nextErr != cur {
			break
		}
		repeatCount++
		next = nb.Next
	}

	pal := components.AdaptivePalette()
	isWarning := cur.Kind == agentErrorModelCapacity || cur.Kind == agentErrorNetwork
	accent := pal.Danger
	if isWarning {
		accent = pal.Warning
	}
	bg := accent.Alpha(0.08)
	borderColor := accent.Alpha(0.18)
	barColor := accent.Alpha(0.65)

	var ic *ui.SVG
	var titleKey, hintKey string
	switch cur.Kind {
	case agentErrorModelCapacity:
		ic = icons.cpu
		titleKey = "chat.error.modelCapacity"
		hintKey = "chat.error.modelCapacityHint"
	case agentErrorModel:
		ic = icons.cpu
		titleKey = "chat.error.modelError"
	case agentErrorNetwork:
		ic = icons.globe
		titleKey = "chat.error.network"
		hintKey = "chat.error.networkHint"
	case agentErrorAuth:
		ic = icons.shield
		titleKey = "chat.error.auth"
		hintKey = "chat.error.authHint"
	default:
		ic = icons.alertCircle
		titleKey = "chat.error.agent"
	}

	ui.Row().Key(fmt.Sprintf("md-agent-err-%d", i)).Style(
		style.Width(style.Fill),
		style.Margin(4, 0, 4, 0),
		style.Radius(10),
		style.Background(bg),
		style.BorderWidth(0.5),
		style.BorderColor(borderColor),
		style.Overflow(style.Clip),
	).Children(func() {
		ui.Box().Style(
			style.Width(2),
			style.AlignSelf(style.Stretch),
			style.Background(barColor),
			style.NoShrink(true),
		)
		ui.Column().Style(
			style.Grow(1),
			style.MinWidth(0),
			style.Padding(9, 12),
			style.Gap(4),
		).Children(func() {
			ui.Row().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Gap(6),
			).Children(func() {
				ui.Icon(ic).Style(style.FontSize(14), style.TextColor(accent), style.NoShrink(true))
				ui.Text(a.t(titleKey)).Style(
					style.FontSize(12),
					style.FontWeight(components.WeightSemibold),
					style.TextColor(accent),
					style.SingleLine(true),
				)
				ui.Spacer()
				if repeatCount > 1 {
					ui.Box().Style(
						style.Padding(1, 6),
						style.Radius(components.RadiusPill),
						style.Background(accent.Alpha(0.16)),
						style.NoShrink(true),
					).Children(func() {
						ui.Text(fmt.Sprintf("×%d", repeatCount)).Style(
							style.Font(pal.EffectiveMonoFont()),
							style.FontSize(10.5),
							style.FontWeight(components.WeightMedium),
							style.TextColor(accent),
							style.SingleLine(true),
						)
					})
				}
			})
			ui.Text(cur.Detail).Selectable().Style(
				style.FontSize(12.5),
				style.TextColor(pal.Text),
			)
			if hintKey != "" {
				ui.Text(a.t(hintKey)).Style(
					style.FontSize(11.5),
					style.TextColor(pal.TextMuted),
				)
			}
		})
	})
	return true
}
