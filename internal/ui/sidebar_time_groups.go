package mycodeui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type sidebarTimeBucketKind int

const (
	timeBucketToday sidebarTimeBucketKind = iota
	timeBucketYesterday
	timeBucketLast7
	timeBucketLast30
	timeBucketMonth
	timeBucketEarlier
	timeBucketInactive
)

type sidebarTimeBucketSpec struct {
	key   string
	kind  sidebarTimeBucketKind
	year  int
	month time.Month
}

type sidebarThreadTimeGroup struct {
	spec     sidebarTimeBucketSpec
	title    string
	dateHint string
	threads  []*Thread
	times    []time.Time
}

type sidebarRepoTimeGroup struct {
	spec     sidebarTimeBucketSpec
	title    string
	dateHint string
	repos    []Repo
}

func (a *App) sidebarNow() time.Time {
	if a != nil && a.nowFunc != nil {
		return a.nowFunc()
	}
	return time.Now()
}

// threadActivityTime returns the most recent known activity timestamp for th.
// It prefers LastActiveAt / StartedAt and falls back to persisted message /
// step timestamps for legacy threads created before LastActiveUnix existed.
func threadActivityTime(th *Thread) time.Time {
	if th == nil {
		return time.Time{}
	}
	ts := th.LastActiveAt
	if th.StartedAt.After(ts) {
		ts = th.StartedAt
	}
	if !ts.IsZero() {
		return ts
	}
	for _, msg := range th.Messages {
		if msg == nil {
			continue
		}
		if msg.SentAt.After(ts) {
			ts = msg.SentAt
		}
		if msg.finishedAt.After(ts) {
			ts = msg.finishedAt
		}
		if msg.startedAt.After(ts) {
			ts = msg.startedAt
		}
		for _, step := range msg.UsageSteps {
			if step.StartedAtUnix > 0 {
				st := time.Unix(step.StartedAtUnix, 0)
				if st.After(ts) {
					ts = st
				}
			}
		}
	}
	return ts
}

func sortThreadsNewestFirst(threads []*Thread) {
	slices.SortStableFunc(threads, func(x, y *Thread) int {
		tx, ty := threadActivityTime(x), threadActivityTime(y)
		if !tx.Equal(ty) {
			if tx.After(ty) {
				return -1
			}
			return 1
		}
		if x != nil && y != nil && !x.StartedAt.Equal(y.StartedAt) {
			if x.StartedAt.After(y.StartedAt) {
				return -1
			}
			return 1
		}
		if x == nil || y == nil {
			return 0
		}
		return strings.Compare(x.ID, y.ID)
	})
}

// calendarDaysAgo returns the whole-calendar-day difference from ts to now in
// now's timezone without floating-point or DST drift.
func calendarDaysAgo(ts, now time.Time) int {
	loc := now.Location()
	ln := now.In(loc)
	lt := ts.In(loc)
	utcNow := time.Date(ln.Year(), ln.Month(), ln.Day(), 0, 0, 0, 0, time.UTC)
	utcTS := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, time.UTC)
	return int(utcNow.Sub(utcTS) / (24 * time.Hour))
}

func sameLocalDay(a, b time.Time, loc *time.Location) bool {
	la, lb := a.In(loc), b.In(loc)
	return la.Year() == lb.Year() && la.Month() == lb.Month() && la.Day() == lb.Day()
}

