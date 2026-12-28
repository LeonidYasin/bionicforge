package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bionicforge/internal/agent"
	"bionicforge/internal/config"
	"bionicforge/internal/diag"
	"bionicforge/internal/memory"
	"bionicforge/internal/router"
	"bionicforge/internal/tools"
	"bionicforge/internal/web"
)

type Server struct {
	mu           sync.RWMutex
	cfg          config.Config
	store        *memory.Store
	hub          *diag.Hub
	prompts      *tools.PromptBroker
	bg           *tools.BgManager
	buildVariant string
	mux          *http.ServeMux
}

func New(cfg config.Config, store *memory.Store, buildVariant string) *Server {
	if buildVariant == "" {
		buildVariant = "bionic-arm64"
	}
	hub := diag.NewHub(cfg.DataDir)
	hub.Log("go", "info", fmt.Sprintf("BionicForge v%s started (variant=%s, ws=%s)", config.AppVersion, buildVariant, cfg.WorkspaceDir), nil)
	s := &Server{
		cfg:          cfg,
		store:        store,
		hub:          hub,
		prompts:      tools.NewPromptBroker(),
		bg:           tools.NewBgManager(),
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
	s.mux.HandleFunc("POST /api/cloud/models", s.handleCloudModels)
	s.mux.HandleFunc("POST /api/ssh/keygen", s.handleSSHKeygen)
	s.mux.HandleFunc("POST /api/ssh/test", s.handleSSHTest)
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
	s.mux.HandleFunc("POST /api/prompt/respond", s.handlePromptRespond)
	s.mux.HandleFunc("GET /api/shizuku/status", s.handleShizukuStatus)
	s.mux.HandleFunc("POST /api/shizuku/request", s.handleShizukuRequest)
	s.mux.HandleFunc("POST /api/apk/install", s.handleApkInstall)
	s.mux.HandleFunc("GET /api/diag/logs", s.handleDiagLogs)
	s.mux.HandleFunc("POST /api/diag/log", s.handleDiagLogPost)
	s.mux.HandleFunc("POST /api/diag/ui-state", s.handleDiagUIState)
	s.mux.HandleFunc("POST /api/diag/screen", s.handleDiagScreenPost)
	s.mux.HandleFunc("GET /api/diag/screen.png", s.handleDiagScreenGet)
	s.mux.HandleFunc("GET /api/diag/snapshot", s.handleDiagSnapshot)
	s.mux.HandleFunc("GET /api/diag/summary", s.handleDiagSummary)

	subFS, _ := fs.Sub(web.Assets, ".")
	embeddedSrv := http.FileServer(http.FS(subFS))
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.getConfig()
		if cfg.DataDir != "" {
			ovDir := filepath.Join(cfg.DataDir, "web_override")
			if st, err := os.Stat(filepath.Join(ovDir, "index.html")); err == nil && !st.IsDir() {
				w.Header().Set("Cache-Control", "no-store")
				http.FileServer(http.Dir(ovDir)).ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		embeddedSrv.ServeHTTP(w, r)
	})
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
	if sanitized.ColabKey != "" {
		sanitized.ColabKey = "••••••"
	}
	if sanitized.TitaniumToken != "" {
		sanitized.TitaniumToken = "••••••"
	}
	sdk := tools.DetectSDK(cfg)
	shiz := tools.GetShizukuStatus(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"config":    sanitized,
		"probe":     probe,
		"phone_sdk": sdk,
		"shizuku":   shiz,
	})
}

func (s *Server) handleShizukuStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, tools.GetShizukuStatus(r.Context()))
}

func (s *Server) handleShizukuRequest(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, tools.RequestShizukuPermission(r.Context()))
}

func (s *Server) handleApkInstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		APKPath string `json:"apk_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "output": "invalid JSON"})
		return
	}
	writeJSON(w, http.StatusOK, tools.InstallAPKDirect(r.Context(), body.APKPath))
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
	if next.MaxAgentSteps < 0 {
		next.MaxAgentSteps = s.cfg.MaxAgentSteps
	}
	if next.CloudKey == "••••••" {
		next.CloudKey = s.cfg.CloudKey
	}
	if next.ColabKey == "••••••" {
		next.ColabKey = s.cfg.ColabKey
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

func (s *Server) handleCloudModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CloudBaseURL string `json:"cloud_base_url"`
		CloudKey     string `json:"cloud_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cfg := s.getConfig()
	base := strings.TrimSpace(body.CloudBaseURL)
	if base == "" {
		base = cfg.CloudBaseURL
	}
	key := strings.TrimSpace(body.CloudKey)
	if key == "" || key == "••••••" {
		key = cfg.CloudKey
	}
	models, err := router.FetchCloudModels(base, key)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "models": models})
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

