package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
)

func TestHealthAndAboutAndDocs(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.PCBaseURL = ""
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""

	srv := New(cfg, store, "test-debug")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Health
	resp, err := http.Get(ts.URL + "/health")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health failed: err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	// 2. About
	resp, err = http.Get(ts.URL + "/api/about")
	if err != nil {
		t.Fatal(err)
	}
	var about map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&about)
	resp.Body.Close()
	if about["package_id"] != config.PackageID {
		t.Fatalf("unexpected package_id: %v", about["package_id"])
	}

	// 3. Docs & index.html
	resp, err = http.Get(ts.URL + "/api/docs")
	if err != nil {
		t.Fatal(err)
	}
	var docs map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&docs)
	resp.Body.Close()
	if !strings.Contains(docs["readme"], "BionicForge") || !strings.Contains(docs["help_html"], "EdgeBridge") {
		t.Fatalf("missing docs payload: %+v", docs)
	}

	// 4. Web UI root
	resp, err = http.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("root index failed: err=%v", err)
	}
	resp.Body.Close()

	// 5. Built-in diagnostics: log, ui-state, screen upload/download, snapshot
	logPayload := `{"source":"webview","level":"warn","message":"test diagnostic line"}`
	resp, err = http.Post(ts.URL+"/api/diag/log", "application/json", strings.NewReader(logPayload))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("diag log post failed: err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	uiPayload := `{"foreground":true,"ui_state":{"title":"BionicForge","viewport":"390x844","attached_count":1}}`
	resp, err = http.Post(ts.URL+"/api/diag/ui-state", "application/json", strings.NewReader(uiPayload))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("diag ui-state post failed: err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	fakePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	resp, err = http.Post(ts.URL+"/api/diag/screen?trigger=unit", "image/png", bytes.NewReader(fakePNG))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("diag screen post failed: err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/api/diag/screen.png")
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("X-BionicForge-Screen") != "cached" {
		t.Fatalf("diag screen get failed: err=%v resp=%v hdr=%s", err, resp, resp.Header.Get("X-BionicForge-Screen"))
	}
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/api/diag/snapshot")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("diag snapshot failed: err=%v resp=%v", err, resp)
	}
	var snap map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&snap)
	resp.Body.Close()
	if snap["version"] != config.AppVersion {
		t.Fatalf("unexpected snapshot version: %v", snap["version"])
	}
}

func TestChatStreamWithMockLLM(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","active_model":"mock-coder","data":[{"id":"mock-coder","context_length":32768}]}`))
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Ready on ARM64."}}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer llm.Close()

	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.PCBaseURL = llm.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""

	srv := New(cfg, store, "test-debug")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	reqBody, _ := json.Marshal(map[string]any{"message": "ping"})
	resp, err := http.Post(ts.URL+"/api/chat/stream", "application/json", bytes.NewReader(reqBody))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream failed: err=%v resp=%v", err, resp)
	}
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	resp.Body.Close()
	if !strings.Contains(buf.String(), "Ready on ARM64.") || !strings.Contains(buf.String(), `"type":"done"`) {
		t.Fatalf("unexpected SSE payload: %s", buf.String())
	}
}

