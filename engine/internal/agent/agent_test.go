package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestWatchdogAndSupervisorCorrection(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var mainStep atomic.Int32
	var sawSupPrompt atomic.Bool
	var sawSupInjection atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","active_model":"test-model","data":[{"id":"test-model","context_length":16384}]}`))
		case "/v1/chat/completions":
			var req struct {
				Messages []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			isSupCall := false
			for _, m := range req.Messages {
				if s, ok := m["content"].(string); ok {
					if strings.Contains(s, "strict Supervisor watching an Executor") {
						isSupCall = true
						sawSupPrompt.Store(true)
					}
					if strings.Contains(s, "[Supervisor Thread]") && strings.Contains(s, "Switch to bg_logs") {
						sawSupInjection.Store(true)
					}
				}
			}
			if isSupCall {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"CORRECT: Switch to bg_logs immediately instead of sleeping."}}]}`))
				return
			}
			n := mainStep.Add(1)
			switch n {
			case 1:
				// Malformed JSON + sleep call: Watchdog blocks both before execution and triggers supervisor!
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{broken_json"}},{"id":"c2","type":"function","function":{"name":"run_shell","arguments":"{\"command\":\"sleep 30\",\"why\":\"Wait 30s\"}"}}]}}]}`))
			default:
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Corrected cleanly."}}]}`))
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
	cfg.SupervisorEnabled = true

	sess := &memory.Session{ID: "s_sup", Workspace: dir}
	var events []Event
	err = RunTurn(context.Background(), cfg, store, sess, "Check build", nil, "", map[string]bool{}, func(ev Event) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawSupPrompt.Load() {
		t.Fatal("expected supervisor monitor LLM call after watchdog trigger")
	}
	if !sawSupInjection.Load() {
		t.Fatal("expected [Supervisor Thread] correction to be injected into subsequent main turn")
	}
	sawBlockedSleep := false
	sawBlockedJSON := false
	sawSupEvent := false
	for _, ev := range events {
		if ev.Type == "tool_end" && strings.Contains(ev.Output, "Blocked by Watchdog") {
			sawBlockedSleep = true
		}
		if ev.Type == "tool_end" && strings.Contains(ev.Output, "malformed JSON arguments") {
			sawBlockedJSON = true
		}
		if ev.Type == "supervisor" && strings.Contains(ev.Text, "Switch to bg_logs") {
			sawSupEvent = true
		}
	}
	if !sawBlockedSleep || !sawBlockedJSON || !sawSupEvent {
		t.Fatalf("missing expected events: sleep=%v json=%v supEvent=%v", sawBlockedSleep, sawBlockedJSON, sawSupEvent)
	}
}

