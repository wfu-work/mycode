package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func (n *notifyPlugin) channelSummaryLocked() (configured, active int) {
	for _, meta := range allChannels {
		if ch, ok := n.channels[meta.ID]; ok && ch.isConfigured() {
			configured++
			if ch.Enabled {
				active++
			}
		}
	}
	return configured, active
}

func (n *notifyPlugin) renderView(req sdui.ViewRequest) *sdui.UIResponse {
	n.mu.RLock()
	uiSt := n.ui
	trig := n.triggers
	stats := n.stats
	channels := make(map[channelKind]channelConfig, len(n.channels))
	for k, v := range n.channels {
		channels[k] = v
	}
	history := append([]deliveryRecord(nil), n.history...)
	configured, active := n.channelSummaryLocked()
	n.mu.RUnlock()

	if !isValidChannel(uiSt.SelectedChannel) {
		uiSt.SelectedChannel = channelFeishu
	}

	var children []sdui.UINode
	if req.Kind != "settings" {
		children = append(children, sdui.PageHeader(
			"nb-hdr",
			sdui.Bi("通知机器人", "Notify Bots"),
			sdui.Bi("统一 Webhook 通知推送中心：支持飞书、钉钉、企业微信、Slack 与 Discord 富文本卡片推送与触发规则管理", "Webhook notification center for Feishu, DingTalk, WeCom, Slack, and Discord"),
		))
	}

	// Top status pill + segmented tabs + quick Test All action
	pillText := sdui.Bi("待配置渠道", "No Channels")
	pillTone := sdui.ToneNeutral
	if active > 0 {
		pillText = sdui.Bi(fmt.Sprintf("%d / %d 已启用", active, len(allChannels)), fmt.Sprintf("%d / %d Active", active, len(allChannels)))
		pillTone = sdui.ToneSuccess
	} else if configured > 0 {
		pillText = sdui.Bi(fmt.Sprintf("%d 个已暂停", configured), fmt.Sprintf("%d Paused", configured))
		pillTone = sdui.ToneWarning
	}

	children = append(children, sdui.Row(
		"nb-top-nav", 10, "space-between", "center",
		fitRow(
			"nb-top-left", 0, "start", "center",
			sdui.Segmented(
				"nb-tab-seg",
				"nb_active_tab",
				[]any{
					sdui.Bi(fmt.Sprintf("通知渠道 (%d/%d)", active, len(allChannels)), fmt.Sprintf("Channels (%d/%d)", active, len(allChannels))),
					sdui.Bi("触发规则", "Triggers"),
					sdui.Bi(fmt.Sprintf("推送记录 (%d)", len(history)), fmt.Sprintf("Logs (%d)", len(history))),
				},
				uiSt.ActiveTab,
				"switch_tab",
			),
		),
		fitRow(
			"nb-top-right", 8, "end", "center",
			sdui.StatusPillL("nb-status-pill", pillText, pillTone),
			sdui.UINode{
				ID:       "nb-test-all-btn",
				Kind:     sdui.NodeButton,
				ActionID: "send_test_alert",
				Props: map[string]any{
					"label":    sdui.Bi("全部测试", "Test All"),
					"variant":  "secondary",
					"icon":     "send",
					"disabled": active == 0,
				},
			},
		),
	))

	switch uiSt.ActiveTab {
	case 1:
		children = append(children, n.renderTriggersTab(trig))
	case 2:
		children = append(children, n.renderHistoryTab(history, stats))
	default:
		children = append(children, n.renderChannelsTab(uiSt, channels, trig, stats, configured, active))
	}

	root := sdui.Column("notify-bots-root", 14, children...)
	return &sdui.UIResponse{Root: &root}
}

