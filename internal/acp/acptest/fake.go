package acptest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
)

type Fake struct {
	t *testing.T

	mu               sync.Mutex
	writeMu          sync.Mutex
	conn             net.Conn
	sessions         map[string][]string
	closedSess       []string
	loadedSess       []string
	configOpts       map[string]map[string]any
	newCount         atomic.Int64
	promptScript     func(sessionID, text string) []acp.SessionUpdate
	sendPermission   bool
	blockUntilCancel bool
	permOutcomes     chan acp.PermissionOutcome
	cancelCount      atomic.Int64
	events           []string
	waitCancel       chan struct{}
	models           []acp.ConfigOptionValue
	currentModel     string
}

func (f *Fake) SetModelCatalog(current string, models []acp.ConfigOptionValue) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.currentModel = current
	f.models = models
}

func (f *Fake) modelConfigOptions(sessionID string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.models) == 0 {
		return []any{}
	}
	current := f.currentModel
	if v, ok := f.configOpts[sessionID]["model"].(string); ok && v != "" {
		current = v
	}
	options := make([]any, 0, len(f.models))
	for _, m := range f.models {
		options = append(options, map[string]any{"value": m.Value, "name": m.Name, "description": m.Description})
	}
	return []any{map[string]any{
		"id": "model", "name": "Model", "type": "select",
		"currentValue": current, "options": options,
	}}
}

func (f *Fake) SetBlockUntilCancel(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blockUntilCancel = v
}

func (f *Fake) Events() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.events...)
}

func New(t *testing.T) (*acp.Client, *Fake) {
	t.Helper()
	server, clientConn := net.Pipe()
	fake := &Fake{
		t:            t,
		conn:         server,
		sessions:     map[string][]string{},
		configOpts:   map[string]map[string]any{},
		permOutcomes: make(chan acp.PermissionOutcome, 16),
	}
	go fake.loop(server)
	return acp.NewWithIO(clientConn), fake
}

func (f *Fake) SetPromptScript(fn func(sessionID, text string) []acp.SessionUpdate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.promptScript = fn
}

func (f *Fake) SetSendPermission(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendPermission = v
}

func (f *Fake) Prompts(sessionID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.sessions[sessionID]...)
}

func (f *Fake) PermOutcomes() <-chan acp.PermissionOutcome { return f.permOutcomes }

func (f *Fake) ForgetSession(sessionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, sessionID)
}

func (f *Fake) NewCount() int64    { return f.newCount.Load() }
func (f *Fake) CancelCount() int64 { return f.cancelCount.Load() }

func (f *Fake) Loaded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.loadedSess...)
}

func (f *Fake) Closed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.closedSess...)
}

func (f *Fake) ConfigOptions(sessionID string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.configOpts[sessionID]
}

func (f *Fake) loop(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var msg acp.Message
			if json.Unmarshal(line, &msg) == nil {
				f.handle(conn, msg)
			}
		}
		if err != nil {
			return
		}
	}
}

func (f *Fake) write(conn net.Conn, msg acp.Message) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	conn.Write(append(b, '\n'))
}

func (f *Fake) respond(conn net.Conn, id *int64, result any, rpcErr *acp.RPCError) {
	msg := acp.Message{JSONRPC: "2.0", ID: id}
	if rpcErr != nil {
		msg.Error = rpcErr
	} else {
		b, _ := json.Marshal(result)
		msg.Result = b
	}
	f.write(conn, msg)
}

func (f *Fake) notify(conn net.Conn, method string, params any) {
	b, _ := json.Marshal(params)
	f.write(conn, acp.Message{JSONRPC: "2.0", Method: method, Params: b})
}

