package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
)

func TestRepetitionBreakerAndSanitizer(t *testing.T) {
	if detectRepetitionLoop("normal short output") {
		t.Fatal("false positive on short string")
	}
	loop := `8933bad161af` + strings.Repeat("b0", 50)
	if !detectRepetitionLoop(loop) {
		t.Fatal("expected repetition loop detection on b0 repeat")
	}
	clean := sanitizeModelText("Answer text<|message_model|>pc_ssh<|content_invoke_tool_json|>{\"name\":\"pc_ssh\"}")
	if clean != "Answer text" {
		t.Fatalf("unexpected sanitized output: %q", clean)
	}

	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"pc_ssh\",\"arguments\":\"" + strings.Repeat("b0", 60) + "\"}}]},\"finish_reason\":null}]}\n\n"
	res, err := decodeSSEStream(strings.NewReader(sse), nil, nil)
	if err != nil {
		t.Fatalf("decodeSSEStream err: %v", err)
	}
	if !res.RepetitionAborted {
		t.Fatalf("expected RepetitionAborted=true, got %+v", res)
	}
}

func TestProbeAndResolveColabAndOpenRouter(t *testing.T) {
	var sawNgrokHeader bool
	colabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("ngrok-skip-browser-warning") == "true" {
			sawNgrokHeader = true
		}
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"Qwen/Qwen2.5-Coder-7B-Instruct-AWQ","context_length":32768}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"Colab OK"}}]}`))
		}
	}))
	defer colabSrv.Close()

	var sawReferer, sawTitle bool
	orSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("HTTP-Referer"), "bionicforge") {
			sawReferer = true
		}
		if r.Header.Get("X-Title") == "BionicForge" {
			sawTitle = true
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"OpenRouter OK"}}]}`))
	}))
	defer orSrv.Close()

	cfg := config.Default(t.TempDir())
	cfg.PCBaseURL = ""
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""
	cfg.ColabBaseURL = colabSrv.URL + "/v1"
	cfg.CloudBaseURL = orSrv.URL + "/v1/openrouter.ai-sim"
	cfg.CloudKey = "sk-or-test"
	cfg.CloudModel = "qwen/qwen3-coder:free, deepseek/deepseek-chat"

	rep := ProbeAll(cfg, "")
	if !rep.ColabOnline || !sawNgrokHeader {
		t.Fatalf("expected ColabOnline=true with ngrok-skip-browser-warning header, got %+v", rep)
	}
	var gotColab, gotOR1, gotOR2 bool
	for _, m := range rep.Models {
		switch m.FullID {
		case "colab/Qwen/Qwen2.5-Coder-7B-Instruct-AWQ":
			gotColab = true
		case "cloud/qwen/qwen3-coder:free":
			gotOR1 = true
		case "cloud/deepseek/deepseek-chat":
			gotOR2 = true
		}
	}
	if !gotColab || !gotOR1 || !gotOR2 {
		t.Fatalf("missing expected colab/openrouter models in %+v", rep.Models)
	}

	tgtColab, err := ResolveTarget(cfg, rep, "auto", false)
	if err != nil || tgtColab.Backend != "colab" {
		t.Fatalf("expected auto route to colab when PC offline, got %+v err=%v", tgtColab, err)
	}
	res1, err := StreamChat(context.Background(), tgtColab, ChatRequest{
		Messages: []memory.Message{{Role: "user", Content: "hi"}},
	}, nil)
	if err != nil || res1.Content != "Colab OK" {
		t.Fatalf("colab StreamChat failed: res=%+v err=%v", res1, err)
	}

	// Verify OpenRouter headers when BaseURL contains openrouter.ai
	tgtOR := Target{Backend: "cloud", BaseURL: orSrv.URL + "/openrouter.ai", APIKey: "sk-or", ModelID: "qwen/qwen3-coder:free", MaxOutput: 1024}
	res2, err := StreamChat(context.Background(), tgtOR, ChatRequest{
		Messages: []memory.Message{{Role: "user", Content: "hi"}},
	}, nil)
	if err != nil || res2.Content != "OpenRouter OK" || !sawReferer || !sawTitle {
		t.Fatalf("openrouter StreamChat failed: res=%+v err=%v ref=%v title=%v", res2, err, sawReferer, sawTitle)
	}
}

