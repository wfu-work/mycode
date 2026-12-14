package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ==================== 6. TELEGRAM (Bot API Long Poll + setMyCommands + Streaming Edit) ====================

func (b *imBridge) checkTelegramConnection(ctx context.Context, bot BotConfig) (string, error) {
	tok := b.telegramToken(&bot)
	if tok == "" {
		return "", errors.New("Telegram Bot Token 不能为空")
	}
	base := b.platformBaseURL(platformTelegram, "https://api.telegram.org")
	raw, err := b.doJSON(ctx, http.MethodGet, fmt.Sprintf("%s/bot%s/getMe", base, tok), nil, nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		OK     bool `json:"ok"`
		Result struct {
			ID        int64  `json:"id"`
			FirstName string `json:"first_name"`
			Username  string `json:"username"`
		} `json:"result"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || !resp.OK {
		if resp.Description != "" {
			return "", errors.New(resp.Description)
		}
		return "", errors.New("Telegram getMe 校验失败")
	}
	// Best-effort native command menu registration for private + group scopes.
	_ = b.postJSON(ctx, fmt.Sprintf("%s/bot%s/setMyCommands", base, tok), nil, map[string]any{
		"commands": buildNativeTelegramCommands(false),
		"scope":    map[string]any{"type": "all_private_chats"},
	})
	_ = b.postJSON(ctx, fmt.Sprintf("%s/bot%s/setMyCommands", base, tok), nil, map[string]any{
		"commands": buildNativeTelegramCommands(true),
		"scope":    map[string]any{"type": "all_group_chats"},
	})
	identity := "@" + resp.Result.Username
	if resp.Result.Username == "" {
		identity = resp.Result.FirstName
	}
	return "Telegram 长轮询就绪 · " + identity, nil
}

func (b *imBridge) runTelegramLoop(ctx context.Context, bot BotConfig) {
	tok := b.telegramToken(&bot)
	if tok == "" {
		b.setBotStatus(bot.ID, "error", "缺少 Telegram Bot Token", "")
		return
	}
	base := b.platformBaseURL(platformTelegram, "https://api.telegram.org")
	if identity, err := b.checkTelegramConnection(ctx, bot); err == nil {
		b.setBotStatus(bot.ID, "running", "", identity)
	}
	var offset int64
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		endpoint := fmt.Sprintf("%s/bot%s/getUpdates?timeout=25&offset=%d", base, tok, offset)
		raw, err := b.doJSON(ctx, http.MethodGet, endpoint, nil, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", "")
		var resp struct {
			OK     bool `json:"ok"`
			Result []struct {
				UpdateID int64 `json:"update_id"`
				Message  *struct {
					Chat struct {
						ID   int64  `json:"id"`
						Type string `json:"type"`
					} `json:"chat"`
					From struct {
						ID        int64  `json:"id"`
						IsBot     bool   `json:"is_bot"`
						Username  string `json:"username"`
						FirstName string `json:"first_name"`
					} `json:"from"`
					Text    string `json:"text"`
					Caption string `json:"caption"`
				} `json:"message"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &resp) != nil || !resp.OK {
			continue
		}
		for _, upd := range resp.Result {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
			if upd.Message == nil {
				continue
			}
			txt := strings.TrimSpace(upd.Message.Text)
			if txt == "" {
				txt = strings.TrimSpace(upd.Message.Caption)
			}
			if txt == "" {
				continue
			}
			isGroup := upd.Message.Chat.Type == "group" || upd.Message.Chat.Type == "supergroup"
			mentioned := !isGroup || strings.Contains(txt, "@") || strings.HasPrefix(txt, "/")
			senderName := upd.Message.From.FirstName
			if upd.Message.From.Username != "" {
				senderName = "@" + upd.Message.From.Username
			}
			_, _ = b.HandleInbound(ctx, InboundMessage{
				BotID:       bot.ID,
				Channel:     platformTelegram,
				ChatID:      strconv.FormatInt(upd.Message.Chat.ID, 10),
				SenderID:    strconv.FormatInt(upd.Message.From.ID, 10),
				SenderName:  senderName,
				IsGroup:     isGroup,
				IsMentioned: mentioned,
				IsFromBot:   upd.Message.From.IsBot,
				Text:        txt,
			})
		}
	}
}

