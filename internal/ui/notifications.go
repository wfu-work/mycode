package mycodeui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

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
	a.notifyDesktopWithPriority(opts, false, false)
}

func (a *App) notifyDesktopWithPriority(opts mygo.NotificationOptions, critical, isTest bool) {
	if !isTest {
		if a.NotifyOnlyBackground && a.isWindowCurrentlyActive() {
			return
		}
		if a.NotifyQuietEnabled && isInQuietHours(a.currentNotifyTime(), a.NotifyQuietStart, a.NotifyQuietEnd) {
			return
		}
	}
	if !a.NotifySound {
		opts.Silent = true
	}
	if normalizeNotifyLevel(a.NotifyLevel) == 1 {
		opts.Level = mygo.NotificationPassive
	}
	if a.NotifyHidePreview && !isTest {
		opts.Body = i18n.T(a.currentLocaleTag(), "notify.hiddenPreviewBody")
	}
	if a.notifyFunc != nil {
		a.notifyFunc(opts)
	} else if a.Win != nil && mygo.NotificationsSupported() {
		mygo.NewNotification(opts).Show()
	}
	if a.DockBounce && (isTest || !a.isWindowCurrentlyActive()) {
		a.triggerDockBounce(critical)
	}
}

func normalizeDockBadgeScope(v int) int {
	if v == 1 || v == 2 {
		return v
	}
	return 0
}

func normalizeNotifyLevel(v int) int {
	if v == 1 {
		return 1
	}
	return 0
}

func normalizeQuietClock(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if mins, ok := parseQuietClock(s); ok {
		return fmt.Sprintf("%02d:%02d", mins/60, mins%60)
	}
	return fallback
}

