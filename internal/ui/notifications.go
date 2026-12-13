package mycodeui

import (
	"fmt"
	"regexp"
	"strings"

	"mycode/internal/i18n"

	"github.com/egoist/mygo"
)

const (
	notificationIDPrefix   = "mycode:thread:"
	notificationBodyMaxLen = 140
	notificationTitleMax   = 42
)

var (
	mdLinkRe        = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]+\)`)
	mdOrderedListRe = regexp.MustCompile(`^\d+[.)]\s+`)
	mdHeadingRe     = regexp.MustCompile(`^#{1,6}\s+`)
	mdItalicStarRe  = regexp.MustCompile(`(^|\s)\*([^*\s][^*]*?)\*($|\s|[.,;:!?)])`)
)

// threadNotificationID encodes the thread ID and notification kind using "|" as
// the separator because thread or approval IDs may themselves contain ":".
func threadNotificationID(threadID, kind string) string {
	if threadID == "" {
		return ""
	}
	if kind == "" {
		return notificationIDPrefix + threadID
	}
	return notificationIDPrefix + threadID + "|" + kind
}

// parseNotificationThreadID extracts the thread ID encoded by threadNotificationID.
func parseNotificationThreadID(id string) string {
	rest, ok := strings.CutPrefix(id, notificationIDPrefix)
	if !ok || rest == "" {
		return ""
	}
	if threadID, _, found := strings.Cut(rest, "|"); found {
		return threadID
	}
	return rest
}

// HandleNotificationClick activates the thread referenced by a desktop
// notification ID and focuses the MyCode window.
func (a *App) HandleNotificationClick(id string) {
	threadID := parseNotificationThreadID(id)
	if threadID == "" {
		return
	}
	a.runOnUI(func() {
		if th := a.threadByID(threadID); th != nil {
			a.ShowSettings = false
			a.ShowOnboarding = false
			a.selectThread(threadID)
			if _, questionID, ok := strings.Cut(id, "|question:"); ok {
				a.revealThreadQuestion(th, questionID)
			}
		}
		if a.Win != nil {
			a.Win.Focus()
		}
	})
}

func (a *App) notifyDesktop(opts mygo.NotificationOptions) {
	if a.notifyFunc != nil {
		a.notifyFunc(opts)
		return
	}
	if a.Win == nil || !mygo.NotificationsSupported() {
		return
	}
	mygo.NewNotification(opts).Show()
}

func (a *App) notifyThreadCompleted(th *Thread, msg *Message) {
	if th == nil {
		return
	}
	locale := a.currentLocaleTag()
	duration := ""
	if msg != nil {
		duration = strings.TrimSpace(msg.WorkDuration)
	}
	body := a.completedNotificationBody(locale, msg)
	a.notifyDesktop(a.buildThreadNotification(
		th,
		"status",
		i18n.T(locale, "notify.completedTitle"),
		duration,
		body,
	))
}

func (a *App) notifyThreadFailed(th *Thread, msg *Message, errText string) {
	if th == nil {
		return
	}
	locale := a.currentLocaleTag()
	duration := ""
	if msg != nil {
		duration = strings.TrimSpace(msg.WorkDuration)
	}
	body := notificationTextPreview(errText, notificationBodyMaxLen)
	if body == "" && msg != nil {
		body = notificationTextPreview(msg.lastError, notificationBodyMaxLen)
	}
	if body == "" && msg != nil {
		body = notificationTextPreview(msg.Text, notificationBodyMaxLen)
	}
	if body == "" {
		body = i18n.T(locale, "reply.turnFailed")
	}
	a.notifyDesktop(a.buildThreadNotification(
		th,
		"status",
		i18n.T(locale, "notify.failedTitle"),
		duration,
		body,
	))
}