func (b *imBridge) sendTelegramText(ctx context.Context, bot *BotConfig, chatID, text string) error {
	tok := b.telegramToken(bot)
	if tok == "" {
		return errors.New("telegram_bot_token is not configured")
	}
	base := b.platformBaseURL(platformTelegram, "https://api.telegram.org")
	return b.postJSON(ctx, fmt.Sprintf("%s/bot%s/sendMessage", base, tok), nil, map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"disable_web_page_preview": true,
	})
}

func (b *imBridge) sendTelegramAttachment(ctx context.Context, bot *BotConfig, chatID, filePath string) error {
	tok := b.telegramToken(bot)
	if tok == "" {
		return errors.New("telegram_bot_token is not configured")
	}
	base := b.platformBaseURL(platformTelegram, "https://api.telegram.org")
	if isImageFile(filePath) {
		return b.postMultipartFile(ctx, fmt.Sprintf("%s/bot%s/sendPhoto", base, tok), nil, map[string]string{"chat_id": chatID}, "photo", filePath)
	}
	return b.postMultipartFile(ctx, fmt.Sprintf("%s/bot%s/sendDocument", base, tok), nil, map[string]string{"chat_id": chatID}, "document", filePath)
}

// ==================== 7. DISCORD (Gateway v10 WS + Auto Thread + Streaming Edit) ====================

func (b *imBridge) checkDiscordConnection(ctx context.Context, bot BotConfig) (string, error) {
	if strings.TrimSpace(bot.Secret) == "" {
		return "", errors.New("Discord Bot Token 不能为空")
	}
	base := b.platformBaseURL(platformDiscord, "https://discord.com")
	raw, err := b.doJSON(ctx, http.MethodGet, base+"/api/v10/users/@me", map[string]string{
		"Authorization": "Bot " + bot.Secret,
	}, nil)
	if err != nil {
		return "", err
	}
	var me struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal(raw, &me); err != nil || me.ID == "" {
		return "", errors.New("Discord 身份校验失败")
	}
	return "Discord Gateway v10 就绪 · @" + me.Username, nil
}

