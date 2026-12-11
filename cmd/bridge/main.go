package main

import (
	"log"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/config"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/server"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	srv := server.New(cfg)
	log.Printf("vibe-openai-bridge listening on %s:%s", cfg.BindAddr, cfg.Port)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("server: %v", err)
	}
}