func (n *notifyPlugin) renderChannelsTab(uiSt uiState, channels map[channelKind]channelConfig, trig triggerConfig, stats deliveryStats, configured, active int) sdui.UINode {
	// 3 concise, non-truncating KPI cards
	k1Tone := sdui.ToneNeutral
	var k1Delta any = sdui.Bi("待配置", "Setup")
	if active > 0 {
		k1Tone = sdui.ToneAccent
		k1Delta = sdui.Bi("已就绪", "Ready")
	} else if configured > 0 {
		k1Tone = sdui.ToneWarning
		k1Delta = sdui.Bi("已暂停", "Paused")
	}

	var k2Delta any
	totalAttempts := stats.Sent + stats.Failed
	if totalAttempts > 0 {
		rate := int(float64(stats.Sent) * 100 / float64(totalAttempts))
		k2Delta = sdui.Bi(fmt.Sprintf("成功率 %d%%", rate), fmt.Sprintf("%d%% OK", rate))
	}
	var k2Caption any = sdui.Bi("尚未发送任何通知", "No alerts delivered yet")
	if strings.TrimSpace(stats.Last) != "" {
		k2Caption = stats.Last
	}

	k3Tone := sdui.ToneNeutral
	var k3Delta any
	if stats.Failed > 0 {
		k3Tone = sdui.ToneWarning
		k3Delta = sdui.Bi(fmt.Sprintf("失败 %d 次", stats.Failed), fmt.Sprintf("%d failed", stats.Failed))
	} else if strings.TrimSpace(trig.RepoFilter) != "" {
		k3Tone = sdui.ToneAccent
		k3Delta = sdui.Bi("按仓库过滤", "Filtered")
	}

	kpis := sdui.Grid(
		"nb-kpis", 3, 10,
		kpiCard(
			"nb-k1",
			sdui.Bi("已启用渠道", "Active Channels"),
			fmt.Sprintf("%d / %d", active, len(allChannels)),
			k1Delta,
			sdui.Bi("飞书 · 钉钉 · 企微 · Slack · Discord", "Feishu · DingTalk · WeCom · Slack · Discord"),
			k1Tone,
		),
		kpiCard(
			"nb-k2",
			sdui.Bi("累计成功推送", "Delivered"),
			fmt.Sprintf("%d", stats.Sent),
			k2Delta,
			k2Caption,
			sdui.ToneSuccess,
		),
		kpiCard(
			"nb-k3",
			sdui.Bi("触发策略", "Trigger Policy"),
			formatTriggerSummary(trig),
			k3Delta,
			sdui.Bi("域名白名单 + 加签安全校验", "Host allowlist & HMAC signing"),
			k3Tone,
		),
	)

	// Left rail: 5 official brand channel pills matching IM Channels style
	railItems := make([]sdui.UINode, 0, len(allChannels))
	for _, meta := range allChannels {
		ch := channels[meta.ID]
		props := map[string]any{
			"title":     sdui.Bi(meta.NameZH, meta.NameEN),
			"icon":      meta.Icon,
			"icon_size": 22.0,
			"variant":   "channel_pill",
			"selected":  uiSt.SelectedChannel == meta.ID,
		}
		if ch.isActive() {
			props["dot_tone"] = string(sdui.ToneSuccess)
		} else if ch.isConfigured() {
			props["dot_tone"] = string(sdui.ToneWarning)
		}
		railItems = append(railItems, sdui.UINode{
			ID:       "nb-rail-" + string(meta.ID),
			Kind:     sdui.NodeListItem,
			ActionID: "select_channel:" + string(meta.ID),
			Tone:     sdui.ToneAccent,
			Props:    props,
		})
	}
	leftRail := sdui.Column("nb-rail", 7, railItems...)

	// Right pane: active platform detail card + setup guide card
	meta := channelMetaByID(uiSt.SelectedChannel)
	ch := channels[meta.ID]
	editing := uiSt.EditingChannel == meta.ID || !ch.isConfigured()

	rightPane := sdui.Column(
		"nb-detail-pane", 12,
		n.renderChannelCard(meta, ch, editing),
		renderGuideCard(meta),
	)

	split := sdui.UINode{
		ID:   "nb-split-workspace",
		Kind: sdui.NodeSplitPane,
		Props: map[string]any{
			"left_width": 174.0,
			"gap":        14.0,
		},
		Children: []sdui.UINode{leftRail, rightPane},
	}

	return sdui.Column("nb-channels-tab", 14, kpis, split)
}