func (b *imBridge) runDiscordLoop(ctx context.Context, bot BotConfig) {
	base := b.platformBaseURL(platformDiscord, "https://discord.com")
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		raw, err := b.doJSON(ctx, http.MethodGet, base+"/api/v10/gateway/bot", map[string]string{
			"Authorization": "Bot " + bot.Secret,
		}, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var gw struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(raw, &gw) != nil || gw.URL == "" {
			gw.URL = "wss://gateway.discord.gg"
		}
		wsURL := strings.TrimRight(gw.URL, "/") + "/?v=10&encoding=json"
		ws, err := dialWebSocket(ctx, wsURL, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.Name)

		var seq int64
		var hbStop chan struct{}
		for ctx.Err() == nil {
			_, data, err := ws.ReadMessage(ctx)
			if err != nil {
				break
			}
			var pkt struct {
				Op int             `json:"op"`
				S  int64           `json:"s"`
				T  string          `json:"t"`
				D  json.RawMessage `json:"d"`
			}
			if json.Unmarshal(data, &pkt) != nil {
				continue
			}
			if pkt.S > 0 {
				seq = pkt.S
			}
			switch pkt.Op {
			case 10: // Hello -> Identify + start heartbeat
				var hello struct {
					HeartbeatInterval int `json:"heartbeat_interval"`
				}
				_ = json.Unmarshal(pkt.D, &hello)
				if hello.HeartbeatInterval <= 0 {
					hello.HeartbeatInterval = 41250
				}
				if hbStop == nil {
					hbStop = make(chan struct{})
					go func(interval time.Duration, stop <-chan struct{}) {
						tk := time.NewTicker(interval)
						defer tk.Stop()
						for {
							select {
							case <-ctx.Done():
								return
							case <-stop:
								return
							case <-tk.C:
								hb, _ := json.Marshal(map[string]any{"op": 1, "d": seq})
								_ = ws.WriteText(hb)
							}
						}
					}(time.Duration(hello.HeartbeatInterval)*time.Millisecond, hbStop)
				}
				idPayload, _ := json.Marshal(map[string]any{
					"op": 2,
					"d": map[string]any{
						"token":   bot.Secret,
						"intents": (1 << 9) | (1 << 12) | (1 << 15), // GUILD_MESSAGES | DIRECT_MESSAGES | MESSAGE_CONTENT
						"properties": map[string]string{
							"os":      "darwin",
							"browser": "mycode",
							"device":  "mycode",
						},
					},
				})
				_ = ws.WriteText(idPayload)
			case 0:
				if pkt.T == "MESSAGE_CREATE" {
					var m struct {
						ID        string `json:"id"`
						ChannelID string `json:"channel_id"`
						GuildID   string `json:"guild_id"`
						Content   string `json:"content"`
						Author    struct {
							ID       string `json:"id"`
							Username string `json:"username"`
							Bot      bool   `json:"bot"`
						} `json:"author"`
						Mentions []struct {
							ID string `json:"id"`
						} `json:"mentions"`
					}
					if json.Unmarshal(pkt.D, &m) == nil && !m.Author.Bot && strings.TrimSpace(m.Content) != "" {
						_, _ = b.HandleInbound(ctx, InboundMessage{
							BotID:       bot.ID,
							Channel:     platformDiscord,
							ChatID:      m.ChannelID,
							SenderID:    m.Author.ID,
							SenderName:  m.Author.Username,
							IsGroup:     m.GuildID != "",
							IsMentioned: len(m.Mentions) > 0,
							IsFromBot:   m.Author.Bot,
							Text:        m.Content,
						})
					}
				}
			}
		}
		if hbStop != nil {
			close(hbStop)
		}
		_ = ws.Close()
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
}

func (b *imBridge) sendDiscordText(ctx context.Context, bot *BotConfig, channelID, text string) error {
	if bot == nil || strings.TrimSpace(bot.Secret) == "" {
		return errors.New("discord bot token is not configured")
	}
	base := b.platformBaseURL(platformDiscord, "https://discord.com")
	return b.postJSON(ctx, fmt.Sprintf("%s/api/v10/channels/%s/messages", base, url.PathEscape(channelID)), map[string]string{
		"Authorization": "Bot " + bot.Secret,
	}, map[string]any{
		"content": text,
	})
}

func (b *imBridge) sendDiscordAttachment(ctx context.Context, bot *BotConfig, channelID, filePath string) error {
	if bot == nil || strings.TrimSpace(bot.Secret) == "" {
		return errors.New("discord bot token is not configured")
	}
	base := b.platformBaseURL(platformDiscord, "https://discord.com")
	return b.postMultipartFile(ctx, fmt.Sprintf("%s/api/v10/channels/%s/messages", base, url.PathEscape(channelID)), map[string]string{
		"Authorization": "Bot " + bot.Secret,
	}, map[string]string{
		"payload_json": fmt.Sprintf(`{"content":"📎 %s"}`, filepath.Base(filePath)),
	}, "files[0]", filePath)
}

// ==================== 8. SLACK (App Manifest + Socket Mode WebSocket) ====================

const slackAppManifestJSON = `{
  "display_information": { "name": "MyCode Assistant", "description": "Local MyCode AI Agent Bridge" },
  "features": {
    "app_home": { "messages_tab_enabled": true, "messages_tab_read_only_enabled": false },
    "bot_user": { "display_name": "MyCode", "always_online": true }
  },
  "oauth_config": {
    "scopes": {
      "bot": ["app_mentions:read", "chat:write", "im:history", "im:read", "im:write", "channels:history", "files:read", "files:write", "reactions:write"]
    }
  },
  "settings": {
    "event_subscriptions": { "bot_events": ["app_mention", "message.im", "message.channels"] },
    "interactivity": { "is_enabled": true },
    "socket_mode_enabled": true
  }
}`

func (b *imBridge) checkSlackConnection(ctx context.Context, bot BotConfig) (string, error) {
	if strings.TrimSpace(bot.Secret) == "" {
		return "", errors.New("Slack Bot Token (xoxb-) 不能为空")
	}
	base := b.platformBaseURL(platformSlack, "https://slack.com")
	raw, err := b.doJSON(ctx, http.MethodPost, base+"/api/auth.test", map[string]string{
		"Authorization": "Bearer " + bot.Secret,
	}, map[string]any{})
	if err != nil {
		return "", err
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Team  string `json:"team"`
		User  string `json:"user"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || !resp.OK {
		if resp.Error != "" {
			return "", fmt.Errorf("Slack 校验失败: %s", resp.Error)
		}
		return "", errors.New("Slack auth.test 失败")
	}
	return fmt.Sprintf("Slack Socket Mode 就绪 · %s (@%s)", resp.Team, resp.User), nil
}

func (b *imBridge) runSlackLoop(ctx context.Context, bot BotConfig) {
	if strings.TrimSpace(bot.AppID) == "" || strings.TrimSpace(bot.Secret) == "" {
		b.setBotStatus(bot.ID, "error", "需要同时填写 App Token (xapp-) 与 Bot Token (xoxb-)", "")
		return
	}
	base := b.platformBaseURL(platformSlack, "https://slack.com")
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		raw, err := b.doJSON(ctx, http.MethodPost, base+"/api/apps.connections.open", map[string]string{
			"Authorization": "Bearer " + bot.AppID,
		}, map[string]any{})
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		var openResp struct {
			OK    bool   `json:"ok"`
			URL   string `json:"url"`
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &openResp) != nil || !openResp.OK || openResp.URL == "" {
			b.setBotStatus(bot.ID, "error", "Slack Socket Mode 打开失败: "+openResp.Error, "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		ws, err := dialWebSocket(ctx, openResp.URL, nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.Name)

		for ctx.Err() == nil {
			_, data, err := ws.ReadMessage(ctx)
			if err != nil {
				break
			}
			var env struct {
				EnvelopeID string `json:"envelope_id"`
				Type       string `json:"type"`
				Payload    struct {
					Event struct {
						Type        string `json:"type"`
						Channel     string `json:"channel"`
						ChannelType string `json:"channel_type"`
						User        string `json:"user"`
						BotID       string `json:"bot_id"`
						Text        string `json:"text"`
					} `json:"event"`
				} `json:"payload"`
			}
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			if env.EnvelopeID != "" {
				ack, _ := json.Marshal(map[string]string{"envelope_id": env.EnvelopeID})
				_ = ws.WriteText(ack)
			}
			ev := env.Payload.Event
			if (ev.Type == "app_mention" || ev.Type == "message") && ev.BotID == "" && strings.TrimSpace(ev.Text) != "" {
				isGroup := ev.ChannelType != "im"
				_, _ = b.HandleInbound(ctx, InboundMessage{
					BotID:       bot.ID,
					Channel:     platformSlack,
					ChatID:      ev.Channel,
					SenderID:    ev.User,
					IsGroup:     isGroup,
					IsMentioned: ev.Type == "app_mention" || !isGroup,
					Text:        ev.Text,
				})
			}
		}
		_ = ws.Close()
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
}

func (b *imBridge) sendSlackText(ctx context.Context, bot *BotConfig, channelID, text string) error {
	if bot == nil || strings.TrimSpace(bot.Secret) == "" {
		return errors.New("slack bot token is not configured")
	}
	base := b.platformBaseURL(platformSlack, "https://slack.com")
	return b.postJSON(ctx, base+"/api/chat.postMessage", map[string]string{
		"Authorization": "Bearer " + bot.Secret,
	}, map[string]any{
		"channel": channelID,
		"text":    text,
	})
}

// ==================== 9. WHATSAPP (Linked-Device QR + Bridge / Session Loop) ====================

func (b *imBridge) checkWhatsAppConnection(ctx context.Context, bot BotConfig) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(bot.AppID), "/")
	if base == "" {
		return "", errors.New("请先填写 WhatsApp 账号/桥接地址或扫码关联设备")
	}
	if strings.HasPrefix(base, "http://") || strings.HasPrefix(base, "https://") {
		headers := map[string]string{}
		if bot.Secret != "" {
			headers["Authorization"] = "Bearer " + bot.Secret
		}
		if _, err := b.doJSON(ctx, http.MethodGet, base+"/health", headers, nil); err != nil {
			return "", err
		}
		return "WhatsApp 桥接连接正常", nil
	}
	return "WhatsApp 关联账号已就绪 · " + base, nil
}

func (b *imBridge) runWhatsAppLoop(ctx context.Context, bot BotConfig) {
	base := strings.TrimRight(strings.TrimSpace(bot.AppID), "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		b.setBotStatus(bot.ID, "running", "", bot.Name)
		<-ctx.Done()
		return
	}
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/events", nil)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			return
		}
		if bot.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+bot.Secret)
		}
		resp, err := b.client.Do(req)
		if err != nil {
			b.setBotStatus(bot.ID, "error", err.Error(), "")
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		b.setBotStatus(bot.ID, "running", "", bot.Name)
		_, _ = b.ConsumeSSE(ctx, resp.Body)
		_ = resp.Body.Close()
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
}

func (b *imBridge) sendWhatsAppText(ctx context.Context, bot *BotConfig, chatID, text string) error {
	if bot == nil || strings.TrimSpace(bot.AppID) == "" {
		return errors.New("whatsapp bridge is not configured")
	}
	base := strings.TrimRight(strings.TrimSpace(bot.AppID), "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return errors.New("whatsapp send requires bridge URL")
	}
	headers := map[string]string{}
	if bot.Secret != "" {
		headers["Authorization"] = "Bearer " + bot.Secret
	}
	return b.postJSON(ctx, base+"/send", headers, map[string]any{
		"chat_id": chatID,
		"text":    text,
	})
}

// ==================== UNIFIED CHANNEL DISPATCH & LIFECYCLE ====================

func (b *imBridge) sendPlatformText(ctx context.Context, bot *BotConfig, ch imPlatform, chatID, text string) error {
	switch ch {
	case platformWeChat:
		return b.sendWeChatText(ctx, bot, chatID, text)
	case platformFeishu:
		return b.sendFeishuText(ctx, bot, chatID, text)
	case platformDingTalk:
		return b.sendDingTalkText(ctx, bot, chatID, text)
	case platformWeCom:
		return b.sendWeComText(ctx, bot, chatID, text)
	case platformQQ:
		return b.sendQQText(ctx, bot, chatID, text)
	case platformSlack:
		return b.sendSlackText(ctx, bot, chatID, text)
	case platformTelegram:
		return b.sendTelegramText(ctx, bot, chatID, text)
	case platformDiscord:
		return b.sendDiscordText(ctx, bot, chatID, text)
	case platformWhatsApp:
		return b.sendWhatsAppText(ctx, bot, chatID, text)
	default:
		return fmt.Errorf("unsupported channel %q", ch)
	}
}

func (b *imBridge) sendPlatformAttachment(ctx context.Context, bot *BotConfig, ch imPlatform, chatID, filePath string) error {
	switch ch {
	case platformTelegram:
		return b.sendTelegramAttachment(ctx, bot, chatID, filePath)
	case platformFeishu:
		return b.sendFeishuAttachment(ctx, bot, chatID, filePath)
	case platformDiscord:
		return b.sendDiscordAttachment(ctx, bot, chatID, filePath)
	default:
		return fmt.Errorf("%s 渠道当前以文本链接方式回传附件", platformMetaByID(ch).NameZH)
	}
}

func (b *imBridge) sendStreamingPlaceholder(ctx context.Context, bot *BotConfig, chatID string) (string, error) {
	switch bot.Platform {
	case platformTelegram:
		tok := b.telegramToken(bot)
		if tok == "" {
			return "", nil
		}
		base := b.platformBaseURL(platformTelegram, "https://api.telegram.org")
		raw, err := b.doJSON(ctx, http.MethodPost, fmt.Sprintf("%s/bot%s/sendMessage", base, tok), nil, map[string]any{
			"chat_id": chatID,
			"text":    "正在思考中…",
		})
		if err != nil {
			return "", err
		}
		var resp struct {
			Result struct {
				MessageID int64 `json:"message_id"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &resp) == nil && resp.Result.MessageID > 0 {
			return strconv.FormatInt(resp.Result.MessageID, 10), nil
		}
	case platformDiscord:
		if bot.Secret == "" {
			return "", nil
		}
		base := b.platformBaseURL(platformDiscord, "https://discord.com")
		raw, err := b.doJSON(ctx, http.MethodPost, fmt.Sprintf("%s/api/v10/channels/%s/messages", base, url.PathEscape(chatID)), map[string]string{
			"Authorization": "Bot " + bot.Secret,
		}, map[string]any{"content": "正在思考中…"})
		if err != nil {
			return "", err
		}
		var resp struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &resp) == nil && resp.ID != "" {
			return resp.ID, nil
		}
	}
	return "", nil
}

