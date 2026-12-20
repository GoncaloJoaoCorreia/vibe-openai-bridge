package sessions

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp/acptest"
)

func newPolicyManager(t *testing.T, client *acp.Client, policy string) *Manager {
	t.Helper()
	m, err := NewManager(client, filepath.Join(t.TempDir(), "sessions.json"), time.Hour, t.TempDir(), "accept-edits", policy)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return m
}

func TestSessionModeSetAfterNew(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	m := newPolicyManager(t, client, "allow")
	ctx := context.Background()

	_, sess, err := m.PromptTurn(ctx, "conv-mode", "", []acp.ContentBlock{{Type: "text", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}
	if got := fake.ConfigOptions(sess.ID)["mode"]; got != "accept-edits" {
		t.Fatalf("mode config option = %v, want accept-edits", got)
	}
}

func TestPermissionPolicyAllow(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	fake.SetSendPermission(true)
	m := newPolicyManager(t, client, "allow")

	res, _, err := m.PromptTurn(context.Background(), "conv-allow", "", []acp.ContentBlock{{Type: "text", Text: "do it"}}, nil)
	if err != nil {
		t.Fatalf("approval-gated turn hung or failed: %v", err)
	}
	if res.StopReason != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn (turn must complete)", res.StopReason)
	}
	select {
	case outcome := <-fake.PermOutcomes():
		if outcome.Outcome != "selected" || outcome.OptionID != "allow_once" {
			t.Fatalf("outcome = %+v, want selected/allow_once", outcome)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no permission outcome recorded")
	}
}

func TestPermissionPolicyDeny(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	fake.SetSendPermission(true)
	m := newPolicyManager(t, client, "deny")

	if _, _, err := m.PromptTurn(context.Background(), "conv-deny", "", []acp.ContentBlock{{Type: "text", Text: "do it"}}, nil); err != nil {
		t.Fatalf("turn failed: %v", err)
	}
	select {
	case outcome := <-fake.PermOutcomes():
		if outcome.OptionID != "reject_once" {
			t.Fatalf("outcome = %+v, want selected/reject_once", outcome)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no permission outcome recorded")
	}
}

func TestCancelAnswersPendingPermissionBeforeCancel(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	m := newPolicyManager(t, client, "allow")
	ctx := context.Background()

	_, sess, err := m.PromptTurn(ctx, "conv-cancel", "", []acp.ContentBlock{{Type: "text", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}

	fake.SetSendPermission(true)
	fake.SetBlockUntilCancel(true)
	release := make(chan struct{})
	client.SetPermissionHandler(func(req acp.PermissionRequest) acp.PermissionOutcome {
		<-release
		return acp.PermissionOutcome{Outcome: "selected", OptionID: "allow_once"}
	})

	promptDone := make(chan error, 1)
	go func() {
		res, _, err := m.PromptTurn(ctx, "conv-cancel", "", []acp.ContentBlock{{Type: "text", Text: "block me"}}, nil)
		if err == nil && res.StopReason != "cancelled" {
			err = errWrongStopReason(res.StopReason)
		}
		promptDone <- err
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		found := false
		for _, e := range fake.Events() {
			if e == "perm-req" {
				found = true
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake never sent the permission request")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := m.CancelTurn(ctx, "conv-cancel"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	close(release)

	select {
	case err := <-promptDone:
		if err != nil {
			t.Fatalf("blocked prompt after cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("prompt did not resolve after session/cancel")
	}

	events := fake.Events()
	permIdx, cancelIdx := -1, -1
	for i, e := range events {
		if permIdx == -1 && e == "perm:cancelled:" {
			permIdx = i
		}
		if e == "cancel" {
			cancelIdx = i
		}
	}
	if permIdx == -1 {
		t.Fatalf("no cancelled permission answer recorded, events = %v", events)
	}
	if cancelIdx == -1 || permIdx > cancelIdx {
		t.Fatalf("permission must be answered cancelled before session/cancel, events = %v", events)
	}

	loadCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := client.SessionLoad(loadCtx, sess.ID, t.TempDir()); err != nil {
		t.Fatalf("session store not loadable after cancel (#1221): %v", err)
	}
}

type errWrongStopReason string

func (e errWrongStopReason) Error() string { return "unexpected stopReason: " + string(e) }