func (n *notifyPlugin) renderChannelCard(meta channelMeta, ch channelConfig, editing bool) sdui.UINode {
	badgeTxt := sdui.Bi("未配置", "Not Configured")
	badgeTone := sdui.ToneNeutral
	if ch.isActive() {
		badgeTxt = sdui.Bi("运行正常", "Active")
		badgeTone = sdui.ToneSuccess
	} else if ch.isConfigured() {
		badgeTxt = sdui.Bi("已暂停", "Paused")
		badgeTone = sdui.ToneWarning
	}

	var cardChildren []sdui.UINode
	idSuffix := string(meta.ID)

	if !editing && ch.isConfigured() {
		// Configured read-only overview matching IM Channels card aesthetics
		lastPushStr := "尚未推送"
		lastPushTone := sdui.ToneNeutral
		if !ch.LastSentAt.IsZero() {
			if ch.LastStatus == "ok" {
				lastPushStr = ch.LastSentAt.Local().Format("01-02 15:04:05") + " · 成功"
				lastPushTone = sdui.ToneSuccess
			} else {
				lastPushStr = ch.LastSentAt.Local().Format("01-02 15:04:05") + " · 失败"
				lastPushTone = sdui.ToneWarning
			}
		}

		cardChildren = append(cardChildren,
			sdui.Grid(
				"nb-ch-metrics-"+idSuffix, 2, 10,
				sdui.Inset(
					"nb-ch-fmt-"+idSuffix,
					sdui.TextL("nb-ch-fmt-l-"+idSuffix, sdui.Bi("消息格式", "Card Format"), 11, "regular", true, ""),
					sdui.TextL("nb-ch-fmt-v-"+idSuffix, sdui.Bi(meta.FormatZH, meta.FormatEN), 13, "semibold", false, ""),
				),
				sdui.Inset(
					"nb-ch-last-"+idSuffix,
					sdui.TextL("nb-ch-last-l-"+idSuffix, sdui.Bi("最近推送", "Last Delivery"), 11, "regular", true, ""),
					sdui.UINode{
						ID:   "nb-ch-last-v-" + idSuffix,
						Kind: sdui.NodeText,
						Tone: lastPushTone,
						Props: map[string]any{
							"text":   lastPushStr,
							"size":   12.5,
							"weight": "semibold",
							"mono":   true,
						},
					},
				),
			),
		)

		urlHeaderRight := sdui.BadgeL("nb-ch-host-b-"+idSuffix, meta.HostSummary, sdui.ToneNeutral)
		if meta.SupportsSign {
			if strings.TrimSpace(ch.Secret) != "" {
				urlHeaderRight = sdui.BadgeL("nb-ch-sign-b-"+idSuffix, sdui.Bi("已开启加签校验", "HMAC Signed"), sdui.ToneSuccess)
			} else {
				urlHeaderRight = sdui.BadgeL("nb-ch-sign-b-"+idSuffix, sdui.Bi("未开启加签", "Unsigned"), sdui.ToneNeutral)
			}
		}

		cardChildren = append(cardChildren,
			sdui.Inset(
				"nb-ch-url-box-"+idSuffix,
				sdui.Row(
					"nb-ch-url-hdr-"+idSuffix, 8, "space-between", "center",
					sdui.TextL("nb-ch-url-l-"+idSuffix, sdui.Bi("Webhook 地址", "Webhook URL"), 11, "regular", true, ""),
					urlHeaderRight,
				),
				sdui.UINode{
					ID:   "nb-ch-url-v-" + idSuffix,
					Kind: sdui.NodeText,
					Props: map[string]any{
						"text":   maskWebhookURL(ch.WebhookURL),
						"size":   12.5,
						"weight": "medium",
						"mono":   true,
					},
				},
			),
		)

		if strings.TrimSpace(ch.LastError) != "" {
			cardChildren = append(cardChildren,
				sdui.TextL("nb-ch-err-"+idSuffix, sdui.Bi("最近失败原因："+ch.LastError, "Last error: "+ch.LastError), 11.5, "regular", false, sdui.ToneWarning),
			)
		}

		toggleLbl := sdui.Bi("暂停", "Pause")
		if !ch.Enabled {
			toggleLbl = sdui.Bi("启用", "Enable")
		}
		cardChildren = append(cardChildren,
			sdui.Row(
				"nb-ch-actions-"+idSuffix, 8, "space-between", "center",
				fitRow(
					"nb-ch-left-acts-"+idSuffix, 4, "start", "center",
					sdui.UINode{
						ID:       "nb-ch-edit-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "edit_channel:" + idSuffix,
						Props:    map[string]any{"label": sdui.Bi("编辑配置", "Edit"), "variant": "ghost", "icon": "edit"},
					},
					sdui.UINode{
						ID:       "nb-ch-toggle-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "toggle_channel:" + idSuffix,
						Props:    map[string]any{"label": toggleLbl, "variant": "ghost", "icon": "power"},
					},
				),
				fitRow(
					"nb-ch-right-acts-"+idSuffix, 8, "end", "center",
					sdui.UINode{
						ID:       "nb-ch-test-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "test_channel:" + idSuffix,
						Props:    map[string]any{"label": sdui.Bi("发送测试", "Send Test"), "variant": "secondary", "icon": "send"},
					},
					sdui.UINode{
						ID:       "nb-ch-remove-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "remove_channel:" + idSuffix,
						Props:    map[string]any{"label": sdui.Bi("移除", "Remove"), "variant": "danger_outline"},
					},
				),
			),
		)
	} else {
		// Inline setup / edit form right inside the brand card
		urlPlaceholder := meta.Placeholder
		if ch.isConfigured() {
			urlPlaceholder = "留空保留已保存地址：" + maskWebhookURL(ch.WebhookURL)
		}
		cardChildren = append(cardChildren,
			sdui.UINode{
				ID:      "nb-in-url-" + idSuffix,
				Kind:    sdui.NodeInput,
				BindKey: "nb_url_" + idSuffix,
				Props: map[string]any{
					"label":       sdui.Bi("Webhook 地址（必填）", "Webhook URL (Required)"),
					"placeholder": urlPlaceholder,
					"value":       "",
				},
			},
		)

		if meta.SupportsSign {
			secPlaceholder := "留空表示未开启机器人签名校验"
			if strings.TrimSpace(ch.Secret) != "" {
				secPlaceholder = "已保存加签密钥（留空保留原密钥，输入新密钥覆盖）"
			}
			cardChildren = append(cardChildren,
				sdui.UINode{
					ID:      "nb-in-sec-" + idSuffix,
					Kind:    sdui.NodeSecretInput,
					BindKey: "nb_sec_" + idSuffix,
					Props: map[string]any{
						"label":       sdui.Bi("加签密钥（可选，HMAC-SHA256 安全校验）", "Signing Secret (Optional, HMAC-SHA256)"),
						"placeholder": secPlaceholder,
						"value":       "",
					},
				},
			)
		}

		defaultEnabled := true
		if ch.isConfigured() {
			defaultEnabled = ch.Enabled
		}
		cardChildren = append(cardChildren,
			switchRow(
				"nb-in-en-"+idSuffix,
				"nb_en_"+idSuffix,
				sdui.Bi("保存后立即启用该渠道", "Enable this channel"),
				sdui.Bi("启用后将按「触发规则」自动接收 Agent 回合与 PR 卡片通知", "Automatically receives alerts matching your Trigger rules"),
				defaultEnabled,
			),
		)

		var formBtns []sdui.UINode
		if ch.isConfigured() {
			formBtns = append(formBtns, sdui.UINode{
				ID:       "nb-edit-cancel-" + idSuffix,
				Kind:     sdui.NodeButton,
				ActionID: "cancel_edit",
				Props:    map[string]any{"label": sdui.Bi("取消", "Cancel"), "variant": "ghost"},
			})
			if meta.SupportsSign && strings.TrimSpace(ch.Secret) != "" {
				formBtns = append(formBtns, sdui.UINode{
					ID:       "nb-clear-sec-" + idSuffix,
					Kind:     sdui.NodeButton,
					ActionID: "clear_secret:" + idSuffix,
					Props:    map[string]any{"label": sdui.Bi("清除加签密钥", "Clear Secret"), "variant": "ghost"},
				})
			}
		}
		formBtns = append(formBtns,
			sdui.UINode{
				ID:       "nb-save-test-" + idSuffix,
				Kind:     sdui.NodeButton,
				ActionID: "save_and_test:" + idSuffix,
				Props:    map[string]any{"label": sdui.Bi("保存并测试", "Save & Test"), "variant": "secondary", "icon": "send"},
			},
			sdui.UINode{
				ID:       "nb-save-only-" + idSuffix,
				Kind:     sdui.NodeButton,
				ActionID: "save_channel:" + idSuffix,
				Props:    map[string]any{"label": sdui.Bi("保存配置", "Save"), "variant": "accent", "icon": "check_circle"},
			},
		)
		cardChildren = append(cardChildren, sdui.Row("nb-form-acts-"+idSuffix, 8, "end", "center", formBtns...))
	}

	return sdui.UINode{
		ID:   "nb-ch-card-" + idSuffix,
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":       "tonal",
			"icon":          meta.Icon,
			"icon_size":     36.0,
			"title":         sdui.Bi(meta.NameZH, meta.NameEN),
			"subtitle":      sdui.Bi(meta.FormatZH+" · 允许域名 "+strings.Join(meta.Hosts, " / "), meta.FormatEN+" · "+strings.Join(meta.Hosts, " / ")),
			"subtitle_mono": false,
			"badge":         badgeTxt,
			"badge_tone":    string(badgeTone),
			"badge_dot":     true,
		},
		Children: cardChildren,
	}
}