func (b *imBridge) editStreamingMessage(ctx context.Context, bot *BotConfig, chatID, msgID, text string) error {
	switch bot.Platform {
	case platformTelegram:
		tok := b.telegramToken(bot)
		if tok == "" {
			return errors.New("missing token")
		}
		base := b.platformBaseURL(platformTelegram, "https://api.telegram.org")
		return b.postJSON(ctx, fmt.Sprintf("%s/bot%s/editMessageText", base, tok), nil, map[string]any{
			"chat_id":    chatID,
			"message_id": msgID,
			"text":       text,
		})
	case platformDiscord:
		if bot.Secret == "" {
			return errors.New("missing token")
		}
		base := b.platformBaseURL(platformDiscord, "https://discord.com")
		_, err := b.doJSON(ctx, http.MethodPatch, fmt.Sprintf("%s/api/v10/channels/%s/messages/%s", base, url.PathEscape(chatID), url.PathEscape(msgID)), map[string]string{
			"Authorization": "Bot " + bot.Secret,
		}, map[string]any{"content": text})
		return err
	default:
		return errors.New("edit not supported")
	}
}

func (b *imBridge) checkBotConnection(ctx context.Context, botID string) (string, error) {
	bot, ok := b.getBot(botID)
	if !ok {
		return "", errors.New("未找到该机器人")
	}
	var (
		res string
		err error
	)
	switch bot.Platform {
	case platformWeChat:
		res, err = b.checkWeChatConnection(ctx, bot)
	case platformFeishu:
		res, err = b.checkFeishuConnection(ctx, bot)
	case platformDingTalk:
		res, err = b.checkDingTalkConnection(ctx, bot)
	case platformWeCom:
		res, err = b.checkWeComConnection(ctx, bot)
	case platformQQ:
		res, err = b.checkQQConnection(ctx, bot)
	case platformSlack:
		res, err = b.checkSlackConnection(ctx, bot)
	case platformTelegram:
		res, err = b.checkTelegramConnection(ctx, bot)
	case platformDiscord:
		res, err = b.checkDiscordConnection(ctx, bot)
	case platformWhatsApp:
		res, err = b.checkWhatsAppConnection(ctx, bot)
	default:
		err = fmt.Errorf("unsupported platform %s", bot.Platform)
	}
	if err != nil {
		b.setBotStatus(botID, "error", err.Error(), "")
		return "", err
	}
	state := "stopped"
	if bot.Enabled {
		state = "running"
	}
	b.setBotStatus(botID, state, "", res)
	return res, nil
}

