package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
)

type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("acp rpc error %d: %s", e.Code, e.Message)
}

type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type Usage struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
	TotalTokens  int `json:"totalTokens"`
}

type SessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Content       *ContentBlock   `json:"content,omitempty"`
	ToolCallID    string          `json:"toolCallId,omitempty"`
	Title         string          `json:"title,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	Status        string          `json:"status,omitempty"`
	RawInput      json.RawMessage `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage `json:"rawOutput,omitempty"`
	Usage         *Usage          `json:"usage,omitempty"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
}

type PermissionRequest struct {
	ID        int64
	SessionID string
	ToolCall  json.RawMessage
	Options   []PermissionOption
	Raw       json.RawMessage
}

type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type PromptResult struct {
	StopReason string `json:"stopReason"`
	Usage      *Usage `json:"usage,omitempty"`
}

type ConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ConfigOption struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Type         string              `json:"type"`
	CurrentValue json.RawMessage     `json:"currentValue,omitempty"`
	Options      []ConfigOptionValue `json:"options,omitempty"`
}

func (o ConfigOption) CurrentString() string {
	var s string
	if err := json.Unmarshal(o.CurrentValue, &s); err != nil {
		return ""
	}
	return s
}

func ModelConfigOption(options []ConfigOption) (ConfigOption, bool) {
	for _, o := range options {
		if o.ID == "model" && o.Type == "select" {
			return o, true
		}
	}
	return ConfigOption{}, false
}

type InitializeResult struct {
	ProtocolVersion   int             `json:"protocolVersion"`
	AgentInfo         json.RawMessage `json:"agentInfo,omitempty"`
	AgentCapabilities struct {
		LoadSession bool `json:"loadSession"`
	} `json:"agentCapabilities"`
}

type Client struct {
	rwc       io.ReadWriteCloser
	writeMu   sync.Mutex
	nextID    atomic.Int64
	mu        sync.Mutex
	pending   map[int64]chan Message
	updateMu  sync.RWMutex
	onUpdate  map[string][]func(SessionUpdate)
	permMu    sync.RWMutex
	onPerm    func(PermissionRequest) PermissionOutcome
	permPend  map[int64]string
	closed    chan struct{}
	closeOnce sync.Once
	logf      func(format string, args ...any)
}

func Spawn(command string, extraEnv []string) (*Client, error) {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty acp command")
	}
	cmd := exec.Command(fields[0], fields[1:]...)
	cmd.Env = append(cmd.Environ(), extraEnv...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %q: %w", command, err)
	}
	rwc := &processIO{stdin: stdin, stdout: stdout, cmd: cmd}
	return NewWithIO(rwc), nil
}

func NewWithIO(rwc io.ReadWriteCloser) *Client {
	c := &Client{
		rwc:      rwc,
		pending:  map[int64]chan Message{},
		onUpdate: map[string][]func(SessionUpdate){},
		permPend: map[int64]string{},
		closed:   make(chan struct{}),
		logf:     log.Printf,
	}
	go c.readLoop()
	return c
}

func (c *Client) SetLogger(f func(format string, args ...any)) {
	c.logf = f
}

func (c *Client) SetPermissionHandler(h func(PermissionRequest) PermissionOutcome) {
	c.permMu.Lock()
	defer c.permMu.Unlock()
	c.onPerm = h
}

func (c *Client) OnUpdate(sessionID string, fn func(SessionUpdate)) func() {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	c.onUpdate[sessionID] = append(c.onUpdate[sessionID], fn)
	return func() {
		c.updateMu.Lock()
		defer c.updateMu.Unlock()
		list := c.onUpdate[sessionID]
		for i, f := range list {
			if &f == &list[i] {
				c.onUpdate[sessionID] = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(c.onUpdate[sessionID]) == 0 {
			delete(c.onUpdate, sessionID)
		}
	}
}

func (c *Client) readLoop() {
	r := bufio.NewReader(c.rwc)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var msg Message
			if json.Unmarshal(line, &msg) == nil {
				c.dispatch(msg)
			}
		}
		if err != nil {
			c.closeOnce.Do(func() { close(c.closed) })
			c.failAllPending(io.ErrClosedPipe)
			return
		}
	}
}

func (c *Client) dispatch(msg Message) {
	if msg.Method != "" && msg.ID != nil {
		go c.handleAgentRequest(msg)
		return
	}
	if msg.Method != "" {
		if msg.Method == "session/update" {
			c.handleSessionUpdate(msg.Params)
		}
		return
	}
	if msg.ID != nil {
		c.mu.Lock()
		ch := c.pending[*msg.ID]
		delete(c.pending, *msg.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

func (c *Client) handleSessionUpdate(params json.RawMessage) {
	var p struct {
		SessionID string        `json:"sessionId"`
		Update    SessionUpdate `json:"update"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	c.updateMu.RLock()
	handlers := append([]func(SessionUpdate){}, c.onUpdate[p.SessionID]...)
	c.updateMu.RUnlock()
	for _, h := range handlers {
		h(p.Update)
	}
}