func renderGuideCard(meta channelMeta) sdui.UINode {
	steps := make([]sdui.UINode, 0, len(meta.GuideZH))
	for i := range meta.GuideZH {
		en := meta.GuideZH[i]
		if i < len(meta.GuideEN) {
			en = meta.GuideEN[i]
		}
		steps = append(steps, sdui.TextL(
			fmt.Sprintf("nb-g-%s-%d", meta.ID, i),
			sdui.Bi(meta.GuideZH[i], en),
			12, "regular", true, "",
		))
	}
	return sdui.UINode{
		ID:   "nb-guide-card-" + string(meta.ID),
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":    "quiet",
			"title":      sdui.Bi("如何获取 "+meta.NameZH+" Webhook", "How to get "+meta.NameEN+" Webhook"),
			"badge":      meta.HostSummary,
			"badge_tone": string(sdui.ToneNeutral),
			"padding":    14.0,
			"gap":        6.0,
		},
		Children: steps,
	}
}

func (n *notifyPlugin) renderTriggersTab(trig triggerConfig) sdui.UINode {
	eventsCard := sdui.UINode{
		ID:   "nb-trig-events-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("事件触发条件", "Event Triggers"),
			"subtitle": sdui.Bi("控制哪些 MyCode 工作流事件会自动推送到已启用的 Webhook 通知渠道。", "Choose which MyCode workflow events trigger alerts across enabled channels."),
		},
		Children: []sdui.UINode{
			switchRow(
				"nb-trig-turn",
				"trig_on_turn",
				sdui.Bi("智能体回合完成时发送通知", "Notify when agent turns complete"),
				sdui.Bi("每当 Agent 完成一轮任务后，推送任务状态、分支与智能体摘要卡片", "Push a summary card with branch, provider, and outcome after each turn"),
				trig.NotifyOnTurn,
			),
			switchRow(
				"nb-trig-err",
				"trig_only_err",
				sdui.Bi("仅在异常或失败时提醒（静默成功回合）", "Only alert on failures or interruptions"),
				sdui.Bi("开启后忽略正常完成的回合，仅在报错、超时或异常中断时发送通知，避免高频打扰", "Suppress routine successful turns and notify only on errors or timeouts"),
				trig.OnlyOnError,
			),
			switchRow(
				"nb-trig-pr",
				"trig_on_pr",
				sdui.Bi("创建 Pull Request 前发送提醒", "Notify before creating Pull Requests"),
				sdui.Bi("在发起 PR 时自动推送当前分支与目标基线分支提醒", "Send an alert with source and target branch details before PR creation"),
				trig.NotifyOnPR,
			),
		},
	}

	templateCard := sdui.UINode{
		ID:   "nb-trig-tpl-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("卡片标题与仓库过滤", "Card Prefix & Repository Filter"),
			"subtitle": sdui.Bi("可统一添加消息前缀用于区分环境或触发钉钉关键词，亦可限定仅指定仓库触发推送。", "Customize the alert title prefix (useful for DingTalk keyword bots) and optional repository allowlist."),
		},
		Children: []sdui.UINode{
			sdui.Grid(
				"nb-trig-grid", 2, 12,
				sdui.UINode{
					ID:      "nb-trig-prefix",
					Kind:    sdui.NodeInput,
					BindKey: "trig_prefix",
					Props: map[string]any{
						"label":       sdui.Bi("消息标题前缀（可选）", "Alert Title Prefix (Optional)"),
						"placeholder": "[MyCode]",
						"value":       trig.TitlePrefix,
					},
				},
				sdui.UINode{
					ID:      "nb-trig-repos",
					Kind:    sdui.NodeInput,
					BindKey: "trig_repos",
					Props: map[string]any{
						"label":       sdui.Bi("仅以下仓库触发（逗号分隔，留空表示全部）", "Repository Filter (comma-separated, blank = all)"),
						"placeholder": "例如：mycode, api-server",
						"value":       trig.RepoFilter,
					},
				},
			),
			sdui.Row(
				"nb-trig-save-row", 8, "end", "center",
				sdui.UINode{
					ID:       "nb-trig-save",
					Kind:     sdui.NodeButton,
					ActionID: "save_triggers",
					Props:    map[string]any{"label": sdui.Bi("保存触发规则", "Save Rules"), "variant": "accent", "icon": "check_circle"},
				},
			),
		},
	}

	return sdui.Column("nb-triggers-tab", 12, eventsCard, templateCard)
}