func (b *imBridge) startBotRuntime(botID string) {
	bot, ok := b.getBot(botID)
	if !ok || !bot.Enabled {
		return
	}
	b.stopBotRuntime(botID)
	ctx, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	b.botCancels[botID] = cancel
	b.mu.Unlock()
	b.setBotStatus(botID, "connecting", "", "")

	go func() {
		switch bot.Platform {
		case platformWeChat:
			b.runWeChatLoop(ctx, bot)
		case platformFeishu:
			b.runFeishuLoop(ctx, bot)
		case platformDingTalk:
			b.runDingTalkLoop(ctx, bot)
		case platformWeCom:
			// Verify credentials and keep live status ready.
			if id, err := b.checkWeComConnection(ctx, bot); err != nil {
				b.setBotStatus(bot.ID, "error", err.Error(), "")
			} else {
				b.setBotStatus(bot.ID, "running", "", id)
			}
			<-ctx.Done()
		case platformQQ:
			b.runQQLoop(ctx, bot)
		case platformSlack:
			b.runSlackLoop(ctx, bot)
		case platformTelegram:
			b.runTelegramLoop(ctx, bot)
		case platformDiscord:
			b.runDiscordLoop(ctx, bot)
		case platformWhatsApp:
			b.runWhatsAppLoop(ctx, bot)
		}
	}()
}

