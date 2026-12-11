package main

import (
	"context"
	"log"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/config"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/server"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/sessions"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	client, err := acp.Spawn(cfg.ACPCommand, nil)
	if err != nil {
		log.Fatalf("acp: %v", err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	info, err := client.Initialize(ctx)
	cancel()
	if err != nil {
		log.Fatalf("acp initialize: %v", err)
	}
	log.Printf("acp agent connected (loadSession=%v)", info.AgentCapabilities.LoadSession)

	mgr, err := sessions.NewManager(client, cfg.StateFile, cfg.SessionTTL, cfg.SessionCWD, cfg.SessionMode, cfg.PermissionPolicy)
	if err != nil {
		log.Fatalf("sessions: %v", err)
	}
	srv := server.New(cfg, mgr)
	log.Printf("vibe-openai-bridge listening on %s:%s", cfg.BindAddr, cfg.Port)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("server: %v", err)
	}
}
