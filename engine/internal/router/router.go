package router

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
)

type ModelInfo struct {
	FullID            string  `json:"full_id"`
	ModelID           string  `json:"model_id"`
	Backend           string  `json:"backend"` // pc | phone | cloud | colab
	Name              string  `json:"name"`
	ContextWindow     int     `json:"context_window"`
	Vision            bool    `json:"vision"`
	Online            bool    `json:"online"`
	Active            bool    `json:"active,omitempty"`
	Free              bool    `json:"free,omitempty"`
	IntelligenceScore float64 `json:"intelligence_score,omitempty"`
}

type ProbeReport struct {
	PCOnline        bool            `json:"pc_online"`
	PCActiveModel   string          `json:"pc_active_model,omitempty"`
	ColabOnline     bool            `json:"colab_online"`
	PhoneOnline     bool            `json:"phone_online"`
	EmbedOnline     bool            `json:"embed_online"`
	CloudConfigured bool            `json:"cloud_configured"`
	TubePilotOK     bool            `json:"tubepilot_ok"`
	TitaniumOK      bool            `json:"titanium_ok"`
	CustomMCPOK     map[string]bool `json:"custom_mcp_ok,omitempty"`
	Models          []ModelInfo     `json:"models"`
}

type Target struct {
	Backend       string
	BaseURL       string
	APIKey        string
	ModelID       string
	ContextWindow int
	MaxOutput     int
	Vision        bool
}

type ChatRequest struct {
	Model           string           `json:"model"`
	Messages        []memory.Message `json:"messages"`
	Tools           []any            `json:"tools,omitempty"`
	MaxTokens       int              `json:"max_tokens,omitempty"`
	Temperature     *float64         `json:"temperature,omitempty"`
	PresencePenalty *float64         `json:"presence_penalty,omitempty"`
	RepeatPenalty   *float64         `json:"repeat_penalty,omitempty"`
	ReasoningEffort string           `json:"reasoning_effort,omitempty"`
	Stream          bool             `json:"stream"`
}

type Delta struct {
	Content   string
	Reasoning string
}

type StreamResult struct {
	Content           string
	ReasoningContent  string
	ToolCalls         []memory.ToolCall
	PromptTokens      int
	CompletionTokens  int
	FinishReason      string
	RepetitionAborted bool
}

func checkJSONGet(url string, timeout time.Duration) (int, []byte, error) {
	return checkTunnelJSONGet(url, "", timeout)
}

func checkTunnelJSONGet(url, apiKey string, timeout time.Duration) (int, []byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("ngrok-skip-browser-warning", "true")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	c := &http.Client{Timeout: timeout}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	return resp.StatusCode, b, nil
}