func (n *notifyPlugin) renderHistoryTab(history []deliveryRecord, stats deliveryStats) sdui.UINode {
	rows := make([][]any, 0, len(history))
	for _, rec := range history {
		meta := channelMetaByID(rec.Channel)
		statusCell := map[string]any{"text": sdui.Bi("成功", "OK"), "badge": true, "tone": string(sdui.ToneSuccess)}
		if !rec.OK {
			statusCell = map[string]any{"text": sdui.Bi("失败", "Failed"), "badge": true, "tone": string(sdui.ToneDanger)}
		}
		rows = append(rows, []any{
			map[string]any{"text": rec.Time.Local().Format("01-02 15:04:05"), "mono": true, "muted": true},
			map[string]any{"text": sdui.Bi(meta.NameZH, meta.NameEN), "weight": "medium"},
			map[string]any{"text": truncateRunes(rec.Title, 36), "tooltip": rec.Title},
			statusCell,
			map[string]any{"text": truncateRunes(rec.Detail, 34), "mono": true, "muted": rec.OK, "tooltip": rec.Detail},
		})
	}

	cardChildren := []sdui.UINode{
		sdui.DataTableL(
			"nb-log-table",
			[]any{
				sdui.Bi("时间", "Time"),
				sdui.Bi("渠道", "Channel"),
				sdui.Bi("通知标题", "Title"),
				sdui.Bi("状态", "Status"),
				sdui.Bi("回执详情", "Detail"),
			},
			rows,
			map[string]any{
				"column_weights": []any{0.95, 0.9, 1.45, 0.65, 1.35},
				"compact":        true,
				"empty_title":    sdui.Bi("暂无推送记录", "No delivery logs yet"),
				"empty_subtitle": sdui.Bi("在「通知渠道」配置 Webhook 后点击「发送测试」，或等待 Agent 任务完成即可在此查看推送回执。", "Configure a webhook channel and click Send Test to verify delivery receipts here."),
			},
		),
	}

	if len(history) > 0 || stats.Sent > 0 || stats.Failed > 0 {
		cardChildren = append(cardChildren,
			sdui.Row(
				"nb-log-footer", 8, "space-between", "center",
				sdui.TextL(
					"nb-log-summary",
					sdui.Bi(
						fmt.Sprintf("累计成功 %d 次 · 失败 %d 次（保留最近 %d 条回执）", stats.Sent, stats.Failed, maxHistoryRecords),
						fmt.Sprintf("Total %d delivered · %d failed (keeps latest %d)", stats.Sent, stats.Failed, maxHistoryRecords),
					),
					11.5, "regular", true, "",
				),
				fitRow(
					"nb-log-acts", 8, "end", "center",
					sdui.UINode{
						ID:       "nb-log-clear",
						Kind:     sdui.NodeButton,
						ActionID: "clear_history",
						Props:    map[string]any{"label": sdui.Bi("清空记录", "Clear Logs"), "variant": "danger_outline"},
					},
				),
			),
		)
	}

	return sdui.CardL(
		"nb-log-card",
		sdui.Bi("最近推送记录", "Recent Delivery Log"),
		sdui.Bi("记录每次 Webhook 卡片推送的 HTTP 状态码、平台接口校验结果与往返耗时，便于快速排障。", "Audits every webhook dispatch with HTTP status, platform API error check, and latency."),
		fmt.Sprintf("%d", len(history)),
		sdui.ToneNeutral,
		cardChildren...,
	)
}

