package mycodeui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/core"
	"mycode/internal/visualization"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// Operate on prose blocks, not the saved transcript. This also keeps tool
// offsets, copied Markdown, fenced examples and user prompts unchanged.
func (a *App) renderVisualizationParagraph(d *parser.Document, i int, pane *ChatPane, th *Thread, messageID string) bool {
	if th == nil {
		return false
	}
	refs := visualization.ParagraphReferences(d, i)
	if len(refs) == 0 {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(d.Lines(i), "\n"), "\n")
	key := fmt.Sprintf("viz-%s-%s-%d", th.ID, messageID, i)
	if pane != nil {
		key += "-" + pane.ID
		if tab := pane.currentTab(); tab != nil {
			key += "-" + tab.ID
		}
	}
	ui.Column().Key(key).Style(s.AlignSelf(s.Stretch), s.Gap(10)).Children(func() {
		start := 0
		prose := func(end int) {
			if start >= end {
				return
			}
			text := escapeLeadingParagraphBlockSyntax(lines[start:end])
			markdown.View(text, a.markdownLinkOptions(&a.MarkdownOpts, pane, th)).
				Key(fmt.Sprintf("%s-text-%d", key, start)).Style(s.FontWeight(components.WeightRegular))
		}
		for n := range lines {
			if ref, ok := refs[n]; ok {
				prose(n)
				if ref.Path != "" {
					a.renderVisualization(fmt.Sprintf("%s-%d", key, n), th, messageID, ref)
				}
				start = n + 1
			}
		}
		prose(len(lines))
	})
	return true
}

type visualizationPreview struct {
	archived bool
	document string
	snapshot *diagramCacheEntry
}

func (a *App) loadVisualization(ctx context.Context, profile, thread, message, root string, ref visualization.Reference, dark, capture bool) *visualizationPreview {
	fragment, archived, err := core.VisualizationSource(ctx, profile, thread, message, root, ref)
	if err != nil {
		return &visualizationPreview{}
	}
	doc := visualization.Document(fragment, ref, dark)
	select {
	case snapshotSlot <- struct{}{}:
		defer func() { <-snapshotSlot }()
	case <-ctx.Done():
		return nil
	}
	key := diagramCacheKey{kind: "visualize", dark: dark, src: fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))}
	snapshot := a.diagramCache.getOrBuild(key, func() *diagramCacheEntry {
		if !capture || ctx.Err() != nil {
			return nil
		}
		return visualizationSnapshot(ctx, doc, ref.Mode == "wide")
	})
	return &visualizationPreview{document: doc, snapshot: snapshot, archived: archived}
}

func (a *App) renderVisualization(key string, th *Thread, messageID string, ref visualization.Reference) {
	pal := components.AdaptivePalette()
	retry := ui.NewSignal(0)
	components.Card(pal).Key(key).Style(s.Overflow(s.Clip)).Children(func() {
		ui.Dynamic(func() {
			_ = retry.Get()
			dark := a.isDarkThemeActive()
			ctx, cancel := context.WithCancel(context.Background())
			ui.OnCleanup(cancel)
			result := ui.NewSignal[*visualizationPreview](nil)
			profile, thread, root := a.PrefsPath, th.ID, th.WorktreePath
			if a.Win == nil {
				result.Set(a.loadVisualization(ctx, profile, thread, messageID, root, ref, dark, false))
			} else {
				go func() {
					p := a.loadVisualization(ctx, profile, thread, messageID, root, ref, dark, true)
					if ctx.Err() != nil {
						return
					}
					a.postOnUI(func() {
						if ctx.Err() == nil {
							result.Set(p)
						}
					})
				}()
			}
			ui.Dynamic(func() {
				_ = a.sig.locale.Get()
				p := result.Get()
				title := ref.Title
				if title == "" {
					title = a.t("chat.visualization")
				}
				open := func() { a.openHTMLVisualization(th, messageID, ref) }
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 12), s.Align(s.Center), s.Gap(8), s.Background(pal.SurfaceMuted)).Children(func() {
					ui.Icon(icons.globe).Style(s.FontSize(15), s.TextColor(pal.TextSecondary), s.NoShrink(true))
					ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					if p != nil && p.document != "" {
						label := "chat.assetLive"
						if p.archived {
							label = "chat.assetArchived"
						}
						ui.Text(a.t(label)).Style(s.FontSize(11), s.SingleLine(true), s.TextColor(pal.TextSecondary))
						components.GhostButton(pal, a.t("chat.openVisualization"), icons.globe, pal.Link, false).Key(key + "-open").OnClick(open)
					} else if p != nil {
						components.GhostButton(pal, a.t("image.retry"), icons.refresh, pal.Link, false).Key(key + "-retry").OnClick(func() { retry.Set(retry.Peek() + 1) })
					}
				})
				switch {
				case p == nil:
					ui.Text(a.t("chat.visualizationLoading")).Style(s.Padding(14), s.TextColor(pal.TextSecondary), s.FontSize(13))
				case p.document == "":
					ui.Text(a.t("chat.visualizationUnavailable")).Style(s.Padding(14), s.TextColor(pal.TextSecondary), s.FontSize(13))
				case p.snapshot != nil && p.snapshot.bmp != nil:
					img := p.snapshot
					ui.Image(func() ui.ImageSource { return img.bmp }).Fit(ui.Contain).Key(key+"-image").Label(title).
						Style(s.Width(s.Fill), s.Height(s.Auto), s.AspectRatio(img.w/img.h), s.Cursor(s.CursorPointer)).OnClick(open)
				}
			})
		})
	})
}

func (a *App) openVisualization(document string) {
	open := a.openURLFunc
	if a.Win == nil && open == nil {
		return
	}
	launch := func() {
		file, err := os.CreateTemp("", "mycode-*.html")
		if err == nil {
			path := file.Name()
			_, err = file.WriteString(document)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
			if err == nil {
				if open != nil {
					open(path)
					_ = os.Remove(path)
					return
				}
				err = mygo.Shell.OpenPath(path)
			}
			if err == nil {
				time.AfterFunc(10*time.Minute, func() { _ = os.Remove(path) })
				return
			}
			_ = os.Remove(path)
		}
		a.runOnUI(func() { a.toast(a.t("chat.visualizationUnavailable")) })
	}
	if a.Win == nil {
		launch()
		return
	}
	go launch()
}
