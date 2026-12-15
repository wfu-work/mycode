package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

func (m *botManager) LoadState(ctx context.Context) error {
	m.mu.RLock()
	hc := m.host
	m.mu.RUnlock()
	if hc == nil {
		return nil
	}
	loadCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	raw, _, found, err := hc.KVGet(loadCtx, kvCollection, kvStateKey)
	if err != nil || !found || len(raw) == 0 {
		// Seed initial state on first run and persist asynchronously if possible.
		m.saveState(ctx)
		return err
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if st.Seq > m.seq {
		m.seq = st.Seq
	}
	if st.Version < 3 {
		st.Settings.NotifyOnRoomComplete = true
		st.Settings.ShowInSidebar = true
		st.Settings.ShowRoomsInSidebar = true
		st.Settings.AutoRotateEnabled = true
		st.Settings.CarryArchiveSummary = true
	}
	m.settings = normalizeSettings(st.Settings)
	m.maxBotHops = m.settings.MaxBotHops
	m.turnTimeout = time.Duration(m.settings.TurnTimeoutSec) * time.Second
	if m.settings.ServerURL != "" {
		m.serverURL = strings.TrimRight(strings.TrimSpace(m.settings.ServerURL), "/")
	}
	m.token = strings.TrimSpace(m.settings.Token)

	if len(st.Bots) > 0 {
		m.bots = make(map[string]*BotPersona, len(st.Bots))
		for i := range st.Bots {
			cp := st.Bots[i]
			if cp.TopicSeq <= 0 {
				cp.TopicSeq = 1
			}
			m.bots[cp.ID] = &cp
		}
	}
	if len(st.Rooms) > 0 {
		m.rooms = make(map[string]*GroupRoom, len(st.Rooms))
		for i := range st.Rooms {
			cp := st.Rooms[i]
			cp.Mode = normalizeRoomMode(string(cp.Mode))
			cp.Running = false
			cp.ActiveSpeaker = ""
			cp.ActiveHop = 0
			m.rooms[cp.ID] = &cp
		}
	}
	if len(st.ThreadBotBindings) > 0 {
		m.threadBotBindings = make(map[string]string, len(st.ThreadBotBindings))
		for k, v := range st.ThreadBotBindings {
			m.threadBotBindings[k] = v
		}
	}
	m.ensureSelectionsLocked()
	return nil
}

func (m *botManager) saveState(ctx context.Context) {
	m.mu.RLock()
	hc := m.host
	if hc == nil {
		m.mu.RUnlock()
		return
	}
	snap := persistedState{
		Version:           3,
		Seq:               m.seq,
		Settings:          m.settings,
		Bots:              make([]BotPersona, 0, len(m.bots)),
		Rooms:             make([]GroupRoom, 0, len(m.rooms)),
		ThreadBotBindings: make(map[string]string, len(m.threadBotBindings)),
	}
	for _, b := range m.bots {
		snap.Bots = append(snap.Bots, *b)
	}
	maxRoomMsgs := m.settings.MaxRoomMessages
	if maxRoomMsgs <= 0 {
		maxRoomMsgs = MaxRoomMessagesRetained
	}
	for _, r := range m.rooms {
		cp := *r
		if len(cp.Messages) > maxRoomMsgs {
			cp.Messages = append([]RoomMessage(nil), cp.Messages[len(cp.Messages)-maxRoomMsgs:]...)
		}
		snap.Rooms = append(snap.Rooms, cp)
	}
	for k, v := range m.threadBotBindings {
		snap.ThreadBotBindings[k] = v
	}
	m.mu.RUnlock()

	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = hc.KVPut(saveCtx, kvCollection, kvStateKey, data, nil, 0)
}

func normalizeSettings(in BotsSettings) BotsSettings {
	def := defaultBotsSettings()
	if in.MaxBotHops < 1 || in.MaxBotHops > 12 {
		in.MaxBotHops = def.MaxBotHops
	}
	in.DefaultRoomMode = normalizeRoomMode(string(in.DefaultRoomMode))
	if in.TurnTimeoutSec < 30 || in.TurnTimeoutSec > 600 {
		in.TurnTimeoutSec = def.TurnTimeoutSec
	}
	if in.RoomHistoryLimit < 4 || in.RoomHistoryLimit > 100 {
		in.RoomHistoryLimit = def.RoomHistoryLimit
	}
	switch strings.TrimSpace(in.ReplyLanguage) {
	case "zh-Hans", "en", "auto":
		in.ReplyLanguage = strings.TrimSpace(in.ReplyLanguage)
	default:
		in.ReplyLanguage = def.ReplyLanguage
	}
	switch strings.TrimSpace(in.OneOnOneWorkspacePolicy) {
	case "active_project", "quick":
		in.OneOnOneWorkspacePolicy = strings.TrimSpace(in.OneOnOneWorkspacePolicy)
	default:
		in.OneOnOneWorkspacePolicy = def.OneOnOneWorkspacePolicy
	}
	if in.MaxTopicTurns < 5 || in.MaxTopicTurns > 500 {
		in.MaxTopicTurns = def.MaxTopicTurns
	}
	if in.MaxTopicTokens < 10_000 || in.MaxTopicTokens > 2_000_000 {
		in.MaxTopicTokens = def.MaxTopicTokens
	}
	if in.TopicIdleHours < 1 || in.TopicIdleHours > 720 {
		in.TopicIdleHours = def.TopicIdleHours
	}
	if in.MaxRoomMessages < 20 || in.MaxRoomMessages > 500 {
		in.MaxRoomMessages = def.MaxRoomMessages
	}
	if in.MaxArchivedTopics < 5 || in.MaxArchivedTopics > 200 {
		in.MaxArchivedTopics = def.MaxArchivedTopics
	}
	if strings.TrimSpace(in.ServerURL) == "" {
		in.ServerURL = def.ServerURL
	}
	return in
}