func TestParallelDelegateTasksExecuteConcurrently(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var mainCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","active_model":"test-model","data":[{"id":"test-model","context_length":16384}]}`))
		case "/v1/chat/completions":
			var req struct {
				Messages []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			isSub := false
			for _, m := range req.Messages {
				if s, ok := m["content"].(string); ok && strings.Contains(s, "isolated BionicForge subagent") {
					isSub = true
				}
			}
			if isSub {
				time.Sleep(150 * time.Millisecond)
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Subagent OK"}}]}`))
				return
			}
			if mainCount.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"d1","type":"function","function":{"name":"delegate_task","arguments":"{\"role\":\"Auditor 1\",\"prompt\":\"Inspect alpha\"}"}},{"id":"d2","type":"function","function":{"name":"delegate_task","arguments":"{\"role\":\"Auditor 2\",\"prompt\":\"Inspect beta\"}"}}]}}]}`))
			} else {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Both subagents done."}}]}`))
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
	cfg.SupervisorEnabled = false

	sess := &memory.Session{ID: "s_par", Workspace: dir}
	start := time.Now()
	var subOutputs int
	err = RunTurn(context.Background(), cfg, store, sess, "Audit both modules", nil, "", map[string]bool{}, func(ev Event) {
		if ev.Type == "tool_end" && strings.Contains(ev.Output, "Subagent OK") {
			subOutputs++
		}
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if subOutputs != 2 {
		t.Fatalf("expected 2 subagent outputs, got %d", subOutputs)
	}
	if elapsed >= 270*time.Millisecond {
		t.Fatalf("expected parallel delegate_task (<270ms for two 150ms calls), took %v", elapsed)
	}
}

func TestInterruptedTurnSavesUserAndPartialContent(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","active_model":"test-model","data":[{"id":"test-model","context_length":16384}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"Проверяю контекст...\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Начинаю длинный ответ, \"}}]}\n\n"))
			flusher.Flush()
			// Wait until client aborts/cancels context
			<-r.Context().Done()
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

	sess := &memory.Session{ID: "s_abort", Workspace: dir}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var seenPartial atomic.Bool
	err = RunTurn(ctx, cfg, store, sess, "Сохрани историю при остановке", nil, "", map[string]bool{}, func(ev Event) {
		if ev.Type == "content" && strings.Contains(ev.Text, "Начинаю длинный ответ") {
			seenPartial.Store(true)
			cancel()
		}
	})
	if err == nil {
		t.Fatal("expected context canceled error")
	}
	if !seenPartial.Load() {
		t.Fatal("expected partial content delta before cancel")
	}

	reloaded, loadErr := store.LoadSession("s_abort")
	if loadErr != nil {
		t.Fatalf("expected interrupted session to exist on disk: %v", loadErr)
	}
	if len(reloaded.Messages) != 2 {
		t.Fatalf("expected user + partial assistant saved on disk, got %d messages: %+v", len(reloaded.Messages), reloaded.Messages)
	}
	if reloaded.Messages[0].Role != "user" || !strings.Contains(reloaded.Messages[0].Content.(string), "Сохрани историю") {
		t.Fatalf("unexpected user message saved: %+v", reloaded.Messages[0])
	}
	asst := reloaded.Messages[1]
	txt, _ := asst.Content.(string)
	if asst.Role != "assistant" || !strings.Contains(txt, "Начинаю длинный ответ") || !strings.Contains(txt, "Остановлено пользователем") {
		t.Fatalf("unexpected partial assistant message saved: %+v", asst)
	}
	if !strings.Contains(asst.ReasoningContent, "Проверяю контекст") {
		t.Fatalf("expected partial reasoning saved, got %q", asst.ReasoningContent)
	}
}

func TestSupervisorTriggersOnInterleavedBuildErrors(t *testing.T) {
	trace := []stepTraceItem{
		{Step: 1, Tool: "pc_ssh", Why: "Build APK", Out: "exit=1\nTo honour JVM settings...\n* What went wrong:\nExecution failed for task ':app:checkDebug'\n> Caused by: Missing android-35\nBUILD FAILED", Err: true},
		{Step: 2, Tool: "read_file", Why: "Inspect build.gradle", Out: "compileSdk = 35", Err: false},
		{Step: 3, Tool: "pc_ssh", Why: "Retry Build APK", Out: "exit=1\nBUILD FAILED", Err: true},
	}
	if got := countRecentErrors(trace, 6); got != 2 {
		t.Fatalf("expected 2 recent errors across interleaved read, got %d", got)
	}
	summary := summarizeToolOutForSupervisor(trace[0].Out)
	if !strings.Contains(summary, "What went wrong:") || !strings.Contains(summary, "Missing android-35") {
		t.Fatalf("expected key Gradle cause extracted, got %q", summary)
	}
}

func TestBuildSystemPromptIncludesHotPromptAndNoShizukuDiag(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	hotDir := filepath.Join(ws, ".bionicforge")
	if err := os.MkdirAll(hotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hotDir, "prompt.md"), []byte("HOT_WORKSPACE_RULE_ALPHA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "prompt_extra.md"), []byte("HOT_DATADIR_RULE_BETA"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(dataDir)
	cfg.WorkspaceDir = ws
	cfg.DataDir = dataDir
	cfg.ExtraSystemPrompt = "UI_SETTINGS_RULE_GAMMA"

	prompt := BuildSystemPrompt(cfg, nil, "hello", "")
	for _, want := range []string{
		"http://127.0.0.1:8790 WITHOUT needing Shizuku",
		"HOT_WORKSPACE_RULE_ALPHA",
		"HOT_DATADIR_RULE_BETA",
		"UI_SETTINGS_RULE_GAMMA",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("expected %q in system prompt, got:\n%s", want, prompt)
		}
	}
}