func checkMCPAlive(url string, token string) bool {
	if strings.TrimSpace(url) == "" {
		return false
	}
	payload := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	req, err := http.NewRequest("POST", url, bytes.NewReader(payload))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	c := &http.Client{Timeout: 1200 * time.Millisecond}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func ProbeAll(cfg config.Config, titaniumToken string) ProbeReport {
	rep := ProbeReport{
		CloudConfigured: strings.TrimSpace(cfg.CloudBaseURL) != "" && strings.TrimSpace(cfg.CloudKey) != "",
	}
	var wg sync.WaitGroup
	var mu sync.Mutex

	// 1. PC Router (:8080)
	if strings.TrimSpace(cfg.PCBaseURL) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			base := strings.TrimRight(cfg.PCBaseURL, "/")
			code, body, err := checkJSONGet(base+"/models", 1500*time.Millisecond)
			if err != nil || code != 200 {
				return
			}
			var parsed struct {
				ActiveModel string `json:"active_model"`
				Data        []struct {
					ID           string `json:"id"`
					ContextLen   int    `json:"context_length"`
					MaxModelLen  int    `json:"max_model_len"`
					Active       bool   `json:"active"`
					Architecture struct {
						InputModalities []string `json:"input_modalities"`
					} `json:"architecture"`
					Meta struct {
						NCtx        int    `json:"n_ctx"`
						Description string `json:"description"`
					} `json:"meta"`
				} `json:"data"`
			}
			if json.Unmarshal(body, &parsed) != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			rep.PCOnline = true
			rep.PCActiveModel = parsed.ActiveModel
			for _, m := range parsed.Data {
				ctx := m.ContextLen
				if ctx == 0 {
					ctx = m.MaxModelLen
				}
				if ctx == 0 {
					ctx = m.Meta.NCtx
				}
				if ctx == 0 {
					ctx = 32768
				}
				vis := false
				for _, mod := range m.Architecture.InputModalities {
					if mod == "image" {
						vis = true
					}
				}
				name := m.Meta.Description
				if name == "" {
					name = m.ID
				}
				rep.Models = append(rep.Models, ModelInfo{
					FullID:        "pc/" + m.ID,
					ModelID:       m.ID,
					Backend:       "pc",
					Name:          name,
					ContextWindow: ctx,
					Vision:        vis,
					Online:        true,
					Active:        m.Active || m.ID == parsed.ActiveModel,
				})
			}
		}()
	}

	// 1b. Google Colab Tunneled Endpoint (trycloudflare / ngrok / vLLM / llama-server / Ollama)
	if strings.TrimSpace(cfg.ColabBaseURL) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			base := strings.TrimRight(cfg.ColabBaseURL, "/")
			code, body, err := checkTunnelJSONGet(base+"/models", cfg.ColabKey, 4*time.Second)
			if err != nil || code != 200 {
				return
			}
			var parsed struct {
				Data []struct {
					ID          string `json:"id"`
					ContextLen  int    `json:"context_length"`
					MaxModelLen int    `json:"max_model_len"`
				} `json:"data"`
			}
			_ = json.Unmarshal(body, &parsed)
			mu.Lock()
			defer mu.Unlock()
			rep.ColabOnline = true
			if len(parsed.Data) == 0 && strings.TrimSpace(cfg.ColabModel) != "" {
				rep.Models = append(rep.Models, ModelInfo{
					FullID:        "colab/" + strings.TrimSpace(cfg.ColabModel),
					ModelID:       strings.TrimSpace(cfg.ColabModel),
					Backend:       "colab",
					Name:          strings.TrimSpace(cfg.ColabModel) + " (Colab)",
					ContextWindow: 32768,
					Vision:        true,
					Online:        true,
				})
				return
			}
			for _, m := range parsed.Data {
				ctx := m.ContextLen
				if ctx == 0 {
					ctx = m.MaxModelLen
				}
				if ctx == 0 {
					ctx = 32768
				}
				rep.Models = append(rep.Models, ModelInfo{
					FullID:        "colab/" + m.ID,
					ModelID:       m.ID,
					Backend:       "colab",
					Name:          m.ID + " (Colab)",
					ContextWindow: ctx,
					Vision:        true,
					Online:        true,
				})
			}
		}()
	}

	// 2. Phone EdgeBridge AI (127.0.0.1:8080/v1)
	if strings.TrimSpace(cfg.PhoneBaseURL) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			base := strings.TrimRight(cfg.PhoneBaseURL, "/")
			// Avoid probing localhost:8080 if it happens to share exact same URL as PCBaseURL
			code, body, err := checkJSONGet(base+"/models", 1200*time.Millisecond)
			if err != nil || code != 200 {
				return
			}
			var parsed struct {
				Data []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"data"`
			}
			if json.Unmarshal(body, &parsed) != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			rep.PhoneOnline = true
			for _, m := range parsed.Data {
				nm := m.Name
				if nm == "" {
					nm = m.ID
				}
				rep.Models = append(rep.Models, ModelInfo{
					FullID:        "phone/" + m.ID,
					ModelID:       m.ID,
					Backend:       "phone",
					Name:          nm + " (Phone Offline)",
					ContextWindow: 8192,
					Vision:        strings.Contains(strings.ToLower(m.ID), "gemma-4"),
					Online:        true,
				})
			}
		}()
	}

	// 3. Embeddings slot probe
	if strings.TrimSpace(cfg.EmbedBaseURL) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			root := strings.TrimSuffix(strings.TrimRight(cfg.EmbedBaseURL, "/"), "/v1")
			code, body, err := checkJSONGet(root+"/health", 1000*time.Millisecond)
			if err == nil && code == 200 && strings.Contains(string(body), "embedding") {
				mu.Lock()
				rep.EmbedOnline = true
				mu.Unlock()
			}
		}()
	}

	// 4. TubePilot & Titanium MCP
	wg.Add(2)
	go func() {
		defer wg.Done()
		ok := checkMCPAlive(cfg.TubePilotURL, "")
		mu.Lock()
		rep.TubePilotOK = ok
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		ok := checkMCPAlive(cfg.TitaniumURL, titaniumToken)
		mu.Lock()
		rep.TitaniumOK = ok
		mu.Unlock()
	}()

	for _, cm := range cfg.CustomMCP {
		if strings.TrimSpace(cm.Name) == "" || strings.TrimSpace(cm.URL) == "" {
			continue
		}
		cmCopy := cm
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok := checkMCPAlive(cmCopy.URL, cmCopy.Token)
			mu.Lock()
			if rep.CustomMCPOK == nil {
				rep.CustomMCPOK = map[string]bool{}
			}
			rep.CustomMCPOK[cmCopy.Name] = ok
			mu.Unlock()
		}()
	}

	wg.Wait()

	if rep.CloudConfigured {
		if strings.TrimSpace(cfg.CloudModel) != "" {
			for _, part := range strings.Split(cfg.CloudModel, ",") {
				cm := strings.TrimSpace(part)
				if cm == "" {
					continue
				}
				rep.Models = append(rep.Models, ModelInfo{
					FullID:        "cloud/" + cm,
					ModelID:       cm,
					Backend:       "cloud",
					Name:          cm + " (Cloud)",
					ContextWindow: 131072,
					Vision:        true,
					Online:        true,
				})
			}
		} else if list, err := FetchCloudModels(cfg.CloudBaseURL, cfg.CloudKey); err == nil {
			limit := min(len(list), 30)
			rep.Models = append(rep.Models, list[:limit]...)
		}
	}
	return rep
}

var (
	cloudModelsCacheMu   sync.Mutex
	cloudModelsCacheURL  string
	cloudModelsCacheList []ModelInfo
	cloudModelsCacheAt   time.Time
)

// FetchCloudModels queries <baseURL>/models (OpenRouter / OpenAI-compatible) with a 5-minute TTL cache
// and stale-on-error fallback so models never flicker/disappear on slow polls.
func FetchCloudModels(baseURL, apiKey string) ([]ModelInfo, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("cloud_base_url is empty")
	}
	cloudModelsCacheMu.Lock()
	if cloudModelsCacheURL == base && len(cloudModelsCacheList) > 0 && time.Since(cloudModelsCacheAt) < 5*time.Minute {
		cp := make([]ModelInfo, len(cloudModelsCacheList))
		copy(cp, cloudModelsCacheList)
		cloudModelsCacheMu.Unlock()
		return cp, nil
	}
	stale := []ModelInfo(nil)
	if cloudModelsCacheURL == base && len(cloudModelsCacheList) > 0 {
		stale = make([]ModelInfo, len(cloudModelsCacheList))
		copy(stale, cloudModelsCacheList)
	}
	cloudModelsCacheMu.Unlock()

	req, err := http.NewRequest("GET", base+"/models", nil)
	if err != nil {
		if len(stale) > 0 {
			return stale, nil
		}
		return nil, err
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	if strings.Contains(strings.ToLower(base), "openrouter.ai") {
		req.Header.Set("HTTP-Referer", "https://github.com/LeonidYasin/bionicforge")
		req.Header.Set("X-Title", "BionicForge")
	}
	c := &http.Client{Timeout: 10 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		if len(stale) > 0 {
			return stale, nil
		}
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if len(stale) > 0 {
			return stale, nil
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		Data []struct {
			ID                  string   `json:"id"`
			Name                string   `json:"name"`
			ContextLen          int      `json:"context_length"`
			MaxModelLen         int      `json:"max_model_len"`
			SupportedParameters []string `json:"supported_parameters"`
			Architecture        struct {
				InputModalities []string `json:"input_modalities"`
			} `json:"architecture"`
			Benchmarks struct {
				ArtificialAnalysis map[string]*float64 `json:"artificial_analysis"`
			} `json:"benchmarks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	out := make([]ModelInfo, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if strings.TrimSpace(m.ID) == "" {
			continue
		}
		ctx := m.ContextLen
		if ctx == 0 {
			ctx = m.MaxModelLen
		}
		if ctx == 0 {
			ctx = 131072
		}
		vis := false
		for _, mod := range m.Architecture.InputModalities {
			if mod == "image" {
				vis = true
			}
		}
		nm := strings.TrimSpace(m.Name)
		if nm == "" {
			nm = m.ID
		}
		isFree := strings.HasSuffix(m.ID, ":free") || m.ID == "openrouter/free"
		score := computeOpenRouterIntelScore(m.ID, ctx, m.SupportedParameters, m.Benchmarks.ArtificialAnalysis)
		out = append(out, ModelInfo{
			FullID:            "cloud/" + m.ID,
			ModelID:           m.ID,
			Backend:           "cloud",
			Name:              nm + " (Cloud)",
			ContextWindow:     ctx,
			Vision:            vis,
			Online:            true,
			Free:              isFree,
			IntelligenceScore: score,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Free != out[j].Free {
			return out[i].Free
		}
		if out[i].IntelligenceScore != out[j].IntelligenceScore {
			return out[i].IntelligenceScore > out[j].IntelligenceScore
		}
		return out[i].ModelID < out[j].ModelID
	})
	cloudModelsCacheMu.Lock()
	cloudModelsCacheURL = base
	cloudModelsCacheList = make([]ModelInfo, len(out))
	copy(cloudModelsCacheList, out)
	cloudModelsCacheAt = time.Now()
	cloudModelsCacheMu.Unlock()
	return out, nil
}

