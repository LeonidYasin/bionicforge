package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"bionicforge/internal/agent"
	"bionicforge/internal/config"
	"bionicforge/internal/memory"
	"bionicforge/internal/router"
	"bionicforge/internal/tools"
	"bionicforge/internal/web"
)

type Server struct {
	mu           sync.RWMutex
	cfg          config.Config
	store        *memory.Store
	buildVariant string
	mux          *http.ServeMux
}

func New(cfg config.Config, store *memory.Store, buildVariant string) *Server {
	if buildVariant == "" {
		buildVariant = "bionic-arm64"
	}
	s := &Server{
		cfg:          cfg,
		store:        store,
		buildVariant: buildVariant,
		mux:          http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) getConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("PUT /api/config", s.handlePutConfig)
	s.mux.HandleFunc("POST /api/ssh/keygen", s.handleSSHKeygen)
	s.mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	s.mux.HandleFunc("GET /api/sessions/{id}", s.handleGetSession)
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	s.mux.HandleFunc("POST /api/sessions/{id}/compact", s.handleCompactSession)
	s.mux.HandleFunc("GET /api/knowledge", s.handleListKnowledge)
	s.mux.HandleFunc("POST /api/knowledge", s.handleAddKnowledge)
	s.mux.HandleFunc("DELETE /api/knowledge", s.handleDeleteKnowledge)
	s.mux.HandleFunc("GET /api/about", s.handleAbout)
	s.mux.HandleFunc("GET /api/docs", s.handleDocs)
	s.mux.HandleFunc("POST /api/chat/stream", s.handleChatStream)

	subFS, _ := fs.Sub(web.Assets, ".")
	fileSrv := http.FileServer(http.FS(subFS))
	s.mux.Handle("GET /", fileSrv)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"app":     config.AppName,
		"version": config.AppVersion,
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.getConfig()
	probe := router.ProbeAll(cfg, tools.ResolveTitaniumToken(cfg))
	sanitized := cfg
	if sanitized.CloudKey != "" {
		sanitized.CloudKey = "••••••"
	}
	if sanitized.TitaniumToken != "" {
		sanitized.TitaniumToken = "••••••"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config": sanitized,
		"probe":  probe,
	})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.getConfig()
	pub := config.PublicSSHKey(cfg)
	if pub == "" {
		s.mu.Lock()
		if created, err := config.EnsureSSHKey(&s.cfg, false); err == nil {
			pub = created
			_ = config.Save(s.cfg)
		}
		s.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":         cfg,
		"ssh_public_key": pub,
	})
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var next config.Config
	if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	// Keep internal immutable paths safe if omitted
	if strings.TrimSpace(next.DataDir) == "" {
		next.DataDir = s.cfg.DataDir
	}
	if strings.TrimSpace(next.BindAddr) == "" {
		next.BindAddr = s.cfg.BindAddr
	}
	if strings.TrimSpace(next.SSHKeyPath) == "" {
		next.SSHKeyPath = s.cfg.SSHKeyPath
	}
	if next.MaxAgentSteps <= 0 {
		next.MaxAgentSteps = s.cfg.MaxAgentSteps
	}
	if next.CloudKey == "••••••" {
		next.CloudKey = s.cfg.CloudKey
	}
	if next.TitaniumToken == "••••••" {
		next.TitaniumToken = s.cfg.TitaniumToken
	}
	if err := config.Save(next); err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.cfg = next
	s.store.SetEmbedURL(next.EmbedBaseURL)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": next})
}

func (s *Server) handleSSHKeygen(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	pub, err := config.EnsureSSHKey(&s.cfg, true)
	if err == nil {
		_ = config.Save(s.cfg)
	}
	s.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"public_key": pub})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.store.ListSessions()})
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.store.LoadSession(id)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	cfg := s.getConfig()
	probe := router.ProbeAll(cfg, tools.ResolveTitaniumToken(cfg))
	tgt, err := router.ResolveTarget(cfg, probe, sess.Model, false)
	win := 16384
	if err == nil && tgt.ContextWindow > 0 {
		win = tgt.ContextWindow
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session": sess,
		"tokens":  agent.EstimateSessionTokens(&sess),
		"window":  win,
	})
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteSession(id); err != nil && !os.IsNotExist(err) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCompactSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.store.LoadSession(id)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	cfg := s.getConfig()
	probe := router.ProbeAll(cfg, tools.ResolveTitaniumToken(cfg))
	tgt, err := router.ResolveTarget(cfg, probe, sess.Model, false)
	win := 16384
	if err != nil {
		tgt = router.Target{ContextWindow: win}
	} else if tgt.ContextWindow > 0 {
		win = tgt.ContextWindow
	}
	compacted, tokens, err := agent.CompactSession(r.Context(), cfg, s.store, tgt, &sess, true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"compacted": compacted,
		"tokens":    tokens,
		"window":    win,
	})
}