func (s *Server) handleSSHTest(w http.ResponseWriter, r *http.Request) {
	cfg := s.getConfig()
	res := tools.TestSSHConnection(r.Context(), cfg)
	ok := strings.HasPrefix(strings.TrimSpace(res), "OK:")
	s.hub.Log("tools", map[bool]string{true: "info", false: "warn"}[ok], "SSH test: "+strings.TrimSpace(res), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "output": strings.TrimSpace(res)})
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
		"installed_version":     cfg.InstalledVersion,
		"installed_version_code": cfg.InstalledVersionCode,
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
			"phone_sdk":      tools.DetectSDK(cfg),
			"shizuku":        tools.GetShizukuStatus(r.Context()),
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
	s.hub.Log("agent", "info", fmt.Sprintf("turn start session=%s model=%q images=%d", sess.ID, req.Model, len(req.Images)), nil)
	sendEvent := func(ev agent.Event) {
		switch ev.Type {
		case "meta":
			s.hub.Log("router", "info", fmt.Sprintf("routed model=%s backend=%s tokens=%d/%d", ev.Model, ev.Backend, ev.Tokens, ev.Window), nil)
		case "effort":
			s.hub.Log("agent", "info", fmt.Sprintf("step=%d reasoning_effort=%s prev_tool=%s", ev.Step, ev.Text, ev.Tool), nil)
			return
		case "tool_start":
			s.hub.Log("tools", "info", fmt.Sprintf("tool_start %s %s", ev.Tool, ev.Args), nil)
		case "tool_end":
			s.hub.Log("tools", "info", fmt.Sprintf("tool_end %s (%d bytes)", ev.Tool, len(ev.Output)), nil)
		case "compacted":
			s.hub.Log("agent", "warn", ev.Text, nil)
		case "approval_required":
			s.hub.Log("agent", "warn", "approval required: "+ev.Command, nil)
		case "user_prompt":
			s.hub.Log("agent", "info", fmt.Sprintf("user_prompt %s (%s): %s", ev.PromptID, ev.PromptMode, ev.Question), nil)
		case "error":
			s.hub.Log("agent", "error", ev.Text, nil)
		case "done":
			s.hub.Log("agent", "info", fmt.Sprintf("turn done model=%s tokens=%d/%d steps=%d", ev.Model, ev.Tokens, ev.Window, ev.Step), nil)
		}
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

	promptFn := func(pCtx context.Context, preq tools.PromptRequest) (tools.PromptReply, error) {
		return s.prompts.Wait(pCtx, preq, func(pr tools.PromptRequest) {
			sendEvent(agent.Event{
				Type:        "user_prompt",
				PromptID:    pr.ID,
				PromptMode:  pr.Mode,
				Title:       pr.Title,
				Question:    pr.Question,
				OutputTail:  pr.OutputTail,
				Command:     pr.Command,
				Options:     pr.Options,
				AllowCustom: pr.AllowCustom,
			})
		}, 5*time.Minute)
	}

	if err := agent.RunTurnWithPrompt(ctx, cfg, s.store, &sess, req.Message, req.Images, req.Model, req.ApprovedCommands, promptFn, s.bg, sendEvent); err != nil {
		sendEvent(agent.Event{Type: "error", Text: err.Error()})
	}
}