var paramBillionsRe = regexp.MustCompile(`(?i)(?:^|[-_/])(\d+(?:\.\d+)?)b(?:$|[-_/:])`)

func computeOpenRouterIntelScore(id string, ctxLen int, supportedParams []string, aa map[string]*float64) float64 {
	var bench float64
	weights := map[string]float64{
		"coding_agent_index":           2.0,
		"coding_index":                 1.9,
		"agentic_index":                1.9,
		"intelligence_index":           1.8,
		"engineering_index":            1.3,
		"cyber_index":                  1.1,
		"finance_and_accounting_index": 0.9,
		"legal_index":                  0.9,
		"strategy_and_ops_index":       0.9,
		"economics_index":              0.9,
	}
	for k, w := range weights {
		if ptr := aa[k]; ptr != nil && *ptr > 0 {
			if v := (*ptr) * w; v > bench {
				bench = v
			}
		}
	}
	score := bench
	if matches := paramBillionsRe.FindAllStringSubmatch(id, -1); len(matches) > 0 {
		if b, err := strconv.ParseFloat(matches[0][1], 64); err == nil {
			paramBonus := b * 0.35
			if paramBonus > 18 {
				paramBonus = 18
			}
			score += paramBonus
		}
	}
	for _, p := range supportedParams {
		if p == "tools" {
			score += 15
			break
		}
	}
	if ctxLen > 0 {
		ctxBonus := float64(ctxLen) / 200000.0 * 4.0
		if ctxBonus > 10 {
			ctxBonus = 10
		}
		score += ctxBonus
	}
	if strings.HasPrefix(id, "~") {
		score -= 50
	}
	if id == "openrouter/free" {
		score -= 30
	}
	return float64(int(score*10)) / 10.0
}