func (s *Server) handleListKnowledge(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q != "" {
		hits := s.store.SearchKnowledge(q, 20)
		items := make([]memory.KnowledgeItem, 0, len(hits))
		for _, h := range hits {
			items = append(items, h.Item)
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.ListKnowledge(100)})
}

func (s *Server) handleAddKnowledge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind    string `json:"kind"`
		Title   string `json:"title"`
		Content string `json:"content"`
		Project string `json:"project"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	item, err := s.store.AddKnowledge(body.Kind, body.Title, body.Content, body.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (s *Server) handleDeleteKnowledge(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	if err := s.store.DeleteKnowledge(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAbout(w http.ResponseWriter, r *http.Request) {
	cfg := s.getConfig()
	probe := router.ProbeAll(cfg, tools.ResolveTitaniumToken(cfg))
	writeJSON(w, http.StatusOK, map[string]any{
		"app_name":      config.AppName,
		"version":       config.AppVersion,
		"version_code":  config.VersionCode,
		"package_id":    config.PackageID,
		"build_variant": s.buildVariant,
		"purpose":       "Нативный ARM64 Go-агент и оркестратор локальных LLM (ПК по LAN + смартфон EdgeBridge AI) с долгосрочной памятью (RAG), прямым SSH на ПК и управлением браузерами через MCP.",
		"data_sources": []string{
			fmt.Sprintf("PC LLM Router: %s", cfg.PCBaseURL),
			fmt.Sprintf("Phone EdgeBridge AI: %s", cfg.PhoneBaseURL),
			fmt.Sprintf("Embeddings API: %s", cfg.EmbedBaseURL),
			fmt.Sprintf("PC SSH: %s@%s", cfg.SSHUser, cfg.SSHHost),
			fmt.Sprintf("TubePilot MCP: %s", cfg.TubePilotURL),
			fmt.Sprintf("Titanium MCP: %s", cfg.TitaniumURL),
		},
		"permissions": []string{
			"android.permission.INTERNET",
			"android.permission.FOREGROUND_SERVICE",
			"android.permission.FOREGROUND_SERVICE_DATA_SYNC",
			"android.permission.WAKE_LOCK",
			"android.permission.POST_NOTIFICATIONS",
			"android.permission.MANAGE_EXTERNAL_STORAGE",
		},
		"runtime_status": map[string]any{
			"bind_addr":      cfg.BindAddr,
			"workspace_dir":  cfg.WorkspaceDir,
			"sessions_count": len(s.store.ListSessions()),
			"memory_items":   len(s.store.ListKnowledge(0)),
			"probe":          probe,
		},
	})
}

func (s *Server) handleDocs(w http.ResponseWriter, r *http.Request) {
	cfg := s.getConfig()
	readme := web.DefaultReadme()
	for _, p := range []string{
		filepath.Join(cfg.WorkspaceDir, "bionicforge", "README.md"),
		filepath.Join(cfg.WorkspaceDir, "README.md"),
	} {
		if raw, err := os.ReadFile(p); err == nil && strings.Contains(string(raw), "BionicForge") {
			readme = string(raw)
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"readme":    readme,
		"help_html": web.DefaultHelpHTML(config.PackageID, config.AppVersion, s.buildVariant),
	})
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID        string          `json:"session_id"`
		Message          string          `json:"message"`
		Images           []string        `json:"images"`
		Model            string          `json:"model"`
		ApprovedCommands map[string]bool `json:"approved_commands"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	cfg := s.getConfig()
	var sess memory.Session
	if req.SessionID != "" {
		if loaded, err := s.store.LoadSession(req.SessionID); err == nil {
			sess = loaded
		}
	}
	if sess.ID == "" {
		sess = memory.Session{Workspace: cfg.WorkspaceDir, Title: "New Session"}
	}
	if req.Model != "" {
		sess.Model = req.Model
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	var writeMu sync.Mutex
	sendEvent := func(ev agent.Event) {
		payload := struct {
			agent.Event
			SessionID string `json:"session_id,omitempty"`
		}{Event: ev, SessionID: sess.ID}
		b, _ := json.Marshal(payload)
		writeMu.Lock()
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
		writeMu.Unlock()
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	if err := agent.RunTurn(ctx, cfg, s.store, &sess, req.Message, req.Images, req.Model, req.ApprovedCommands, sendEvent); err != nil {
		sendEvent(agent.Event{Type: "error", Text: err.Error()})
	}
}