func TestChatStreamInteractivePromptAndRespond(t *testing.T) {
	var step atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","active_model":"mock-coder","data":[{"id":"mock-coder","context_length":32768}]}`))
		case "/v1/chat/completions":
			n := step.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"ask_user\",\"arguments\":\"{\\\"question\\\":\\\"Accept licenses?\\\",\\\"options\\\":[\\\"Yes (y)\\\",\\\"No (n)\\\"]}\"}}]},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Accepted by user.\"},\"finish_reason\":null}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer llm.Close()

	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.PCBaseURL = llm.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""

	srv := New(cfg, store, "test-debug")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	reqBody, _ := json.Marshal(map[string]any{"message": "install sdk"})
	resp, err := http.Post(ts.URL+"/api/chat/stream", "application/json", bytes.NewReader(reqBody))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream failed: err=%v resp=%v", err, resp)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	var sawPrompt, sawDone, sawAccepted bool
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev struct {
			Type     string   `json:"type"`
			PromptID string   `json:"prompt_id"`
			Options  []string `json:"options"`
			Text     string   `json:"text"`
			Output   string   `json:"output"`
		}
		if json.Unmarshal([]byte(line[6:]), &ev) != nil {
			continue
		}
		if ev.Type == "user_prompt" {
			sawPrompt = true
			rb, _ := json.Marshal(map[string]any{"prompt_id": ev.PromptID, "value": "Yes (y)"})
			rResp, rErr := http.Post(ts.URL+"/api/prompt/respond", "application/json", bytes.NewReader(rb))
			if rErr != nil || rResp.StatusCode != 200 {
				t.Fatalf("prompt respond failed: err=%v resp=%v", rErr, rResp)
			}
			rResp.Body.Close()
		}
		if ev.Type == "tool_end" && strings.Contains(ev.Output, "User answered: Yes (y)") {
			sawAccepted = true
		}
		if ev.Type == "done" {
			sawDone = true
		}
	}
	if !sawPrompt || !sawAccepted || !sawDone {
		t.Fatalf("expected full prompt flow, got sawPrompt=%v sawAccepted=%v sawDone=%v", sawPrompt, sawAccepted, sawDone)
	}
}

func TestSubagentAndPlanStepsSSE(t *testing.T) {
	var callNum atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","active_model":"mock-coder","data":[{"id":"mock-coder","context_length":131072}]}`))
		case "/v1/chat/completions":
			n := callNum.Add(1)
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			stream, _ := reqBody["stream"].(bool)
			if !stream {
				// Subagent non-stream call
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Subagent found main.go."}}]}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			switch n {
			case 1:
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"p1\",\"type\":\"function\",\"function\":{\"name\":\"plan_steps\",\"arguments\":\"{\\\"steps\\\":[{\\\"title\\\":\\\"Scan\\\",\\\"status\\\":\\\"in_progress\\\"},{\\\"title\\\":\\\"Done\\\",\\\"status\\\":\\\"pending\\\"}]}\"}}]},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
			case 2:
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"d1\",\"type\":\"function\",\"function\":{\"name\":\"delegate_task\",\"arguments\":\"{\\\"role\\\":\\\"Repo Scanner\\\",\\\"prompt\\\":\\\"Check files\\\"}\"}}]},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
			default:
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Complete via subagent.\"},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer llm.Close()

	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.PCBaseURL = llm.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""

	srv := New(cfg, store, "test-debug")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	reqBody, _ := json.Marshal(map[string]any{"message": "scan repo"})
	resp, err := http.Post(ts.URL+"/api/chat/stream", "application/json", bytes.NewReader(reqBody))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream failed: err=%v resp=%v", err, resp)
	}
	defer resp.Body.Close()

	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	body := buf.String()
	if !strings.Contains(body, `"type":"plan_steps"`) || !strings.Contains(body, "Subagent found main.go.") || !strings.Contains(body, `"type":"done"`) {
		t.Fatalf("unexpected subagent/plan SSE output:\n%s", body)
	}
}

func TestWebOverrideDirectoryServing(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	overrideDir := filepath.Join(dir, "web_override")
	if err := os.MkdirAll(overrideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const marker = "<html><body>LIVE_WEB_OVERRIDE_ACTIVE</body></html>"
	if err := os.WriteFile(filepath.Join(overrideDir, "index.html"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.DataDir = dir
	cfg.PCBaseURL = ""
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""

	srv := New(cfg, store, "test-debug")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET / failed: err=%v resp=%v", err, resp)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	if !strings.Contains(buf.String(), marker) {
		t.Fatalf("expected web_override index.html served, got:\n%s", buf.String())
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control no-store header, got %q", cc)
	}
}