// ClassifyStreamError distinguishes transient VPN/network transport errors (which should retry with backoff)
// from OpenRouter/provider model-access errors (429/404/402/502/503, which should fail over to the next model).
func ClassifyStreamError(err error) (vpnOrNetwork bool, openRouterAccess bool) {
	if err == nil {
		return false, false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "access denied by security policy") ||
		strings.Contains(msg, "cloudflare") ||
		strings.Contains(msg, "dial tcp") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "tls handshake") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "eof") ||
		strings.Contains(msg, "context deadline exceeded") {
		return true, false
	}
	if strings.Contains(msg, "http 429") ||
		strings.Contains(msg, "http 404") ||
		strings.Contains(msg, "http 402") ||
		strings.Contains(msg, "http 403") ||
		strings.Contains(msg, "http 502") ||
		strings.Contains(msg, "http 503") ||
		strings.Contains(msg, "http 524") {
		return false, true
	}
	return false, false
}

// FreeFallbackCandidates returns remaining :free cloud models ordered by IntelligenceScore desc,
// appending openrouter/free last if not yet excluded.
func FreeFallbackCandidates(rep ProbeReport, currentModel string, exclude map[string]bool) []ModelInfo {
	var cands []ModelInfo
	for _, m := range rep.Models {
		if m.Backend != "cloud" || m.ModelID == currentModel || exclude[m.ModelID] {
			continue
		}
		if m.Free || strings.HasSuffix(m.ModelID, ":free") {
			cands = append(cands, m)
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].ModelID == "openrouter/free" {
			return false
		}
		if cands[j].ModelID == "openrouter/free" {
			return true
		}
		if cands[i].IntelligenceScore != cands[j].IntelligenceScore {
			return cands[i].IntelligenceScore > cands[j].IntelligenceScore
		}
		return cands[i].ModelID < cands[j].ModelID
	})
	if !exclude["openrouter/free"] && currentModel != "openrouter/free" {
		hasMeta := false
		for _, c := range cands {
			if c.ModelID == "openrouter/free" {
				hasMeta = true
				break
			}
		}
		if !hasMeta {
			cands = append(cands, ModelInfo{
				FullID:        "cloud/openrouter/free",
				ModelID:       "openrouter/free",
				Backend:       "cloud",
				Name:          "Free Models Router (Cloud)",
				ContextWindow: 200000,
				Vision:        true,
				Online:        true,
				Free:          true,
			})
		}
	}
	return cands
}