func (f *Fake) handle(conn net.Conn, msg acp.Message) {
	if msg.Method == "" && msg.ID != nil {
		var req struct {
			Outcome acp.PermissionOutcome `json:"outcome"`
		}
		json.Unmarshal(msg.Result, &req)
		f.mu.Lock()
		f.events = append(f.events, "perm:"+req.Outcome.Outcome+":"+req.Outcome.OptionID)
		f.mu.Unlock()
		f.permOutcomes <- req.Outcome
		return
	}
	switch msg.Method {
	case "initialize":
		f.respond(conn, msg.ID, map[string]any{
			"protocolVersion": 1,
			"agentInfo":       map[string]any{"name": "fake-vibe-acp", "version": "0.0.0"},
			"capabilities":    map[string]any{"loadSession": true},
		}, nil)
	case "session/new":
		var p struct {
			CWD string `json:"cwd"`
		}
		json.Unmarshal(msg.Params, &p)
		id := fmt.Sprintf("sess-%d", f.newCount.Add(1))
		f.mu.Lock()
		f.sessions[id] = nil
		f.mu.Unlock()
		f.respond(conn, msg.ID, map[string]any{
			"sessionId": id, "configOptions": f.modelConfigOptions(id), "modes": []any{},
		}, nil)
	case "session/load":
		var p struct {
			SessionID string `json:"sessionId"`
			CWD       string `json:"cwd"`
		}
		json.Unmarshal(msg.Params, &p)
		if p.CWD == "" {
			f.respond(conn, msg.ID, nil, &acp.RPCError{Code: -32602, Message: "Invalid params: cwd is required"})
			return
		}
		f.mu.Lock()
		_, known := f.sessions[p.SessionID]
		if known {
			f.loadedSess = append(f.loadedSess, p.SessionID)
		}
		f.mu.Unlock()
		if known {
			f.respond(conn, msg.ID, map[string]any{"configOptions": f.modelConfigOptions(p.SessionID)}, nil)
		} else {
			f.respond(conn, msg.ID, nil, &acp.RPCError{Code: -32602, Message: "unknown session: " + p.SessionID})
		}
	case "session/close":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(msg.Params, &p)
		f.mu.Lock()
		f.closedSess = append(f.closedSess, p.SessionID)
		delete(f.sessions, p.SessionID)
		f.mu.Unlock()
		f.respond(conn, msg.ID, map[string]any{}, nil)
	case "session/set_config_option":
		var p struct {
			SessionID string `json:"sessionId"`
			ConfigID  string `json:"configId"`
			Value     any    `json:"value"`
		}
		json.Unmarshal(msg.Params, &p)
		if p.ConfigID == "" {
			f.respond(conn, msg.ID, nil, &acp.RPCError{Code: -32602, Message: "Invalid params: configId is required"})
			return
		}
		f.mu.Lock()
		if f.configOpts[p.SessionID] == nil {
			f.configOpts[p.SessionID] = map[string]any{}
		}
		if p.ConfigID == "model" && len(f.models) > 0 {
			value, _ := p.Value.(string)
			valid := false
			for _, m := range f.models {
				if m.Value == value {
					valid = true
				}
			}
			if !valid {
				f.mu.Unlock()
				f.respond(conn, msg.ID, nil, &acp.RPCError{Code: -32602, Message: "unknown model: " + value})
				return
			}
		}
		f.configOpts[p.SessionID][p.ConfigID] = p.Value
		f.mu.Unlock()
		f.respond(conn, msg.ID, map[string]any{"configOptions": f.modelConfigOptions(p.SessionID)}, nil)
	case "session/prompt":
		var p struct {
			SessionID string             `json:"sessionId"`
			Prompt    []acp.ContentBlock `json:"prompt"`
		}
		json.Unmarshal(msg.Params, &p)
		text := ""
		for _, b := range p.Prompt {
			text += b.Text
		}
		f.mu.Lock()
		f.sessions[p.SessionID] = append(f.sessions[p.SessionID], text)
		script := f.promptScript
		sendPerm := f.sendPermission
		block := f.blockUntilCancel
		if block {
			f.waitCancel = make(chan struct{})
		}
		waitCancel := f.waitCancel
		f.mu.Unlock()
		go func() {
			if sendPerm {
				permID := int64(1000 + f.cancelCount.Load() + f.newCount.Load())
				b, _ := json.Marshal(map[string]any{
					"sessionId": p.SessionID,
					"toolCall":  map[string]any{"toolCallId": "tc-1"},
					"options": []map[string]any{
						{"optionId": "allow_once", "name": "Allow once"},
						{"optionId": "reject_once", "name": "Reject once"},
					},
				})
				f.write(conn, acp.Message{JSONRPC: "2.0", ID: &permID, Method: "session/request_permission", Params: b})
				f.mu.Lock()
				f.events = append(f.events, "perm-req")
				f.mu.Unlock()
			}
			if script != nil {
				for _, u := range script(p.SessionID, text) {
					f.notify(conn, "session/update", map[string]any{"sessionId": p.SessionID, "update": u})
				}
			}
			if block {
				select {
				case <-waitCancel:
					f.respond(conn, msg.ID, map[string]any{"stopReason": "cancelled"}, nil)
				case <-time.After(30 * time.Second):
					f.respond(conn, msg.ID, map[string]any{"stopReason": "end_turn"}, nil)
				}
				return
			}
			f.respond(conn, msg.ID, map[string]any{
				"stopReason": "end_turn",
				"usage":      map[string]any{"inputTokens": 10, "outputTokens": 5, "totalTokens": 15},
			}, nil)
		}()
	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(msg.Params, &p)
		f.cancelCount.Add(1)
		f.mu.Lock()
		f.events = append(f.events, "cancel")
		if f.waitCancel != nil {
			close(f.waitCancel)
			f.waitCancel = nil
		}
		f.mu.Unlock()
		f.respond(conn, msg.ID, map[string]any{}, nil)
	default:
		f.respond(conn, msg.ID, nil, &acp.RPCError{Code: -32601, Message: "unknown method " + msg.Method})
	}
}
