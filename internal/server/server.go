package server

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/config"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/sessions"
)

type Server struct {
	cfg     config.Config
	backend *sessions.Manager
	mux     *http.ServeMux
	router  http.Handler
}

func New(cfg config.Config, backend *sessions.Manager) *Server {
	s := &Server{cfg: cfg, backend: backend, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.registerChatRoutes()
	s.router = s.authMiddleware(s.mux)
	return s
}

func (s *Server) Handler() http.Handler {
	return s.router
}

func (s *Server) ListenAndServe() error {
	if err := ValidateBindAddr(s.cfg.BindAddr); err != nil {
		return err
	}
	addr := net.JoinHostPort(s.cfg.BindAddr, s.cfg.Port)
	srv := &http.Server{Addr: addr, Handler: s.router}
	return srv.ListenAndServe()
}

func ValidateBindAddr(addr string) error {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("bind address %q is not a loopback address and is not an IP literal", addr)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("refusing to bind non-loopback address %q: vibe-acp sessions carry Vibe credentials and must never be exposed beyond the host", addr)
	}
	return nil
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(header, prefix) {
			writeAuthError(w)
			return
		}
		token := strings.TrimPrefix(header, prefix)
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.Token)) != 1 {
			writeAuthError(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeAuthError(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": "missing or invalid bearer token",
			"type":    "authentication_error",
			"code":    "invalid_token",
		},
	})
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
}
