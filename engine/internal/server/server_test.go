package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