func (c *Client) handleAgentRequest(msg Message) {
	if msg.Method != "session/request_permission" {
		c.respond(msg.ID, nil, &RPCError{Code: -32601, Message: "unsupported agent request: " + msg.Method})
		return
	}
	var p struct {
		SessionID string             `json:"sessionId"`
		ToolCall  json.RawMessage    `json:"toolCall"`
		Options   []PermissionOption `json:"options"`
	}
	json.Unmarshal(msg.Params, &p)
	req := PermissionRequest{ID: *msg.ID, SessionID: p.SessionID, ToolCall: p.ToolCall, Options: p.Options, Raw: msg.Params}
	c.permMu.Lock()
	c.permPend[*msg.ID] = p.SessionID
	handler := c.onPerm
	c.permMu.Unlock()
	c.logf("acp: session/request_permission session=%s raw=%s", p.SessionID, string(msg.Params))
	outcome := PermissionOutcome{Outcome: "cancelled"}
	if handler != nil {
		outcome = handler(req)
	}
	c.permMu.Lock()
	_, stillPending := c.permPend[*msg.ID]
	delete(c.permPend, *msg.ID)
	c.permMu.Unlock()
	if stillPending {
		c.respond(msg.ID, map[string]any{"outcome": outcome}, nil)
	}
}

func (c *Client) failAllPending(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- Message{Error: &RPCError{Code: -32000, Message: err.Error()}}
	}
}

func (c *Client) call(ctx context.Context, method string, params any, result any) error {
	id := c.nextID.Add(1)
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	msg := Message{JSONRPC: "2.0", ID: &id, Method: method, Params: rawParams}
	ch := make(chan Message, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.write(msg); err != nil {
		return err
	}
	select {
	case resp := <-ch:
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, result); err != nil {
				return fmt.Errorf("%s: decode result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closed:
		return io.ErrClosedPipe
	}
}

func (c *Client) respond(id *int64, result any, rpcErr *RPCError) {
	msg := Message{JSONRPC: "2.0", ID: id}
	if rpcErr != nil {
		msg.Error = rpcErr
	} else {
		b, err := json.Marshal(result)
		if err != nil {
			msg.Error = &RPCError{Code: -32603, Message: err.Error()}
		} else {
			msg.Result = b
		}
	}
	c.write(msg)
}

func (c *Client) write(msg Message) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.rwc.Write(append(b, '\n'))
	return err
}

func (c *Client) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.rwc.Close()
}

func (c *Client) Initialize(ctx context.Context) (*InitializeResult, error) {
	var res InitializeResult
	err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientInfo":      map[string]any{"name": "vibe-openai-bridge", "version": "0.1.0"},
	}, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

type NewSessionResult struct {
	SessionID     string         `json:"sessionId"`
	ConfigOptions []ConfigOption `json:"configOptions"`
}

func (c *Client) SessionNew(ctx context.Context, cwd string) (*NewSessionResult, error) {
	var res NewSessionResult
	err := c.call(ctx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}}, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) SessionLoad(ctx context.Context, sessionID, cwd string) ([]ConfigOption, error) {
	var res struct {
		ConfigOptions []ConfigOption `json:"configOptions"`
	}
	err := c.call(ctx, "session/load", map[string]any{"sessionId": sessionID, "cwd": cwd, "mcpServers": []any{}}, &res)
	if err != nil {
		return nil, err
	}
	return res.ConfigOptions, nil
}

func (c *Client) SessionClose(ctx context.Context, sessionID string) error {
	return c.call(ctx, "session/close", map[string]any{"sessionId": sessionID}, nil)
}

func (c *Client) SetConfigOption(ctx context.Context, sessionID, key string, value any) ([]ConfigOption, error) {
	var res struct {
		ConfigOptions []ConfigOption `json:"configOptions"`
	}
	err := c.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID, "configId": key, "value": value,
	}, &res)
	if err != nil {
		return nil, err
	}
	return res.ConfigOptions, nil
}

func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []ContentBlock) (*PromptResult, error) {
	var res PromptResult
	err := c.call(ctx, "session/prompt", map[string]any{"sessionId": sessionID, "prompt": blocks}, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	c.permMu.Lock()
	ids := []int64{}
	for id, sid := range c.permPend {
		if sid == sessionID {
			ids = append(ids, id)
		}
	}
	c.permMu.Unlock()
	for _, id := range ids {
		c.respond(&id, map[string]any{"outcome": PermissionOutcome{Outcome: "cancelled"}}, nil)
		c.permMu.Lock()
		delete(c.permPend, id)
		c.permMu.Unlock()
	}
	return c.call(ctx, "session/cancel", map[string]any{"sessionId": sessionID}, nil)
}

type processIO struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	cmd    *exec.Cmd
}

func (p *processIO) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *processIO) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *processIO) Close() error {
	p.stdin.Close()
	p.stdout.Close()
	return p.cmd.Wait()
}
