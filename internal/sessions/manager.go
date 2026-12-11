package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
)

type entry struct {
	SessionID string    `json:"session_id"`
	LastUsed  time.Time `json:"last_used"`
}

type stateFile struct {
	Conversations map[string]entry `json:"conversations"`
}

type Session struct {
	ID             string
	ConversationID string
}

type Manager struct {
	acp              *acp.Client
	statePath        string
	ttl              time.Duration
	cwd              string
	mode             string
	permissionPolicy string
	logf             func(format string, args ...any)

	mu    sync.Mutex
	convs map[string]entry
	dirty bool
}

func NewManager(client *acp.Client, statePath string, ttl time.Duration, cwd, mode, permissionPolicy string) (*Manager, error) {
	m := &Manager{
		acp:              client,
		statePath:        statePath,
		ttl:              ttl,
		cwd:              cwd,
		mode:             mode,
		permissionPolicy: permissionPolicy,
		logf:             log.Printf,
		convs:            map[string]entry{},
	}
	client.SetPermissionHandler(m.permissionOutcome)
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) permissionOutcome(req acp.PermissionRequest) acp.PermissionOutcome {
	if m.permissionPolicy == "deny" {
		return acp.PermissionOutcome{Outcome: "selected", OptionID: "reject_once"}
	}
	return acp.PermissionOutcome{Outcome: "selected", OptionID: "allow_once"}
}

func (m *Manager) SetLogger(f func(format string, args ...any)) {
	m.logf = f
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.statePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read state file: %w", err)
	}
	var st stateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("parse state file %s: %w", m.statePath, err)
	}
	if st.Conversations != nil {
		m.convs = st.Conversations
	}
	return nil
}

func (m *Manager) saveLocked() error {
	st := stateFile{Conversations: m.convs}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(m.statePath); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	tmp := m.statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write state file: %w", err)
	}
	if err := os.Rename(tmp, m.statePath); err != nil {
		return fmt.Errorf("commit state file: %w", err)
	}
	m.dirty = false
	return nil
}

func (m *Manager) Get(ctx context.Context, conversationID string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.evictIdleLocked(ctx)
	if e, ok := m.convs[conversationID]; ok {
		if err := m.acp.SessionLoad(ctx, e.SessionID, m.cwd); err != nil {
			m.logf("sessions: session/load %s failed (%v), falling back to session/new", e.SessionID, err)
		} else {
			e.LastUsed = time.Now()
			m.convs[conversationID] = e
			_ = m.saveLocked()
			return &Session{ID: e.SessionID, ConversationID: conversationID}, nil
		}
	}
	sessionID, err := m.acp.SessionNew(ctx, m.cwd)
	if err != nil {
		return nil, fmt.Errorf("session/new: %w", err)
	}
	if m.mode != "" {
		if err := m.acp.SetConfigOption(ctx, sessionID, "mode", m.mode); err != nil {
			m.logf("sessions: set mode %q on %s: %v", m.mode, sessionID, err)
		}
	}
	m.convs[conversationID] = entry{SessionID: sessionID, LastUsed: time.Now()}
	if err := m.saveLocked(); err != nil {
		m.logf("sessions: persist state: %v", err)
	}
	return &Session{ID: sessionID, ConversationID: conversationID}, nil
}

func (m *Manager) PromptTurn(ctx context.Context, conversationID string, blocks []acp.ContentBlock, onUpdate func(acp.SessionUpdate)) (*acp.PromptResult, *Session, error) {
	sess, err := m.Get(ctx, conversationID)
	if err != nil {
		return nil, nil, err
	}
	if onUpdate != nil {
		defer m.acp.OnUpdate(sess.ID, onUpdate)()
	}
	res, err := m.acp.Prompt(ctx, sess.ID, blocks)
	if err != nil {
		return nil, sess, err
	}
	m.touch(conversationID)
	return res, sess, nil
}

func (m *Manager) CancelTurn(ctx context.Context, conversationID string) error {
	m.mu.Lock()
	e, ok := m.convs[conversationID]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	return m.acp.Cancel(ctx, e.SessionID)
}

func (m *Manager) touch(conversationID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.convs[conversationID]; ok {
		e.LastUsed = time.Now()
		m.convs[conversationID] = e
		_ = m.saveLocked()
	}
}

func (m *Manager) evictIdleLocked(ctx context.Context) {
	if m.ttl <= 0 {
		return
	}
	now := time.Now()
	for conv, e := range m.convs {
		if now.Sub(e.LastUsed) > m.ttl {
			if err := m.acp.SessionClose(ctx, e.SessionID); err != nil {
				m.logf("sessions: session/close %s on eviction: %v", e.SessionID, err)
			}
			delete(m.convs, conv)
			m.dirty = true
		}
	}
	if m.dirty {
		if err := m.saveLocked(); err != nil {
			m.logf("sessions: persist state: %v", err)
		}
	}
}

func (m *Manager) EvictIdle(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.evictIdleLocked(ctx)
}

func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.convs)
}