func (a *App) notifyThreadInterrupted(th *Thread, msg *Message, reason string) {
	if th == nil {
		return
	}
	locale := a.currentLocaleTag()
	duration := ""
	if msg != nil {
		duration = strings.TrimSpace(msg.WorkDuration)
	}
	body := strings.TrimSpace(reason)
	if body == "" {
		body = i18n.T(locale, "reply.turnInterrupted")
	}
	if msg != nil {
		extra := notificationTextPreview(msg.lastError, notificationBodyMaxLen)
		if extra == "" {
			extra = notificationTextPreview(msg.Text, notificationBodyMaxLen)
		}
		if extra != "" && !strings.Contains(extra, body) {
			body = truncateRunes(body+" "+extra, notificationBodyMaxLen)
		}
	}
	a.notifyDesktop(a.buildThreadNotification(
		th,
		"status",
		i18n.T(locale, "notify.interruptedTitle"),
		duration,
		body,
	))
}

func (a *App) notifyThreadQuestion(th *Thread, msg *Message, card *QuestionCardState) {
	locale := a.currentLocaleTag()
	title := i18n.T(locale, "notify.questionTitle")
	if card.ReplyAsMessage {
		title = joinNotificationParts(title, i18n.T(locale, "chat.optionalQuestion"))
	}
	a.pendingToast = joinNotificationParts(title, th.displayTitle())
	if !a.NotifyApproval {
		return
	}
	var body string
	if first := card.Questions[0]; !first.IsSecret {
		body = notificationTextPreview(first.Prompt, notificationBodyMaxLen)
	}
	if body == "" {
		body = i18n.T(locale, "chat.goToQuestion")
	}
	kind := "question:" + questionCardID(msg, card)
	a.notifyDesktop(a.buildThreadNotification(th, kind, title, "", body))
}

func (a *App) notifyThreadApproval(th *Thread, approvalID, headline, note string, params []ApprovalParam) {
	if th == nil {
		return
	}
	locale := a.currentLocaleTag()
	body := approvalNotificationBody(locale, headline, note, params)
	kind := "approval"
	if approvalID = strings.TrimSpace(approvalID); approvalID != "" {
		kind = "approval:" + approvalID
	}
	a.notifyDesktop(a.buildThreadNotification(
		th,
		kind,
		i18n.T(locale, "notify.approvalTitle"),
		"",
		body,
	))
}

func (a *App) buildThreadNotification(th *Thread, kind, statusTitle, duration, body string) mygo.NotificationOptions {
	location := a.threadNotificationLocation(th)
	title := strings.TrimSpace(statusTitle)
	if location != "" {
		title = joinNotificationParts(title, location)
	}
	subtitle := a.threadNotificationSubtitle(th, duration)
	group := ""
	if th.ID != "" {
		group = "thread:" + th.ID
	}
	return mygo.NotificationOptions{
		ID:       threadNotificationID(th.ID, kind),
		Title:    title,
		Subtitle: subtitle,
		Body:     strings.TrimSpace(body),
		Group:    group,
	}
}

func (a *App) threadNotificationLocation(th *Thread) string {
	var repoName string
	if repo := a.repoByID(th.RepoID); repo != nil {
		repoName = strings.TrimSpace(repo.Name)
	}
	branch := strings.TrimSpace(th.shortBranch())
	if branch == "" {
		branch = strings.TrimSpace(th.Branch)
	}
	switch {
	case repoName != "" && branch != "":
		return fmt.Sprintf("%s (%s)", repoName, branch)
	case repoName != "":
		return repoName
	default:
		return branch
	}
}

func (a *App) threadNotificationSubtitle(th *Thread, duration string) string {
	agentLabel := strings.TrimSpace(th.ModelLabel)
	if agentLabel == "" {
		agentLabel = strings.TrimSpace(a.providerDisplayName(th.Provider))
	}

	taskTitle := a.threadNotificationTaskTitle(th, agentLabel)
	return joinNotificationParts(taskTitle, agentLabel, strings.TrimSpace(duration))
}

func (a *App) threadNotificationTaskTitle(th *Thread, agentLabel string) string {
	if th.CustomTitle != "" {
		return truncateRunes(th.CustomTitle, notificationTitleMax)
	}
	raw := strings.TrimSpace(th.Title)
	if raw == "" {
		return ""
	}
	// Avoid duplicating the branch name (already shown in Title) or model label.
	if strings.EqualFold(raw, strings.TrimSpace(th.shortBranch())) ||
		strings.EqualFold(raw, strings.TrimSpace(th.Branch)) ||
		(agentLabel != "" && strings.EqualFold(raw, agentLabel)) {
		return ""
	}
	return truncateRunes(raw, notificationTitleMax)
}

