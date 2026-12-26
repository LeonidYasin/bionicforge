package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
	"bionicforge/internal/router"
)

func TestLoopGuardBreaksIdenticalToolCalls(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var turnCount atomic.Int32
	var sawGuard atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","active_model":"test-model","data":[{"id":"test-model","context_length":16384}]}`))
		case "/v1/chat/completions":
			var req struct {
				Messages []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			for _, m := range req.Messages {
				if s, ok := m["content"].(string); ok && strings.Contains(s, "[Loop Guard]") {
					sawGuard.Store(true)
				}
			}
			n := turnCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n <= 3 {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"c` + string(rune('0'+n)) + `","type":"function","function":{"name":"list_dir","arguments":"{\"path\":\".\"}"}}]}}]}`))
			} else {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Done safely."}}]}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.PCBaseURL = srv.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""
	cfg.ActiveModel = "pc/test-model"
	cfg.MaxAgentSteps = 8

	sess := &memory.Session{ID: "s_loop", Workspace: dir}
	var events []Event
	err = RunTurn(context.Background(), cfg, store, sess, "Inspect workspace", nil, "", map[string]bool{}, func(ev Event) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawGuard.Load() {
		t.Fatal("expected Loop Guard message to be injected after consecutive identical tool calls")
	}
	last := events[len(events)-1]
	if last.Type != "done" {
		t.Fatalf("expected final event done, got %+v", last)
	}
}

func TestAutoCompactionTriggersAtThreshold(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	sess := &memory.Session{ID: "s_compact", Workspace: dir}
	big := strings.Repeat("token word sample line ", 350)
	for i := 0; i < 8; i++ {
		sess.Messages = append(sess.Messages,
			memory.Message{Role: "user", Content: big},
			memory.Message{Role: "assistant", Content: big, ReasoningContent: big},
		)
	}
	before := EstimateSessionTokens(sess)
	if before < 7000 {
		t.Fatalf("expected large initial tokens, got %d", before)
	}
	cfg := config.Default(dir)
	compacted, after, err := CompactSession(context.Background(), cfg, store, routerTargetForTest(), sess, false)
	if err != nil {
		t.Fatal(err)
	}
	if !compacted {
		t.Fatalf("expected compaction to trigger (before=%d)", before)
	}
	if after >= before || sess.Summary == "" {
		t.Fatalf("expected compacted tokens < before (%d < %d) and non-empty summary", after, before)
	}
}

func routerTargetForTest() router.Target {
	return router.Target{ModelID: "test", ContextWindow: 8192}
}

func TestResolveTargetUpgradesToVisionWhenImagesPresent(t *testing.T) {
	cfg := config.Default(t.TempDir())
	rep := router.ProbeReport{
		PCOnline:      true,
		PCActiveModel: "inkling-2-mini-iq3_s",
		Models: []router.ModelInfo{
			{FullID: "pc/Qwen3-14B", ModelID: "Qwen3-14B", Backend: "pc", ContextWindow: 65536, Vision: false, Online: true},
			{FullID: "pc/inkling-2-mini-iq3_s", ModelID: "inkling-2-mini-iq3_s", Backend: "pc", ContextWindow: 131072, Vision: true, Online: true, Active: true},
		},
	}
	tgt, err := router.ResolveTarget(cfg, rep, "pc/Qwen3-14B", true)
	if err != nil {
		t.Fatal(err)
	}
	if !tgt.Vision || tgt.ModelID != "inkling-2-mini-iq3_s" {
		t.Fatalf("expected auto-upgrade to active PC Vision model, got %+v", tgt)
	}
}

func TestDynamicStepBudgetExtendsOnProgress(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var turnCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","active_model":"test-model","data":[{"id":"test-model","context_length":16384}]}`))
		case "/v1/chat/completions":
			n := int(turnCount.Add(1))
			if n <= 6 {
				// Distinct non-looping calls exceeding MaxAgentSteps=4
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"c` + string(rune('a'+n)) + `","type":"function","function":{"name":"list_dir","arguments":"{\"path\":\".\",\"max_depth\":` + string(rune('1'+(n%3))) + `}"}}]}}]}`))
			} else {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Completed after dynamic extension."}}]}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.PCBaseURL = srv.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""
	cfg.MaxAgentSteps = 4 // Should auto-extend cleanly past 4 when loop-free

	sess := &memory.Session{ID: "s_dyn", Workspace: dir}
	var content strings.Builder
	err = RunTurn(context.Background(), cfg, store, sess, "Inspect workspace", nil, "", map[string]bool{}, func(ev Event) {
		if ev.Type == "content" {
			content.WriteString(ev.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content.String(), "Completed after dynamic extension") {
		t.Fatalf("expected turn to extend past MaxAgentSteps=4, got %q", content.String())
	}
}