func ResolveTarget(cfg config.Config, rep ProbeReport, requested string, hasImages bool) (Target, error) {
	req := strings.TrimSpace(requested)
	if req == "" {
		req = strings.TrimSpace(cfg.ActiveModel)
	}
	if req == "" {
		req = "auto"
	}

	findModel := func(fullOrID string) (ModelInfo, bool) {
		for _, m := range rep.Models {
			if m.FullID == fullOrID || m.ModelID == fullOrID {
				return m, true
			}
		}
		return ModelInfo{}, false
	}

	toTarget := func(m ModelInfo) Target {
		t := Target{
			Backend:       m.Backend,
			ModelID:       m.ModelID,
			ContextWindow: m.ContextWindow,
			MaxOutput:     4096,
			Vision:        m.Vision,
		}
		if t.ContextWindow >= 65536 {
			t.MaxOutput = 8192
		} else if t.ContextWindow <= 8192 {
			t.MaxOutput = 2048
		}
		switch m.Backend {
		case "pc":
			t.BaseURL = strings.TrimRight(cfg.PCBaseURL, "/")
			t.APIKey = cfg.PCKey
		case "colab":
			t.BaseURL = strings.TrimRight(cfg.ColabBaseURL, "/")
			t.APIKey = strings.TrimSpace(cfg.ColabKey)
			if t.APIKey == "" {
				t.APIKey = "colab"
			}
		case "phone":
			t.BaseURL = strings.TrimRight(cfg.PhoneBaseURL, "/")
			t.APIKey = cfg.PhoneKey
		case "cloud":
			t.BaseURL = strings.TrimRight(cfg.CloudBaseURL, "/")
			t.APIKey = cfg.CloudKey
		}
		return t
	}

	if req != "auto" {
		if m, ok := findModel(req); ok {
			t := toTarget(m)
			if !hasImages || t.Vision {
				return t, nil
			}
			// Auto-upgrade to a Vision-capable model when images are attached
			for _, cand := range rep.Models {
				if cand.Backend == m.Backend && cand.Vision && cand.Active {
					return toTarget(cand), nil
				}
			}
			for _, cand := range rep.Models {
				if cand.Vision && (cand.Backend == m.Backend || cand.Backend == "pc") {
					return toTarget(cand), nil
				}
			}
			return t, nil
		}
		// Allow explicit prefix even if probe was skipped/stale
		if strings.HasPrefix(req, "pc/") && cfg.PCBaseURL != "" {
			return Target{Backend: "pc", BaseURL: strings.TrimRight(cfg.PCBaseURL, "/"), APIKey: cfg.PCKey, ModelID: strings.TrimPrefix(req, "pc/"), ContextWindow: 65536, MaxOutput: 4096, Vision: true}, nil
		}
		if strings.HasPrefix(req, "colab/") && cfg.ColabBaseURL != "" {
			key := strings.TrimSpace(cfg.ColabKey)
			if key == "" {
				key = "colab"
			}
			return Target{Backend: "colab", BaseURL: strings.TrimRight(cfg.ColabBaseURL, "/"), APIKey: key, ModelID: strings.TrimPrefix(req, "colab/"), ContextWindow: 32768, MaxOutput: 4096, Vision: true}, nil
		}
		if strings.HasPrefix(req, "phone/") && cfg.PhoneBaseURL != "" {
			mid := strings.TrimPrefix(req, "phone/")
			return Target{Backend: "phone", BaseURL: strings.TrimRight(cfg.PhoneBaseURL, "/"), APIKey: cfg.PhoneKey, ModelID: mid, ContextWindow: 8192, MaxOutput: 2048, Vision: strings.Contains(strings.ToLower(mid), "gemma-4")}, nil
		}
		if strings.HasPrefix(req, "cloud/") && cfg.CloudBaseURL != "" {
			return Target{Backend: "cloud", BaseURL: strings.TrimRight(cfg.CloudBaseURL, "/"), APIKey: cfg.CloudKey, ModelID: strings.TrimPrefix(req, "cloud/"), ContextWindow: 131072, MaxOutput: 8192, Vision: true}, nil
		}
	}

	// Auto selection respecting RouteMode + image modality
	if (cfg.RouteMode == "auto" || cfg.RouteMode == "pc" || cfg.RouteMode == "") && rep.PCOnline {
		if hasImages {
			// Prefer already active PC Vision model to avoid cold model swap
			for _, m := range rep.Models {
				if m.Backend == "pc" && m.Active && m.Vision {
					return toTarget(m), nil
				}
			}
			if m, ok := findModel("pc/inkling-2-mini-iq3_s"); ok && m.Vision {
				return toTarget(m), nil
			}
			if m, ok := findModel("pc/Qwen3.5-9B"); ok && m.Vision {
				return toTarget(m), nil
			}
			for _, m := range rep.Models {
				if m.Backend == "pc" && m.Vision {
					return toTarget(m), nil
				}
			}
		}
		if m, ok := findModel("pc/inkling-2-mini-iq3_s"); ok {
			return toTarget(m), nil
		}
		for _, m := range rep.Models {
			if m.Backend == "pc" {
				return toTarget(m), nil
			}
		}
	}
	if (cfg.RouteMode == "auto" || cfg.RouteMode == "colab" || cfg.RouteMode == "") && rep.ColabOnline {
		for _, m := range rep.Models {
			if m.Backend == "colab" {
				if strings.TrimSpace(cfg.ColabModel) == "" || m.ModelID == strings.TrimSpace(cfg.ColabModel) {
					return toTarget(m), nil
				}
			}
		}
		for _, m := range rep.Models {
			if m.Backend == "colab" {
				return toTarget(m), nil
			}
		}
	}
	if (cfg.RouteMode == "auto" || cfg.RouteMode == "phone" || cfg.RouteMode == "") && rep.PhoneOnline {
		for _, m := range rep.Models {
			if m.Backend == "phone" {
				return toTarget(m), nil
			}
		}
	}
	if (cfg.RouteMode == "auto" || cfg.RouteMode == "cloud" || cfg.RouteMode == "") && rep.CloudConfigured {
		if cfg.CloudAutoBestFree {
			var bestFree *ModelInfo
			for i := range rep.Models {
				m := &rep.Models[i]
				if m.Backend == "cloud" && (m.Free || strings.HasSuffix(m.ModelID, ":free")) {
					if bestFree == nil || m.IntelligenceScore > bestFree.IntelligenceScore {
						bestFree = m
					}
				}
			}
			if bestFree != nil {
				return toTarget(*bestFree), nil
			}
		}
		for _, m := range rep.Models {
			if m.Backend == "cloud" {
				return toTarget(m), nil
			}
		}
	}
	return Target{}, fmt.Errorf("no online LLM backend (PC %s, Phone %s)", cfg.PCBaseURL, cfg.PhoneBaseURL)
}

