package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	BindAddr         string
	Port             string
	Token            string
	ACPCommand       string
	StateFile        string
	SessionCWD       string
	SessionTTL       time.Duration
	ModelID          string
	SessionMode      string
	PermissionPolicy string
}

func Load() (Config, error) {
	cfg := Config{
		BindAddr:         envOr("BRIDGE_BIND_ADDR", "127.0.0.1"),
		Port:             envOr("BRIDGE_PORT", "8080"),
		ACPCommand:       envOr("BRIDGE_ACP_COMMAND", "vibe-acp"),
		SessionCWD:       envOr("BRIDGE_SESSION_CWD", "."),
		ModelID:          envOr("BRIDGE_MODEL_ID", "vibe-acp"),
		SessionMode:      envOr("BRIDGE_SESSION_MODE", "accept-edits"),
		PermissionPolicy: envOr("BRIDGE_PERMISSION_POLICY", "allow"),
	}

	token := os.Getenv("BRIDGE_AUTH_TOKEN")
	if token == "" {
		tokenFile := os.Getenv("BRIDGE_AUTH_TOKEN_FILE")
		if tokenFile == "" {
			return Config{}, fmt.Errorf("no auth token configured: set BRIDGE_AUTH_TOKEN or BRIDGE_AUTH_TOKEN_FILE")
		}
		data, err := os.ReadFile(tokenFile)
		if err != nil {
			return Config{}, fmt.Errorf("read BRIDGE_AUTH_TOKEN_FILE: %w", err)
		}
		token = strings.TrimSpace(string(data))
	}
	if token == "" {
		return Config{}, fmt.Errorf("auth token is empty")
	}
	cfg.Token = token

	stateFile := os.Getenv("BRIDGE_STATE_FILE")
	if stateFile == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Config{}, fmt.Errorf("resolve state file default: %w", err)
		}
		stateFile = filepath.Join(home, ".vibe-acp-bridge", "sessions.json")
	}
	cfg.StateFile = stateFile

	ttlRaw := envOr("BRIDGE_SESSION_TTL", "30m")
	ttl, err := time.ParseDuration(ttlRaw)
	if err != nil {
		return Config{}, fmt.Errorf("parse BRIDGE_SESSION_TTL: %w", err)
	}
	cfg.SessionTTL = ttl

	switch cfg.SessionMode {
	case "default", "plan", "accept-edits", "auto-approve", "chat":
	default:
		return Config{}, fmt.Errorf("invalid BRIDGE_SESSION_MODE %q (want default, plan, accept-edits, auto-approve or chat)", cfg.SessionMode)
	}
	switch cfg.PermissionPolicy {
	case "allow", "deny":
	default:
		return Config{}, fmt.Errorf("invalid BRIDGE_PERMISSION_POLICY %q (want allow or deny)", cfg.PermissionPolicy)
	}

	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