func (b *imBridge) stopBotRuntime(botID string) {
	b.mu.Lock()
	cancel, ok := b.botCancels[botID]
	if ok {
		delete(b.botCancels, botID)
	}
	if st := b.botStatuses[botID]; st != nil {
		st.State = "stopped"
		st.LastChecked = time.Now().UTC()
	}
	b.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}

func (b *imBridge) stopAllRuntimes() {
	b.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(b.botCancels)+len(b.qrCancels))
	for id, fn := range b.botCancels {
		cancels = append(cancels, fn)
		delete(b.botCancels, id)
	}
	for id, fn := range b.qrCancels {
		cancels = append(cancels, fn)
		delete(b.qrCancels, id)
	}
	b.mu.Unlock()
	for _, fn := range cancels {
		if fn != nil {
			fn()
		}
	}
}

// startQRSession initiates either a live polling QR onboarding flow (WeChat / Feishu / WeCom)
// or a crisp portal/Manifest quick-start QR card (DingTalk / QQ / Slack / Telegram / Discord / WhatsApp).
func (b *imBridge) startQRSession(ctx context.Context, p imPlatform) *QRSession {
	b.cancelActiveQR()
	meta := platformMetaByID(p)
	sess := &QRSession{
		ID:        newShortID("qr"),
		Platform:  p,
		State:     "loading",
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(5 * time.Minute),
	}

	var initErr error
	switch p {
	case platformWeChat:
		initErr = b.startWeChatQR(ctx, sess)
	case platformFeishu:
		initErr = b.startFeishuQR(ctx, sess)
	case platformWeCom:
		initErr = b.startWeComQR(ctx, sess)
	default:
		// Guided QR code pointing to the platform's official bot creation / pairing entry.
		sess.ManualMode = true
		sess.QRURL = meta.GuideURL
		if p == platformSlack {
			sess.ManifestJSON = slackAppManifestJSON
			sess.StatusMessage = "扫描二维码或点击下方复制预置 App Manifest，在 Slack 一键创建应用后填入 xapp- / xoxb- 令牌即可长连接接入"
		} else {
			sess.StatusMessage = fmt.Sprintf("使用手机扫描二维码打开 %s 机器人创建/关联页面，获取凭据后点击「手动接入」一键绑定", meta.NameZH)
		}
		if uri, err := encodeQRPNGDataURI(meta.GuideURL); err == nil {
			sess.QRDataURI = uri
			sess.State = "qr_ready"
		} else {
			initErr = err
		}
	}

	if initErr != nil {
		// Graceful fallback to portal QR + explicit actionable diagnostic so user is never stuck!
		sess.State = "error"
		sess.StatusMessage = fmt.Sprintf("实时扫码会话初始化失败（%v），可点击刷新重试或改用「手动接入」。", initErr)
		if uri, err := encodeQRPNGDataURI(meta.GuideURL); err == nil {
			sess.QRDataURI = uri
			sess.QRURL = meta.GuideURL
		}
	}

	b.mu.Lock()
	b.ui.ActiveQR = sess
	b.mu.Unlock()

	if !sess.ManualMode && sess.State == "qr_ready" && sess.PollEndpoint != "" {
		pollCtx, cancel := context.WithCancel(context.Background())
		b.mu.Lock()
		b.qrCancels[sess.ID] = cancel
		b.mu.Unlock()
		go b.runQRPollLoop(pollCtx, sess.ID)
	}
	return sess
}