func TestBuildSystemPromptStablePrefixAcrossQueries(t *testing.T) {
	dir := t.TempDir()
	st, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddKnowledge("lesson", "Build Rule", "Always run go test -mod=vendor ./...", "proj"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.DataDir = dir

	p1 := BuildSystemPrompt(cfg, st, "run go test on engine", "")
	p2 := BuildSystemPrompt(cfg, st, "completely different question about APK", "")
	if p1 != p2 {
		t.Fatalf("expected byte-for-byte identical system prompt across queries;\np1 len=%d p2 len=%d", len(p1), len(p2))
	}
	if strings.Contains(p1, "Always run go test") {
		t.Fatalf("dynamic knowledge must not be injected into msgs[0] system prompt")
	}
	memBlock := BuildMemoryContextBlock(st, "run go test", 2000)
	if !strings.Contains(memBlock, "Контекст из памяти:") || !strings.Contains(memBlock, "Always run go test") {
		t.Fatalf("expected memory context block for current user message, got %q", memBlock)
	}
}

func TestSelectReasoningEffortMapping(t *testing.T) {
	cfg := config.Default(t.TempDir())
	if got := SelectReasoningEffort(cfg, 1, "", 0, false); got != "high" {
		t.Fatalf("step 1 should be high, got %q", got)
	}
	for _, routine := range []string{"read_file", "grep_search", "find_files", "edit_file", "write_file", "run_shell", "pc_ssh"} {
		if got := SelectReasoningEffort(cfg, 2, routine, 0, false); got != "off" {
			t.Fatalf("routine %s should be off, got %q", routine, got)
		}
		// Single file-not-found error must NOT escalate to high
		if got := SelectReasoningEffort(cfg, 2, routine, 1, false); got != "off" {
			t.Fatalf("single error on %s should stay off, got %q", routine, got)
		}
	}
	if got := SelectReasoningEffort(cfg, 3, "read_file", 2, false); got != "high" {
		t.Fatalf("repeated identical error >=2 should escalate to high, got %q", got)
	}
	if got := SelectReasoningEffort(cfg, 3, "read_file", 0, true); got != "high" {
		t.Fatalf("watchdog trigger should escalate to high, got %q", got)
	}
	if got := SelectReasoningEffort(cfg, 3, "plan_steps", 0, false); got != "high" {
		t.Fatalf("plan_steps should be high, got %q", got)
	}
	if got := SelectReasoningEffort(cfg, 3, "web_search", 0, false); got != "low" {
		t.Fatalf("other tools should be low, got %q", got)
	}
	cfg.ReasoningEffortMode = "low"
	if got := SelectReasoningEffort(cfg, 1, "plan_steps", 3, true); got != "low" {
		t.Fatalf("explicit override low should win, got %q", got)
	}
}

func TestDelegateTaskConcurrencyLimit(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var turn atomic.Int32
	var inFlight, maxInFlight atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"mock-coder","context_length":32768}]}`))
		case "/v1/chat/completions":
			var req struct {
				Messages []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			isSubagent := len(req.Messages) > 0 && strings.Contains(fmt.Sprint(req.Messages[0]["content"]), "focused subagent")
			if isSubagent {
				cur := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(60 * time.Millisecond)
				inFlight.Add(-1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"Subagent OK."}}]}`))
				return
			}
			n := turn.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"d1","type":"function","function":{"name":"delegate_task","arguments":"{\"role\":\"R1\",\"prompt\":\"P1\"}"}},{"id":"d2","type":"function","function":{"name":"delegate_task","arguments":"{\"role\":\"R2\",\"prompt\":\"P2\"}"}},{"id":"d3","type":"function","function":{"name":"delegate_task","arguments":"{\"role\":\"R3\",\"prompt\":\"P3\"}"}},{"id":"d4","type":"function","function":{"name":"delegate_task","arguments":"{\"role\":\"R4\",\"prompt\":\"P4\"}"}}]}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"All 4 delegated."}}]}`))
		}
	}))
	defer srv.Close()

	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.PCBaseURL = srv.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""
	cfg.MaxConcurrentSubagents = 2
	cfg.SupervisorEnabled = false

	sess := &memory.Session{ID: "ses_cap"}
	if err := RunTurn(context.Background(), cfg, store, sess, "run 4 subagents", nil, "", nil, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if got := maxInFlight.Load(); got > 2 {
		t.Fatalf("expected max 2 concurrent delegate_task executions, got %d", got)
	}
}

func TestSupervisorAnomalyOnlyAndSingleSlotServer(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	// Single-slot serialized OpenAI stub (matches PolyStrata's 1-request-at-a-time queue)
	var slotMu sync.Mutex
	var stepCount, supCalls atomic.Int32
	var seenEfforts []string
	var effMu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"mock-coder","context_length":32768}]}`))
		case "/v1/chat/completions":
			slotMu.Lock()
			defer slotMu.Unlock()
			var req struct {
				ReasoningEffort string           `json:"reasoning_effort"`
				Messages        []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.Messages) > 0 && strings.Contains(fmt.Sprint(req.Messages[0]["content"]), "strict Supervisor") {
				supCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"OK"}}]}`))
				return
			}
			effMu.Lock()
			seenEfforts = append(seenEfforts, req.ReasoningEffort)
			effMu.Unlock()
			n := stepCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n <= 6 {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c` + fmt.Sprint(n) + `","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"go.mod\"}"}}]}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"Done 6 healthy steps."}}]}`))
		}
	}))
	defer srv.Close()

	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example\n"), 0o644)
	cfg := config.Default(dir)
	cfg.WorkspaceDir = dir
	cfg.DataDir = dir
	cfg.PCBaseURL = srv.URL + "/v1"
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""
	cfg.SupervisorEnabled = true
	cfg.SupervisorPeriodic = false

	sess := &memory.Session{ID: "ses_slot"}
	if err := RunTurn(context.Background(), cfg, store, sess, "check 6 times", nil, "", nil, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if supCalls.Load() != 0 {
		t.Fatalf("expected 0 periodic supervisor calls on healthy run when SupervisorPeriodic=false, got %d", supCalls.Load())
	}
	if len(seenEfforts) < 3 || seenEfforts[0] != "high" || seenEfforts[1] != "off" {
		t.Fatalf("expected step 1 effort=high then step 2 effort=off, got %v", seenEfforts)
	}
}