func StreamChat(ctx context.Context, t Target, req ChatRequest, onDelta func(Delta)) (StreamResult, error) {
	req.Model = t.ModelID
	if req.MaxTokens == 0 {
		req.MaxTokens = t.MaxOutput
	}
	if t.Backend == "cloud" && req.ReasoningEffort == "off" {
		req.ReasoningEffort = "none"
	}
	if req.RepeatPenalty == nil && t.Backend != "cloud" {
		rp := 1.12
		req.RepeatPenalty = &rp
	}
	for attempt := 0; attempt < 2; attempt++ {
		rawBody, err := json.Marshal(req)
		if err != nil {
			return StreamResult{}, err
		}
		streamCtx, cancelStream := context.WithCancel(ctx)
		httpReq, err := http.NewRequestWithContext(streamCtx, "POST", t.BaseURL+"/chat/completions", bytes.NewReader(rawBody))
		if err != nil {
			cancelStream()
			return StreamResult{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if t.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+t.APIKey)
		}
		if t.Backend == "colab" {
			httpReq.Header.Set("ngrok-skip-browser-warning", "true")
		}
		if t.Backend == "cloud" && strings.Contains(strings.ToLower(t.BaseURL), "openrouter.ai") {
			httpReq.Header.Set("HTTP-Referer", "https://github.com/LeonidYasin/bionicforge")
			httpReq.Header.Set("X-Title", "BionicForge")
		}

		client := &http.Client{Timeout: 0}
		resp, err := client.Do(httpReq)
		if err != nil {
			cancelStream()
			return StreamResult{}, err
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			cancelStream()
			errMsg := strings.TrimSpace(string(b))
			if attempt == 0 && resp.StatusCode == 400 && req.ReasoningEffort != "" && strings.Contains(errMsg, "reasoning_effort") {
				req.ReasoningEffort = ""
				continue
			}
			return StreamResult{}, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, t.ModelID, errMsg)
		}

		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		var res StreamResult
		var decErr error
		if !req.Stream || !strings.Contains(ct, "text/event-stream") {
			res, decErr = decodeNonStream(resp.Body, onDelta)
		} else {
			res, decErr = decodeSSEStream(resp.Body, cancelStream, onDelta)
		}
		resp.Body.Close()
		cancelStream()
		return res, decErr
	}
	return StreamResult{}, fmt.Errorf("StreamChat exhausted retries")
}