func (n *notifyPlugin) handleUIEvent(ctx context.Context, ev sdui.UIEvent) *sdui.UIResponse {
	viewReq := sdui.ViewRequest{ViewID: "settings:channels", Kind: "settings", Route: "channels"}
	var toast *sdui.ToastMessage

	strVal := func(k string) string {
		if ev.FormValues == nil {
			return ""
		}
		if v, ok := ev.FormValues[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	intVal := func(k string, fallback int) int {
		if ev.FormValues == nil {
			return fallback
		}
		switch v := ev.FormValues[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case string:
			if x, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return x
			}
		}
		return fallback
	}
	boolVal := func(k string, fallback bool) bool {
		if ev.FormValues == nil {
			return fallback
		}
		if v, ok := ev.FormValues[k].(bool); ok {
			return v
		}
		return fallback
	}

	saveChannel := func(kind channelKind) (bool, string) {
		id := string(kind)
		rawURL := strVal("nb_url_" + id)
		rawSec := strVal("nb_sec_" + id)

		n.mu.RLock()
		existing := n.channels[kind]
		n.mu.RUnlock()

		finalURL := rawURL
		if finalURL == "" {
			finalURL = existing.WebhookURL
		}
		if err := n.validateWebhookURL(kind, finalURL); err != nil {
			return false, err.Error()
		}
		finalSec := rawSec
		if finalSec == "" {
			finalSec = existing.Secret
		}
		defaultEn := true
		if existing.isConfigured() {
			defaultEn = existing.Enabled
		}
		enabled := boolVal("nb_en_"+id, defaultEn)

		existing.WebhookURL = strings.TrimSpace(finalURL)
		existing.Secret = strings.TrimSpace(finalSec)
		existing.Enabled = enabled
		existing.UpdatedAt = time.Now().UTC()

		n.mu.Lock()
		n.channels[kind] = existing
		n.ui.SelectedChannel = kind
		n.ui.EditingChannel = ""
		n.mu.Unlock()
		n.savePersisted(ctx)
		return true, ""
	}

	switch {
	case ev.ActionID == "switch_tab":
		idx := intVal("nb_active_tab", 0)
		if idx >= 0 && idx <= 2 {
			n.mu.Lock()
			n.ui.ActiveTab = idx
			n.mu.Unlock()
		}

	case strings.HasPrefix(ev.ActionID, "select_channel:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "select_channel:"))
		if isValidChannel(kind) {
			n.mu.Lock()
			n.ui.SelectedChannel = kind
			n.ui.EditingChannel = ""
			n.mu.Unlock()
		}

	case strings.HasPrefix(ev.ActionID, "edit_channel:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "edit_channel:"))
		if isValidChannel(kind) {
			n.mu.Lock()
			n.ui.SelectedChannel = kind
			n.ui.EditingChannel = kind
			n.mu.Unlock()
		}

	case ev.ActionID == "cancel_edit":
		n.mu.Lock()
		n.ui.EditingChannel = ""
		n.mu.Unlock()

	case strings.HasPrefix(ev.ActionID, "clear_secret:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "clear_secret:"))
		if isValidChannel(kind) {
			n.mu.Lock()
			if ch, ok := n.channels[kind]; ok {
				ch.Secret = ""
				ch.UpdatedAt = time.Now().UTC()
				n.channels[kind] = ch
			}
			n.mu.Unlock()
			n.savePersisted(ctx)
			toast = sdui.ToastBi("已清除加签密钥", "Signing secret cleared", sdui.ToneNeutral)
		}

	case strings.HasPrefix(ev.ActionID, "save_channel:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "save_channel:"))
		if isValidChannel(kind) {
			if ok, errMsg := saveChannel(kind); !ok {
				toast = sdui.ToastBi(errMsg, errMsg, sdui.ToneWarning)
			} else {
				meta := channelMetaByID(kind)
				toast = sdui.ToastBi("已保存 "+meta.NameZH+" 通知渠道配置", "Saved "+meta.NameEN+" webhook config", sdui.ToneSuccess)
			}
		}

	case strings.HasPrefix(ev.ActionID, "save_and_test:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "save_and_test:"))
		if isValidChannel(kind) {
			if ok, errMsg := saveChannel(kind); !ok {
				toast = sdui.ToastBi(errMsg, errMsg, sdui.ToneWarning)
			} else {
				meta := channelMetaByID(kind)
				title := n.withPrefix("Webhook 连通性测试")
				rec := n.sendToChannel(ctx, kind, title, "来自 MyCode 通知机器人的测试卡片，说明 Webhook 地址与安全配置已生效。", "main", "mycode")
				if rec.OK {
					toast = sdui.ToastBi(fmt.Sprintf("%s 配置已保存，测试推送成功（%dms）", meta.NameZH, rec.LatencyMs), fmt.Sprintf("Saved & tested %s (%dms)", meta.NameEN, rec.LatencyMs), sdui.ToneSuccess)
				} else {
					toast = sdui.ToastBi(fmt.Sprintf("配置已保存，但测试推送失败：%s", rec.Detail), fmt.Sprintf("Saved, test failed: %s", rec.Detail), sdui.ToneWarning)
				}
			}
		}

	case strings.HasPrefix(ev.ActionID, "toggle_channel:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "toggle_channel:"))
		if isValidChannel(kind) {
			n.mu.Lock()
			if ch, ok := n.channels[kind]; ok && ch.isConfigured() {
				ch.Enabled = !ch.Enabled
				ch.UpdatedAt = time.Now().UTC()
				n.channels[kind] = ch
				meta := channelMetaByID(kind)
				if ch.Enabled {
					toast = sdui.ToastBi("已启用 "+meta.NameZH+" 通知渠道", "Enabled "+meta.NameEN, sdui.ToneSuccess)
				} else {
					toast = sdui.ToastBi("已暂停 "+meta.NameZH+" 通知渠道", "Paused "+meta.NameEN, sdui.ToneNeutral)
				}
			}
			n.mu.Unlock()
			n.savePersisted(ctx)
		}

	case strings.HasPrefix(ev.ActionID, "remove_channel:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "remove_channel:"))
		if isValidChannel(kind) {
			n.mu.Lock()
			delete(n.channels, kind)
			n.ui.EditingChannel = ""
			n.mu.Unlock()
			n.savePersisted(ctx)
			meta := channelMetaByID(kind)
			toast = sdui.ToastBi("已移除 "+meta.NameZH+" Webhook 配置", "Removed "+meta.NameEN+" webhook", sdui.ToneNeutral)
		}

	case strings.HasPrefix(ev.ActionID, "test_channel:"):
		kind := channelKind(strings.TrimPrefix(ev.ActionID, "test_channel:"))
		if isValidChannel(kind) {
			meta := channelMetaByID(kind)
			title := n.withPrefix("Webhook 连通性测试")
			rec := n.sendToChannel(ctx, kind, title, "来自 MyCode 通知机器人的单渠道测试提醒，卡片格式与连通性正常。", "main", "mycode")
			if rec.OK {
				toast = sdui.ToastBi(fmt.Sprintf("已向 %s 发送测试提醒（%dms）", meta.NameZH, rec.LatencyMs), fmt.Sprintf("Test sent to %s (%dms)", meta.NameEN, rec.LatencyMs), sdui.ToneSuccess)
			} else {
				toast = sdui.ToastBi(fmt.Sprintf("%s 测试失败：%s", meta.NameZH, rec.Detail), fmt.Sprintf("%s test failed: %s", meta.NameEN, rec.Detail), sdui.ToneWarning)
			}
		}

	case ev.ActionID == "send_test_alert":
		sent, failed := n.dispatchAlert(ctx, "Webhook 连通性测试", "来自 MyCode 通知机器人的全局测试提醒，所有已启用渠道均已触发。", "main", "mycode")
		if sent == 0 {
			toast = sdui.ToastBi(
				fmt.Sprintf("未发送成功（%d 路失败，请先配置并启用至少一个渠道）", failed),
				fmt.Sprintf("No alerts delivered (%d failed; enable a webhook channel first).", failed),
				sdui.ToneWarning,
			)
		} else if failed > 0 {
			toast = sdui.ToastBi(
				fmt.Sprintf("测试完成：成功 %d 个渠道，失败 %d 个渠道（可在「推送记录」排查）", sent, failed),
				fmt.Sprintf("Sent to %d channel(s), %d failed (see Logs).", sent, failed),
				sdui.ToneWarning,
			)
		} else {
			toast = sdui.ToastBi(
				fmt.Sprintf("已向全部 %d 个已启用渠道发送测试提醒", sent),
				fmt.Sprintf("Sent test alert to all %d active channel(s).", sent),
				sdui.ToneSuccess,
			)
		}

	case ev.ActionID == "save_triggers":
		n.mu.Lock()
		n.triggers.NotifyOnTurn = boolVal("trig_on_turn", n.triggers.NotifyOnTurn)
		n.triggers.OnlyOnError = boolVal("trig_only_err", n.triggers.OnlyOnError)
		n.triggers.NotifyOnPR = boolVal("trig_on_pr", n.triggers.NotifyOnPR)
		n.triggers.TitlePrefix = strVal("trig_prefix")
		n.triggers.RepoFilter = strVal("trig_repos")
		n.mu.Unlock()
		n.savePersisted(ctx)
		toast = sdui.ToastBi("已保存触发规则配置", "Trigger rules saved", sdui.ToneSuccess)

	case ev.ActionID == "clear_history":
		n.mu.Lock()
		n.history = nil
		n.stats = deliveryStats{}
		n.mu.Unlock()
		n.savePersisted(ctx)
		toast = sdui.ToastBi("已清空推送记录与统计计数", "Delivery logs cleared", sdui.ToneNeutral)
	}

	resp := n.renderView(viewReq)
	resp.Toast = toast
	return resp
}

func (n *notifyPlugin) withPrefix(title string) string {
	n.mu.RLock()
	prefix := strings.TrimSpace(n.triggers.TitlePrefix)
	n.mu.RUnlock()
	if prefix != "" && !strings.HasPrefix(title, prefix) {
		return prefix + " " + title
	}
	return title
}

func formatTriggerSummary(t triggerConfig) any {
	switch {
	case t.NotifyOnTurn && t.NotifyOnPR && t.OnlyOnError:
		return sdui.Bi("异常 + PR", "Errors + PR")
	case t.NotifyOnTurn && t.NotifyOnPR:
		return sdui.Bi("全部事件", "All Events")
	case t.NotifyOnTurn && t.OnlyOnError:
		return sdui.Bi("仅异常回合", "Errors Only")
	case t.NotifyOnTurn:
		return sdui.Bi("回合完成", "Turn Done")
	case t.NotifyOnPR:
		return sdui.Bi("仅 PR 提醒", "PR Only")
	default:
		return sdui.Bi("已静音", "Muted")
	}
}

func fitRow(id string, gap float64, justify, align string, children ...sdui.UINode) sdui.UINode {
	props := map[string]any{
		"gap":         gap,
		"fit_content": true,
	}
	if justify != "" {
		props["justify"] = justify
	}
	if align != "" {
		props["align"] = align
	}
	return sdui.UINode{ID: id, Kind: sdui.NodeRow, Props: props, Children: children}
}

func kpiCard(id string, label, value, delta, caption any, tone sdui.Tone) sdui.UINode {
	props := map[string]any{
		"label": label,
		"value": value,
	}
	if delta != nil {
		props["delta"] = delta
	}
	if caption != nil {
		props["caption"] = caption
	}
	return sdui.UINode{ID: id, Kind: sdui.NodeKpiMetric, Tone: tone, Props: props}
}

func switchRow(id, bindKey string, label, subtitle any, checked bool) sdui.UINode {
	props := map[string]any{
		"label":   label,
		"checked": checked,
	}
	if subtitle != nil {
		props["subtitle"] = subtitle
	}
	return sdui.UINode{
		ID:      id,
		Kind:    sdui.NodeSwitch,
		BindKey: bindKey,
		Props:   props,
	}
}