func TestStreamWithResilienceVPNRetryAndOpenRouterFailover(t *testing.T) {
	origDelays := vpnRetryDelays
	vpnRetryDelays = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	defer func() { vpnRetryDelays = origDelays }()

	var m1Attempts atomic.Int32
	var seenModels []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		seenModels = append(seenModels, req.Model)
		mu.Unlock()
		if req.Model == "top/model:free" {
			n := m1Attempts.Add(1)
			if n == 1 {
				// First simulate VPN/geo security policy error -> should retry SAME model after delay
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":"Access denied by security policy."}`))
				return
			}
			// Second attempt hits OpenRouter 429 rate-limit -> should fail over to next intelligent model
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"error":"rate-limited upstream"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"Failover OK"}}]}`))
	}))
	defer srv.Close()

	cfg := config.Default(t.TempDir())
	cfg.CloudAutoBestFree = true
	rep := router.ProbeReport{
		CloudConfigured: true,
		Models: []router.ModelInfo{
			{FullID: "cloud/top/model:free", ModelID: "top/model:free", Backend: "cloud", Free: true, IntelligenceScore: 90},
			{FullID: "cloud/second/model:free", ModelID: "second/model:free", Backend: "cloud", Free: true, IntelligenceScore: 75},
		},
	}
	tgt := router.Target{Backend: "cloud", BaseURL: srv.URL, APIKey: "sk", ModelID: "top/model:free", MaxOutput: 1024}
	res, used, err := streamWithResilience(context.Background(), cfg, rep, tgt, router.ChatRequest{
		Messages: []memory.Message{{Role: "user", Content: "hi"}},
	}, 1, func(Event) {}, nil)
	if err != nil || res.Content != "Failover OK" || used.ModelID != "second/model:free" {
		t.Fatalf("expected retry same model on VPN then failover to second/model:free, got res=%+v used=%+v err=%v", res, used, err)
	}
	if len(seenModels) != 3 || seenModels[0] != "top/model:free" || seenModels[1] != "top/model:free" || seenModels[2] != "second/model:free" {
		t.Fatalf("unexpected model call sequence: %v", seenModels)
	}
}