func (b *imBridge) runQRPollLoop(ctx context.Context, qrID string) {
	tk := time.NewTicker(3 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			b.mu.RLock()
			cur := b.ui.ActiveQR
			var snap QRSession
			if cur != nil && cur.ID == qrID {
				snap = *cur
			}
			b.mu.RUnlock()
			if snap.ID == "" || snap.State == "confirmed" || snap.State == "expired" || snap.State == "error" {
				return
			}
			if time.Now().UTC().After(snap.ExpiresAt) {
				b.mu.Lock()
				if b.ui.ActiveQR != nil && b.ui.ActiveQR.ID == qrID {
					b.ui.ActiveQR.State = "expired"
					b.ui.ActiveQR.StatusMessage = "二维码已过期，请点击刷新二维码"
				}
				b.mu.Unlock()
				if b.notifyUIDelta != nil {
					b.notifyUIDelta()
				}
				return
			}

			var (
				done bool
				bot  *BotConfig
				err  error
			)
			switch snap.Platform {
			case platformWeChat:
				done, bot, err = b.pollWeChatQRStep(ctx, &snap)
			case platformFeishu:
				done, bot, err = b.pollFeishuQRStep(ctx, &snap)
			case platformWeCom:
				done, bot, err = b.pollWeComQRStep(ctx, &snap)
			default:
				return
			}

			if done && bot != nil {
				saved := b.upsertBot(ctx, *bot)
				b.startBotRuntime(saved.ID)
				b.mu.Lock()
				if b.ui.ActiveQR != nil && b.ui.ActiveQR.ID == qrID {
					b.ui.ActiveQR.State = "confirmed"
					b.ui.ActiveQR.CreatedBotID = saved.ID
					b.ui.ActiveQR.StatusMessage = fmt.Sprintf("已成功接入机器人「%s」并启动长连接！", saved.Name)
				}
				b.mu.Unlock()
				if b.notifyUIDelta != nil {
					b.notifyUIDelta()
				}
				return
			}
			if err != nil && done {
				b.mu.Lock()
				if b.ui.ActiveQR != nil && b.ui.ActiveQR.ID == qrID {
					b.ui.ActiveQR.State = snap.State
					b.ui.ActiveQR.StatusMessage = snap.StatusMessage
				}
				b.mu.Unlock()
				if b.notifyUIDelta != nil {
					b.notifyUIDelta()
				}
				return
			}
			if snap.State != "" {
				b.mu.Lock()
				if b.ui.ActiveQR != nil && b.ui.ActiveQR.ID == qrID && b.ui.ActiveQR.State != snap.State {
					b.ui.ActiveQR.State = snap.State
					b.ui.ActiveQR.StatusMessage = snap.StatusMessage
				}
				b.mu.Unlock()
			}
		}
	}
}

func (b *imBridge) cancelActiveQR() {
	b.mu.Lock()
	for id, fn := range b.qrCancels {
		if fn != nil {
			fn()
		}
		delete(b.qrCancels, id)
	}
	b.ui.ActiveQR = nil
	b.mu.Unlock()
}