func classifySidebarTimeBucket(ts, now time.Time, forRepo, hasItems bool) sidebarTimeBucketSpec {
	if now.IsZero() {
		now = time.Now()
	}
	if ts.IsZero() {
		if forRepo && !hasItems {
			return sidebarTimeBucketSpec{key: "inactive", kind: timeBucketInactive}
		}
		return sidebarTimeBucketSpec{key: "earlier", kind: timeBucketEarlier}
	}
	loc := now.Location()
	ln := now.In(loc)
	lt := ts.In(loc)
	daysAgo := calendarDaysAgo(lt, ln)
	switch {
	case daysAgo <= 0:
		return sidebarTimeBucketSpec{key: "today", kind: timeBucketToday, year: ln.Year(), month: ln.Month()}
	case daysAgo == 1:
		yest := ln.AddDate(0, 0, -1)
		return sidebarTimeBucketSpec{key: "yesterday", kind: timeBucketYesterday, year: yest.Year(), month: yest.Month()}
	case daysAgo < 7:
		return sidebarTimeBucketSpec{key: "last7", kind: timeBucketLast7, year: lt.Year(), month: lt.Month()}
	case daysAgo < 30:
		return sidebarTimeBucketSpec{key: "last30", kind: timeBucketLast30, year: lt.Year(), month: lt.Month()}
	default:
		return sidebarTimeBucketSpec{
			key:   fmt.Sprintf("month-%04d-%02d", lt.Year(), int(lt.Month())),
			kind:  timeBucketMonth,
			year:  lt.Year(),
			month: lt.Month(),
		}
	}
}

func isSidebarCJKLocale(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh-hans", "zh-hant", "zh", "ja", "ko":
		return true
	default:
		return false
	}
}

func sidebarShortMonth(lang string, m time.Month) string {
	idx := int(m) - 1
	if idx < 0 || idx >= 12 {
		return m.String()
	}
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "de":
		months := [...]string{"Jan.", "Feb.", "Mär.", "Apr.", "Mai", "Jun.", "Jul.", "Aug.", "Sep.", "Okt.", "Nov.", "Dez."}
		return months[idx]
	case "fr":
		months := [...]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}
		return months[idx]
	case "es":
		months := [...]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sept", "oct", "nov", "dic"}
		return months[idx]
	default:
		months := [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
		return months[idx]
	}
}

func formatSidebarDateMonthDay(lang string, t time.Time) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh-hans", "zh-hant", "zh", "ja":
		return fmt.Sprintf("%d月%d日", int(t.Month()), t.Day())
	case "ko":
		return fmt.Sprintf("%d월 %d일", int(t.Month()), t.Day())
	case "de":
		return fmt.Sprintf("%d. %s", t.Day(), sidebarShortMonth(lang, t.Month()))
	case "fr", "es":
		return fmt.Sprintf("%d %s", t.Day(), sidebarShortMonth(lang, t.Month()))
	default:
		return fmt.Sprintf("%s %d", sidebarShortMonth(lang, t.Month()), t.Day())
	}
}

func formatSidebarYearMonth(lang string, year int, month time.Month) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh-hans", "zh-hant", "zh", "ja":
		return fmt.Sprintf("%d年%d月", year, int(month))
	case "ko":
		return fmt.Sprintf("%d년 %d월", year, int(month))
	default:
		return fmt.Sprintf("%s %d", sidebarShortMonth(lang, month), year)
	}
}

func formatSidebarDateRange(lang string, oldest, newest time.Time, loc *time.Location) string {
	if oldest.IsZero() && newest.IsZero() {
		return ""
	}
	if oldest.IsZero() {
		oldest = newest
	}
	if newest.IsZero() {
		newest = oldest
	}
	lo, ln := oldest.In(loc), newest.In(loc)
	if sameLocalDay(lo, ln, loc) {
		return formatSidebarDateMonthDay(lang, ln)
	}
	if isSidebarCJKLocale(lang) {
		return fmt.Sprintf("%02d/%02d–%02d/%02d", int(lo.Month()), lo.Day(), int(ln.Month()), ln.Day())
	}
	if lo.Month() == ln.Month() && lo.Year() == ln.Year() {
		if strings.EqualFold(lang, "de") || strings.EqualFold(lang, "fr") || strings.EqualFold(lang, "es") {
			return fmt.Sprintf("%d–%d %s", lo.Day(), ln.Day(), sidebarShortMonth(lang, lo.Month()))
		}
		return fmt.Sprintf("%s %d–%d", sidebarShortMonth(lang, lo.Month()), lo.Day(), ln.Day())
	}
	return fmt.Sprintf("%s–%s", formatSidebarDateMonthDay(lang, lo), formatSidebarDateMonthDay(lang, ln))
}