func TestFetchCloudModelsAutoDiscoveryWhenCloudModelEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"anthropic/claude-sonnet-4","context_length":200000,"architecture":{"input_modalities":["text","image"]}},
			{"id":"qwen/qwen3-coder:free","context_length":131072,"architecture":{"input_modalities":["text"]}}
		]}`))
	}))
	defer srv.Close()

	cfg := config.Default(t.TempDir())
	cfg.PCBaseURL = ""
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""
	cfg.CloudBaseURL = srv.URL + "/api/v1"
	cfg.CloudKey = "sk-or-test"
	cfg.CloudModel = ""

	rep := ProbeAll(cfg, "")
	if len(rep.Models) != 2 || rep.Models[0].ModelID != "qwen/qwen3-coder:free" {
		t.Fatalf("expected :free model sorted first when CloudModel empty, got %+v", rep.Models)
	}
}

func TestStreamChatCloudNormalizesOffToNoneAndStripsUnsupportedEffort(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		eff, _ := req["reasoning_effort"].(string)
		seen = append(seen, eff)
		if eff == "none" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"reasoning_effort unsupported"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"OK"}}]}`))
	}))
	defer srv.Close()

	res, err := StreamChat(context.Background(), Target{Backend: "cloud", BaseURL: srv.URL, ModelID: "test/m"}, ChatRequest{
		Messages:        []memory.Message{{Role: "user", Content: "hi"}},
		ReasoningEffort: "off",
	}, nil)
	if err != nil || res.Content != "OK" {
		t.Fatalf("expected retry without reasoning_effort to succeed, got res=%+v err=%v", res, err)
	}
	if len(seen) != 2 || seen[0] != "none" || seen[1] != "" {
		t.Fatalf("expected [none, \"\"], got %v", seen)
	}
}

func TestOpenRouterIntelligenceRankingAndErrorClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"id":"liquid/lfm-3-1.7b:free","context_length":262144,"supported_parameters":["tools"],"benchmarks":{"artificial_analysis":{}}},
			{"id":"z-ai/glm-5.3:free","context_length":1048576,"supported_parameters":["tools"],"benchmarks":{"artificial_analysis":{"coding_agent_index":40}}},
			{"id":"nvidia/nemotron-3-ultra-550b-a55b:free","context_length":1000000,"supported_parameters":["tools"],"benchmarks":{"artificial_analysis":{"finance_and_accounting_index":25}}},
			{"id":"anthropic/claude-opus-4","context_length":200000,"supported_parameters":["tools"],"benchmarks":{"artificial_analysis":{"intelligence_index":80}}}
		]}`))
	}))
	defer srv.Close()

	cfg := config.Default(t.TempDir())
	cfg.PCBaseURL = ""
	cfg.PhoneBaseURL = ""
	cfg.TubePilotURL = ""
	cfg.TitaniumURL = ""
	cfg.CloudBaseURL = srv.URL + "/v1"
	cfg.CloudKey = "sk-or-test"
	cfg.CloudModel = ""
	cfg.CloudAutoBestFree = true

	rep := ProbeAll(cfg, "")
	if len(rep.Models) < 3 {
		t.Fatalf("expected >=3 models, got %+v", rep.Models)
	}
	if rep.Models[0].ModelID != "z-ai/glm-5.3:free" && rep.Models[0].ModelID != "nvidia/nemotron-3-ultra-550b-a55b:free" {
		t.Fatalf("expected top free model ranked before 1.7B, got %+v", rep.Models)
	}
	if rep.Models[2].ModelID != "liquid/lfm-3-1.7b:free" {
		t.Fatalf("expected 1.7b ranked below glm-5.3 and 550b, got %+v", rep.Models)
	}
	tgt, err := ResolveTarget(cfg, rep, "auto", false)
	if err != nil || !strings.HasSuffix(tgt.ModelID, ":free") {
		t.Fatalf("expected auto to pick top free model, got %+v err=%v", tgt, err)
	}

	vpn, acc := ClassifyStreamError(fmt.Errorf(`HTTP 403 from m: {"error":"Access denied by security policy."}`))
	if !vpn || acc {
		t.Fatalf("security policy 403 must classify as VPN/geo block, got vpn=%v acc=%v", vpn, acc)
	}
	vpn2, acc2 := ClassifyStreamError(fmt.Errorf(`HTTP 429 from m: rate-limited upstream`))
	if vpn2 || !acc2 {
		t.Fatalf("429 must classify as OpenRouter access failover, got vpn=%v acc=%v", vpn2, acc2)
	}
}