func parseQuietClock(raw string) (int, bool) {
	hStr, mStr, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok {
		return 0, false
	}
	h, herr := strconv.Atoi(strings.TrimSpace(hStr))
	m, merr := strconv.Atoi(strings.TrimSpace(mStr))
	if herr != nil || merr != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func isInQuietHours(now time.Time, startStr, endStr string) bool {
	startM, ok1 := parseQuietClock(startStr)
	endM, ok2 := parseQuietClock(endStr)
	if !ok1 || !ok2 || startM == endM {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if startM < endM {
		return cur >= startM && cur < endM
	}
	// Overnight window (e.g. 22:00 -> 08:00).
	return cur >= startM || cur < endM
}

func (a *App) currentNotifyTime() time.Time {
	if a.notifyNowFunc != nil {
		return a.notifyNowFunc()
	}
	return time.Now()
}

func (a *App) isWindowCurrentlyActive() bool {
	if a.windowActiveOverride != nil {
		return *a.windowActiveOverride
	}
	if a.windowActive != nil {
		return a.windowActive.Peek()
	}
	return false
}

func (a *App) dockBadgeCounts() (unread, waiting, combined int) {
	for _, th := range a.Threads {
		if th == nil || th.IsDemo {
			continue
		}
		isUnread := th.Unread
		isWaiting := th.Status == StatusWaiting
		if isUnread {
			unread++
		}
		if isWaiting {
			waiting++
		}
		if isUnread || isWaiting {
			combined++
		}
	}
	return unread, waiting, combined
}

func (a *App) effectiveDockBadgeText() string {
	if !a.DockBadgeEnabled {
		return ""
	}
	unread, waiting, combined := a.dockBadgeCounts()
	var n int
	switch normalizeDockBadgeScope(a.DockBadgeScope) {
	case 1:
		n = waiting
	case 2:
		n = combined
	default:
		n = unread
	}
	if n <= 0 {
		return ""
	}
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

// SyncDockBadge pushes the current unread/waiting badge count to the OS Dock
// icon once the desktop runtime window is ready.
func (a *App) SyncDockBadge() {
	a.syncDockBadge()
}

func (a *App) syncDockBadge() {
	if a.setDockBadgeFunc == nil && a.Win == nil {
		// Desktop runtime / Dock API is not ready yet (e.g. ApplyPreferences
		// runs before mygo.App.WhenReady). Leave dockBadgeSynced false so the
		// post-ready SyncDockBadge call delivers the persisted unread count.
		return
	}
	badge := a.effectiveDockBadgeText()
	if a.dockBadgeSynced && badge == a.lastDockBadge {
		return
	}
	a.lastDockBadge = badge
	a.dockBadgeSynced = true
	if a.setDockBadgeFunc != nil {
		a.setDockBadgeFunc(badge)
		return
	}
	mygo.App.Dock.SetBadge(badge)
}

func (a *App) clearDockBadgeOnClose() {
	a.lastDockBadge = ""
	a.dockBadgeSynced = false
	if a.setDockBadgeFunc != nil {
		a.setDockBadgeFunc("")
		return
	}
	if a.Win != nil {
		mygo.App.Dock.SetBadge("")
	}
}

func (a *App) triggerDockBounce(critical bool) {
	if a.dockBounceFunc != nil {
		a.dockBounceFunc(critical)
		return
	}
	if a.Win != nil {
		mygo.App.Dock.Bounce(critical)
	}
}

// SendTestNotification delivers a sample local notification reflecting the
// user's current sound, delivery style, and Dock bounce preferences.
func (a *App) SendTestNotification() {
	locale := a.currentLocaleTag()
	body := i18n.T(locale, "notify.testBody")
	if a.NotifyHidePreview {
		body = i18n.T(locale, "notify.hiddenPreviewBody")
	}
	a.notifyDesktopWithPriority(mygo.NotificationOptions{
		ID:       "mycode:test",
		Title:    i18n.T(locale, "notify.testTitle"),
		Subtitle: a.WorkspaceName,
		Body:     body,
	}, false, true)
	a.toast(a.t("toast.testNotificationSent"))
}

// MarkAllThreadsRead clears the unread flag on all threads and updates the Dock badge.
func (a *App) MarkAllThreadsRead() {
	changed := false
	for _, th := range a.Threads {
		if th != nil && th.Unread {
			th.Unread = false
			th.manualUnread = false
			bumpSig(th.turnRev)
			changed = true
		}
	}
	a.syncDockBadge()
	if changed {
		a.savePreferences()
		a.markSidebar()
		a.markTabs()
	}
	a.markSettings()
	a.toast(a.t("toast.allMarkedRead"))
}

func (a *App) SetDockBadgeEnabled(on bool) {
	if a.DockBadgeEnabled == on {
		return
	}
	a.DockBadgeEnabled = on
	a.syncDockBadge()
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetDockBadgeScope(scope int) {
	norm := normalizeDockBadgeScope(scope)
	if a.DockBadgeScope == norm {
		return
	}
	a.DockBadgeScope = norm
	a.syncDockBadge()
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetDockBounce(on bool) {
	if a.DockBounce == on {
		return
	}
	a.DockBounce = on
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyComplete(on bool) {
	if a.NotifyComplete == on {
		return
	}
	a.NotifyComplete = on
	if a.sig.notifyComplete != nil {
		a.sig.notifyComplete.Set(on)
	}
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyApproval(on bool) {
	if a.NotifyApproval == on {
		return
	}
	a.NotifyApproval = on
	if a.sig.notifyApproval != nil {
		a.sig.notifyApproval.Set(on)
	}
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyError(on bool) {
	if a.NotifyError == on {
		return
	}
	a.NotifyError = on
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyOnlyBackground(on bool) {
	if a.NotifyOnlyBackground == on {
		return
	}
	a.NotifyOnlyBackground = on
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifySound(on bool) {
	if a.NotifySound == on {
		return
	}
	a.NotifySound = on
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyLevel(level int) {
	norm := normalizeNotifyLevel(level)
	if a.NotifyLevel == norm {
		return
	}
	a.NotifyLevel = norm
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyHidePreview(on bool) {
	if a.NotifyHidePreview == on {
		return
	}
	a.NotifyHidePreview = on
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyQuietEnabled(on bool) {
	if a.NotifyQuietEnabled == on {
		return
	}
	a.NotifyQuietEnabled = on
	if a.NotifyQuietStart == "" {
		a.NotifyQuietStart = "22:00"
	}
	if a.NotifyQuietEnd == "" {
		a.NotifyQuietEnd = "08:00"
	}
	a.savePreferences()
	a.markSettings()
}

func (a *App) SetNotifyQuietWindow(startStr, endStr string) error {
	startM, ok1 := parseQuietClock(startStr)
	endM, ok2 := parseQuietClock(endStr)
	if !ok1 || !ok2 {
		a.toast(a.t("toast.quietHoursInvalid"))
		return fmt.Errorf("invalid quiet hours format")
	}
	normStart := fmt.Sprintf("%02d:%02d", startM/60, startM%60)
	normEnd := fmt.Sprintf("%02d:%02d", endM/60, endM%60)
	if a.NotifyQuietStart == normStart && a.NotifyQuietEnd == normEnd {
		return nil
	}
	a.NotifyQuietStart = normStart
	a.NotifyQuietEnd = normEnd
	if a.sig.notifyQuietStart != nil {
		a.sig.notifyQuietStart.Set(normStart)
	}
	if a.sig.notifyQuietEnd != nil {
		a.sig.notifyQuietEnd.Set(normEnd)
	}
	a.savePreferences()
	a.markSettings()
	a.toast(a.t("toast.quietHoursSaved"))
	return nil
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
	a.notifyDesktopWithPriority(a.buildThreadNotification(
		th,
		"status",
		i18n.T(locale, "notify.failedTitle"),
		duration,
		body,
	), true, false)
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
	a.notifyDesktopWithPriority(a.buildThreadNotification(
		th,
		kind,
		i18n.T(locale, "notify.approvalTitle"),
		"",
		body,
	), true, false)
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