func formatSidebarRowTime(lang string, ts, now time.Time, kind sidebarTimeBucketKind, includeClockForOlder bool) string {
	if ts.IsZero() {
		return ""
	}
	loc := now.Location()
	lt := ts.In(loc)
	clock := lt.Format("15:04")
	switch kind {
	case timeBucketToday, timeBucketYesterday:
		return clock
	case timeBucketLast7, timeBucketLast30, timeBucketMonth:
		if includeClockForOlder {
			if isSidebarCJKLocale(lang) {
				return fmt.Sprintf("%02d/%02d %s", int(lt.Month()), lt.Day(), clock)
			}
			return fmt.Sprintf("%s · %s", formatSidebarDateMonthDay(lang, lt), clock)
		}
		if isSidebarCJKLocale(lang) {
			return fmt.Sprintf("%02d/%02d", int(lt.Month()), lt.Day())
		}
		return formatSidebarDateMonthDay(lang, lt)
	default:
		return ""
	}
}

func (a *App) sidebarTimeBucketLabel(spec sidebarTimeBucketSpec, now, oldest, newest time.Time) (title, dateHint string) {
	lang := a.lang()
	loc := now.Location()
	ln := now.In(loc)
	switch spec.kind {
	case timeBucketToday:
		return a.t("sidebar.timeGroupToday"), formatSidebarDateMonthDay(lang, ln)
	case timeBucketYesterday:
		return a.t("sidebar.timeGroupYesterday"), formatSidebarDateMonthDay(lang, ln.AddDate(0, 0, -1))
	case timeBucketLast7:
		return a.t("sidebar.timeGroupLast7Days"), formatSidebarDateRange(lang, oldest, newest, loc)
	case timeBucketLast30:
		return a.t("sidebar.timeGroupLast30Days"), formatSidebarDateRange(lang, oldest, newest, loc)
	case timeBucketMonth:
		return formatSidebarYearMonth(lang, spec.year, spec.month), ""
	case timeBucketInactive:
		return a.t("sidebar.timeGroupNoActivity"), ""
	default:
		return a.t("sidebar.timeGroupEarlier"), ""
	}
}

// groupThreadsByTime partitions already-sorted newest-first threads into
// contiguous calendar time buckets with localized titles and concrete dates.
func (a *App) groupThreadsByTime(threads []*Thread, now time.Time) []sidebarThreadTimeGroup {
	if now.IsZero() {
		now = time.Now()
	}
	var groups []sidebarThreadTimeGroup
	type span struct{ oldest, newest time.Time }
	var spans []span
	for _, th := range threads {
		if th == nil {
			continue
		}
		ts := threadActivityTime(th)
		spec := classifySidebarTimeBucket(ts, now, false, true)
		idx := len(groups) - 1
		if idx < 0 || groups[idx].spec.key != spec.key {
			groups = append(groups, sidebarThreadTimeGroup{spec: spec})
			spans = append(spans, span{})
			idx = len(groups) - 1
		}
		groups[idx].threads = append(groups[idx].threads, th)
		groups[idx].times = append(groups[idx].times, ts)
		if !ts.IsZero() {
			if spans[idx].oldest.IsZero() || ts.Before(spans[idx].oldest) {
				spans[idx].oldest = ts
			}
			if spans[idx].newest.IsZero() || ts.After(spans[idx].newest) {
				spans[idx].newest = ts
			}
		}
	}
	for i := range groups {
		groups[i].title, groups[i].dateHint = a.sidebarTimeBucketLabel(groups[i].spec, now, spans[i].oldest, spans[i].newest)
	}
	return groups
}