func decodeNonStream(r io.Reader, onDelta func(Delta)) (StreamResult, error) {
	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string            `json:"content"`
				ReasoningContent string            `json:"reasoning_content"`
				Reasoning        string            `json:"reasoning"`
				ToolCalls        []memory.ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(r).Decode(&parsed); err != nil {
		return StreamResult{}, err
	}
	var out StreamResult
	if len(parsed.Choices) > 0 {
		c := parsed.Choices[0]
		out.FinishReason = c.FinishReason
		out.ReasoningContent = firstNonEmpty(c.Message.ReasoningContent, c.Message.Reasoning)
		out.Content, out.ReasoningContent = splitInlineThink(c.Message.Content, out.ReasoningContent)
		out.ToolCalls = c.Message.ToolCalls
		if onDelta != nil {
			if out.ReasoningContent != "" {
				onDelta(Delta{Reasoning: out.ReasoningContent})
			}
			if out.Content != "" {
				onDelta(Delta{Content: out.Content})
			}
		}
	}
	out.PromptTokens = parsed.Usage.PromptTokens
	out.CompletionTokens = parsed.Usage.CompletionTokens
	return out, nil
}

// detectRepetitionLoop checks whether the tail of generated text fell into a degenerate repeating token loop (e.g. "b0b0b0...").
func detectRepetitionLoop(s string) bool {
	if len(s) < 96 {
		return false
	}
	tail := s[len(s)-96:]
	for patLen := 1; patLen <= 12; patLen++ {
		if patLen*6 > len(tail) {
			break
		}
		pat := tail[len(tail)-patLen:]
		reps := 1
		pos := len(tail) - patLen
		for pos >= patLen && tail[pos-patLen:pos] == pat {
			reps++
			pos -= patLen
			if reps >= 16 || reps*patLen >= 64 {
				return true
			}
		}
	}
	return false
}

func sanitizeModelText(s string) string {
	for _, tok := range []string{"<|message_model|>", "<|content_invoke_tool_json|>", "<|end_of_turn|>", "<|start_of_turn|>"} {
		if idx := strings.Index(s, tok); idx >= 0 {
			// Keep only clean prose before raw leaked tool-invocation token
			if tok == "<|message_model|>" || tok == "<|content_invoke_tool_json|>" {
				s = strings.TrimSpace(s[:idx])
			} else {
				s = strings.ReplaceAll(s, tok, "")
			}
		}
	}
	return s
}