func (s *Server) handlePromptRespond(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PromptID string `json:"prompt_id"`
		Value    string `json:"value"`
		YesAll   bool   `json:"yes_all"`
		Abort    bool   `json:"abort"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ok := s.prompts.Respond(strings.TrimSpace(body.PromptID), tools.PromptReply{
		Value:  body.Value,
		YesAll: body.YesAll,
		Abort:  body.Abort,
	})
	s.hub.Log("agent", "info", fmt.Sprintf("prompt respond id=%s ok=%v abort=%v yes_all=%v value=%q", body.PromptID, ok, body.Abort, body.YesAll, body.Value), nil)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "prompt expired or not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDiagLogs(w http.ResponseWriter, r *http.Request) {
	limit := 150
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	writeJSON(w, http.StatusOK, map[string]any{
		"logs": s.hub.Logs(limit, source),
	})
}

func (s *Server) handleDiagLogPost(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source  string `json:"source"`
		Level   string `json:"level"`
		Message string `json:"message"`
		Meta    any    `json:"meta"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.hub.Log(body.Source, body.Level, body.Message, body.Meta)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDiagUIState(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UIBridgeURL *string       `json:"ui_bridge_url"`
		Foreground  *bool         `json:"foreground"`
		UIState     *diag.UIState `json:"ui_state"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.UIBridgeURL != nil || body.Foreground != nil {
		url := ""
		if body.UIBridgeURL != nil {
			url = *body.UIBridgeURL
		}
		fg := false
		if body.Foreground != nil {
			fg = *body.Foreground
		}
		s.hub.SetUIBridge(url, fg)
	}
	if body.UIState != nil {
		s.hub.SetUIState(*body.UIState)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDiagScreenPost(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil || len(raw) < 8 {
		http.Error(w, "invalid png payload", http.StatusBadRequest)
		return
	}
	trigger := strings.TrimSpace(r.URL.Query().Get("trigger"))
	if trigger == "" {
		trigger = "upload"
	}
	if err := s.hub.SaveScreen(raw, trigger); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.hub.Log("kotlin", "info", fmt.Sprintf("screen captured (%s, %d bytes)", trigger, len(raw)), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bytes": len(raw)})
}

func (s *Server) handleDiagScreenGet(w http.ResponseWriter, r *http.Request) {
	pngBytes, mode, info, err := s.hub.GetScreen()
	if err != nil {
		http.Error(w, "no screenshot available yet: "+err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-BionicForge-Screen", mode)
	w.Header().Set("X-BionicForge-Captured-At", strconv.FormatInt(info.CapturedAt, 10))
	w.Header().Set("X-BionicForge-Trigger", info.Trigger)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pngBytes)
}

func (s *Server) handleDiagSnapshot(w http.ResponseWriter, r *http.Request) {
	cfg := s.getConfig()
	probe := router.ProbeAll(cfg, tools.ResolveTitaniumToken(cfg))
	uiState, screen := s.hub.State()
	sessions := s.store.ListSessions()
	var activeSess *memory.Session
	if uiState.SessionID != "" {
		if loaded, err := s.store.LoadSession(uiState.SessionID); err == nil {
			activeSess = &loaded
		}
	} else if len(sessions) > 0 {
		if loaded, err := s.store.LoadSession(sessions[0].ID); err == nil {
			activeSess = &loaded
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app":            config.AppName,
		"version":        config.AppVersion,
		"version_code":   config.VersionCode,
		"installed_version":     cfg.InstalledVersion,
		"installed_version_code": cfg.InstalledVersionCode,
		"build_variant":  s.buildVariant,
		"probe":          probe,
		"ui_state":       uiState,
		"screen":         screen,
		"sessions_count": len(sessions),
		"active_session": activeSess,
		"recent_logs":    s.hub.Logs(100, ""),
	})
}

func (s *Server) handleDiagSummary(w http.ResponseWriter, r *http.Request) {
	cfg := s.getConfig()
	uiState, screen := s.hub.State()
	sessions := s.store.ListSessions()
	var activeID string
	if uiState.SessionID != "" {
		activeID = uiState.SessionID
	} else if len(sessions) > 0 {
		activeID = sessions[0].ID
	}
	var activeTitle string
	for _, sess := range sessions {
		if sess.ID == activeID {
			activeTitle = sess.Title
			break
		}
	}
	var recentErrors []diag.Entry
	levelCounts := map[string]int{}
	for _, e := range s.hub.Logs(400, "") {
		levelCounts[e.Level] = levelCounts[e.Level] + 1
		if strings.EqualFold(e.Level, "error") || strings.EqualFold(e.Level, "warn") {
			recentErrors = append(recentErrors, e)
		}
	}
	if len(recentErrors) > 10 {
		recentErrors = recentErrors[len(recentErrors)-10:]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app":            config.AppName,
		"version":        config.AppVersion,
		"version_code":   config.VersionCode,
		"installed_version":     cfg.InstalledVersion,
		"installed_version_code": cfg.InstalledVersionCode,
		"build_variant":  s.buildVariant,
		"sessions_count": len(sessions),
		"active_session": map[string]any{"id": activeID, "title": activeTitle},
		"screen":         screen,
		"ui_last_error":  uiState.LastError,
		"streaming":      uiState.Streaming,
		"level_counts":   levelCounts,
		"recent_errors":  recentErrors,
	})
}