// groupReposByTime partitions already-sorted recent-activity repos into
// contiguous calendar time buckets based on each repo's latest thread activity.
func (a *App) groupReposByTime(repos []Repo, now time.Time) []sidebarRepoTimeGroup {
	if now.IsZero() {
		now = time.Now()
	}
	type repoAct struct {
		ts    time.Time
		hasTh bool
	}
	byRepo := make(map[string]repoAct, len(repos))
	for _, th := range a.Threads {
		if th == nil || th.RepoID == "" {
			continue
		}
		act := byRepo[th.RepoID]
		act.hasTh = true
		if ts := threadActivityTime(th); ts.After(act.ts) {
			act.ts = ts
		}
		byRepo[th.RepoID] = act
	}

	var groups []sidebarRepoTimeGroup
	type span struct{ oldest, newest time.Time }
	var spans []span
	for _, repo := range repos {
		act := byRepo[repo.ID]
		spec := classifySidebarTimeBucket(act.ts, now, true, act.hasTh)
		idx := len(groups) - 1
		if idx < 0 || groups[idx].spec.key != spec.key {
			groups = append(groups, sidebarRepoTimeGroup{spec: spec})
			spans = append(spans, span{})
			idx = len(groups) - 1
		}
		groups[idx].repos = append(groups[idx].repos, repo)
		if !act.ts.IsZero() {
			if spans[idx].oldest.IsZero() || act.ts.Before(spans[idx].oldest) {
				spans[idx].oldest = act.ts
			}
			if spans[idx].newest.IsZero() || act.ts.After(spans[idx].newest) {
				spans[idx].newest = act.ts
			}
		}
	}
	for i := range groups {
		groups[i].title, groups[i].dateHint = a.sidebarTimeBucketLabel(groups[i].spec, now, spans[i].oldest, spans[i].newest)
	}
	return groups
}

func (a *App) renderSidebarTimeGroupHeader(
	pal components.Palette,
	scope, key, title, dateHint string,
	count int,
	first, collapsed, hasUnread bool,
	onToggle func(),
) {
	topPad := float32(9)
	if first {
		topPad = 4
	}
	ui.Box().Key("time-grp-wrap-"+scope+"-"+key).Style(
		s.Width(s.Fill),
		s.Padding(topPad, 0, 2, 0),
	).Children(func() {
		btn := ui.ButtonBase().Group().
			Key("time-grp-hdr-"+scope+"-"+key).
			Label(title).
			Tooltip(a.tf("sidebar.toggleTimeGroup", map[string]any{"group": title})).
			Style(
				s.Width(s.Fill),
				s.Height(22),
				s.Padding(0, 8),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(6),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			OnClick(func() {
				if onToggle != nil {
					onToggle()
				}
			})
		btn.Children(func() {
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(title).Style(
					s.FontSize(11),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.TextMuted.Alpha(0.88)),
					s.SingleLine(true),
				)
				if collapsed && hasUnread {
					ui.Box().Style(
						s.Width(5.5),
						s.Height(5.5),
						s.Radius(components.RadiusPill),
						s.Background(pal.Unread),
						s.NoShrink(true),
					)
				}
				if collapsed && count > 0 {
					ui.Textf("%d", count).Style(
						s.FontSize(10),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.TextMuted),
						s.Opacity(0.55),
						s.SingleLine(true),
						s.NoShrink(true),
					)
				}
				chevAttrs := []s.Attr{
					s.Width(12),
					s.Height(12),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.NoShrink(true),
					ui.Animate(&ui.Transition{Animation: components.AnimFast, Opacity: true}),
				}
				if collapsed {
					chevAttrs = append(chevAttrs, s.Opacity(0.68))
				} else {
					chevAttrs = append(chevAttrs, s.Opacity(0), s.GroupHover(s.Opacity(0.75)))
				}
				ui.Box().Style(chevAttrs...).Children(func() {
					components.AnimatedChevron(icons.chevronR, !collapsed, 10.5, pal.IconMuted)
				})
			})
			if dateHint != "" {
				ui.Text(dateHint).Style(
					s.FontSize(10),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted),
					s.Opacity(0.54),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			}
		})
	})
}
