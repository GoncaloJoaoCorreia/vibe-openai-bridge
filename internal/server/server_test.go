package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/config"
)

func testConfig() config.Config {
	return config.Config{
		BindAddr: "127.0.0.1",
		Port:     "0",
		Token:    "test-token",
	}
}

func doRequest(t *testing.T, h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthzRequiresToken(t *testing.T) {
	h := New(testConfig(), nil).Handler()

	if rec := doRequest(t, h, "GET", "/healthz", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: got %d, want 401", rec.Code)
	}
	if rec := doRequest(t, h, "GET", "/healthz", "wrong-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: got %d, want 401", rec.Code)
	} else if rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("401 responses should carry WWW-Authenticate")
	}
	rec := doRequest(t, h, "GET", "/healthz", "test-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("correct token: got %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("body = %v, want status ok", body)
	}
}

func TestAuthAppliesToAllRoutes(t *testing.T) {
	h := New(testConfig(), nil).Handler()
	for _, path := range []string{"/healthz", "/v1/models", "/v1/chat/completions", "/anything-else"} {
		if rec := doRequest(t, h, "GET", path, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without token: got %d, want 401", path, rec.Code)
		}
	}
}

func TestValidateBindAddr(t *testing.T) {
	loopback := []string{"127.0.0.1", "127.0.0.2", "127.1.2.3", "::1", "localhost", "127.0.0.1:8080"}
	for _, addr := range loopback {
		if err := ValidateBindAddr(addr); err != nil {
			t.Errorf("ValidateBindAddr(%q) = %v, want nil", addr, err)
		}
	}
	nonLoopback := []string{"0.0.0.0", "192.168.1.10", "10.0.0.5", "::", "example.com", "0.0.0.0:8080"}
	for _, addr := range nonLoopback {
		if err := ValidateBindAddr(addr); err == nil {
			t.Errorf("ValidateBindAddr(%q) = nil, want error", addr)
		} else if !strings.Contains(err.Error(), "loopback") && !strings.Contains(err.Error(), "not an IP") {
			t.Errorf("ValidateBindAddr(%q) error should explain loopback refusal, got %v", addr, err)
		}
	}
}

func TestListenAndServeRefusesNonLoopback(t *testing.T) {
	cfg := testConfig()
	cfg.BindAddr = "0.0.0.0"
	srv := New(cfg, nil)
	if err := srv.ListenAndServe(); err == nil {
		t.Fatal("ListenAndServe on 0.0.0.0 should fail")
	}
}