func decodeSSEStream(r io.Reader, cancel func(), onDelta func(Delta)) (StreamResult, error) {
	var out StreamResult
	var contentBuf, reasonBuf strings.Builder
	tcMap := make(map[int]*memory.ToolCall)
	var tcOrder []int

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	inThink := false
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Usage != nil {
			out.PromptTokens = chunk.Usage.PromptTokens
			out.CompletionTokens = chunk.Usage.CompletionTokens
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		ch := chunk.Choices[0]
		if ch.FinishReason != "" {
			out.FinishReason = ch.FinishReason
		}
		rc := firstNonEmpty(ch.Delta.ReasoningContent, ch.Delta.Reasoning)
		if rc != "" {
			reasonBuf.WriteString(rc)
			if onDelta != nil {
				onDelta(Delta{Reasoning: rc})
			}
			if detectRepetitionLoop(reasonBuf.String()) {
				out.RepetitionAborted = true
				if cancel != nil {
					cancel()
				}
				break
			}
		}
		if ch.Delta.Content != "" {
			cTxt := ch.Delta.Content
			// Handle inline <think>...</think> if upstream doesn't split reasoning_content
			if strings.Contains(cTxt, "<think>") {
				inThink = true
				cTxt = strings.ReplaceAll(cTxt, "<think>", "")
			}
			if inThink {
				if idx := strings.Index(cTxt, "</think>"); idx >= 0 {
					rPart := cTxt[:idx]
					cPart := cTxt[idx+len("</think>"):]
					inThink = false
					if rPart != "" {
						reasonBuf.WriteString(rPart)
						if onDelta != nil {
							onDelta(Delta{Reasoning: rPart})
						}
					}
					if cPart != "" {
						contentBuf.WriteString(cPart)
						if onDelta != nil {
							onDelta(Delta{Content: cPart})
						}
					}
				} else if cTxt != "" {
					reasonBuf.WriteString(cTxt)
					if onDelta != nil {
						onDelta(Delta{Reasoning: cTxt})
					}
				}
			} else if cTxt != "" {
				contentBuf.WriteString(cTxt)
				if onDelta != nil {
					onDelta(Delta{Content: cTxt})
				}
			}
			if detectRepetitionLoop(contentBuf.String()) {
				out.RepetitionAborted = true
				if cancel != nil {
					cancel()
				}
				break
			}
		}
		for _, tc := range ch.Delta.ToolCalls {
			slot, ok := tcMap[tc.Index]
			if !ok {
				slot = &memory.ToolCall{Type: "function"}
				tcMap[tc.Index] = slot
				tcOrder = append(tcOrder, tc.Index)
			}
			if tc.ID != "" {
				slot.ID = tc.ID
			}
			if tc.Type != "" {
				slot.Type = tc.Type
			}
			if tc.Function.Name != "" {
				slot.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				slot.Function.Arguments += tc.Function.Arguments
				if detectRepetitionLoop(slot.Function.Arguments) {
					out.RepetitionAborted = true
					if cancel != nil {
						cancel()
					}
					break
				}
			}
		}
		if out.RepetitionAborted {
			break
		}
	}
	out.Content = sanitizeModelText(contentBuf.String())
	out.ReasoningContent = reasonBuf.String()
	if !out.RepetitionAborted {
		if err := scanner.Err(); err != nil {
			return out, err
		}
	}
	for i, idx := range tcOrder {
		tc := *tcMap[idx]
		if tc.ID == "" {
			tc.ID = fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), i)
		}
		out.ToolCalls = append(out.ToolCalls, tc)
	}
	return out, nil
}

func splitInlineThink(content, existingReason string) (string, string) {
	if existingReason != "" || !strings.Contains(content, "<think>") {
		return content, existingReason
	}
	s := strings.Index(content, "<think>")
	e := strings.Index(content, "</think>")
	if s >= 0 && e > s {
		r := strings.TrimSpace(content[s+7 : e])
		c := strings.TrimSpace(content[:s] + content[e+8:])
		return c, r
	}
	return content, existingReason
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