func (a *App) completedNotificationBody(locale string, msg *Message) string {
	if msg != nil {
		if pr := formatPRNotificationSummary(msg.CreatedPR); pr != "" {
			if preview := notificationTextPreview(msg.Text, notificationBodyMaxLen); preview != "" && !strings.Contains(preview, "#"+msg.CreatedPR.Number) {
				return truncateRunes(pr+" — "+preview, notificationBodyMaxLen)
			}
			return truncateRunes(pr, notificationBodyMaxLen)
		}
		if preview := notificationTextPreview(msg.Text, notificationBodyMaxLen); preview != "" {
			return preview
		}
		if msg.Tools != nil {
			var count int
			var lastLabel string
			for _, it := range msg.Tools.Items {
				if it == nil || it.Kind == "reasoning" {
					continue
				}
				lbl := strings.TrimSpace(it.Label)
				if lbl == "" {
					continue
				}
				count++
				lastLabel = lbl
			}
			if count == 1 {
				return truncateRunes(lastLabel, notificationBodyMaxLen)
			}
			if count > 1 {
				return truncateRunes(i18n.Tf(locale, "notify.completedTools", map[string]any{
					"count": count,
					"last":  lastLabel,
				}), notificationBodyMaxLen)
			}
		}
	}
	return i18n.T(locale, "notify.completedFallback")
}

func formatPRNotificationSummary(pr *PRBadge) string {
	if pr == nil {
		return ""
	}
	num := strings.TrimSpace(pr.Number)
	title := strings.TrimSpace(pr.Title)
	switch {
	case num != "" && title != "":
		return fmt.Sprintf("PR #%s · %s", num, title)
	case num != "":
		return "PR #" + num
	case title != "":
		return title
	default:
		return strings.TrimSpace(pr.URL)
	}
}

func approvalNotificationBody(locale, headline, note string, params []ApprovalParam) string {
	h := notificationTextPreview(headline, notificationBodyMaxLen)
	n := notificationTextPreview(note, notificationBodyMaxLen)
	if h == "" {
		for _, p := range params {
			val := notificationTextPreview(p.Value, notificationBodyMaxLen)
			if val == "" {
				continue
			}
			key := strings.TrimSpace(p.Key)
			if key != "" {
				h = key + ": " + val
			} else {
				h = val
			}
			break
		}
	}
	if h == "" {
		return i18n.T(locale, "notify.approvalFallback")
	}
	if n != "" && !strings.Contains(strings.ToLower(h), strings.ToLower(n)) {
		return truncateRunes(h+" — "+n, notificationBodyMaxLen)
	}
	return truncateRunes(h, notificationBodyMaxLen)
}

func latestAssistantMessage(th *Thread) *Message {
	if th == nil {
		return nil
	}
	for i := len(th.Messages) - 1; i >= 0; i-- {
		if m := th.Messages[i]; m != nil && !m.IsUser {
			return m
		}
	}
	return nil
}

func joinNotificationParts(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

// notificationTextPreview converts Markdown-formatted agent output into a
// clean, single-line plain-text snippet suitable for OS notification banners.
func notificationTextPreview(raw string, maxRunes int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			continue
		}
		for strings.HasPrefix(line, ">") {
			line = strings.TrimSpace(strings.TrimPrefix(line, ">"))
		}
		line = mdHeadingRe.ReplaceAllString(line, "")
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ ") {
			line = strings.TrimSpace(line[2:])
		} else {
			line = mdOrderedListRe.ReplaceAllString(line, "")
		}
		if line == "" || isMarkdownRule(line) {
			continue
		}
		parts = append(parts, line)
	}
	if len(parts) == 0 {
		return ""
	}
	s := strings.Join(parts, " ")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "~~", "")
	s = strings.ReplaceAll(s, "`", "")
	s = mdItalicStarRe.ReplaceAllString(s, "$1$2$3")
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes > 0 {
		return truncateRunes(s, maxRunes)
	}
	return s
}

func isMarkdownRule(s string) bool {
	if len(s) < 3 {
		return false
	}
	ch := s[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch && s[i] != ' ' {
			return false
		}
	}
	return true
}
