package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
	"bionicforge/internal/router"
	"bionicforge/internal/tools"
)

type Event struct {
	Type        string           `json:"type"` // meta | reasoning | content | tool_start | tool_end | compacted | approval_required | user_prompt | plan_steps | supervisor | done | error
	Text        string           `json:"text,omitempty"`
	Model       string           `json:"model,omitempty"`
	Backend     string           `json:"backend,omitempty"`
	Tool        string           `json:"tool,omitempty"`
	Why         string           `json:"why,omitempty"`
	Args        string           `json:"args,omitempty"`
	Output      string           `json:"output,omitempty"`
	Command     string           `json:"command,omitempty"`
	PromptID    string           `json:"prompt_id,omitempty"`
	PromptMode  string           `json:"prompt_mode,omitempty"`
	Title       string           `json:"title,omitempty"`
	Question    string           `json:"question,omitempty"`
	OutputTail  string           `json:"output_tail,omitempty"`
	Options     []string         `json:"options,omitempty"`
	AllowCustom bool             `json:"allow_custom,omitempty"`
	Plan        []tools.PlanStep `json:"plan,omitempty"`
	Tokens      int              `json:"tokens,omitempty"`
	Window      int              `json:"window,omitempty"`
	Step        int              `json:"step,omitempty"`
}

func EstimateMessageTokens(m memory.Message) int {
	total := 8
	switch v := m.Content.(type) {
	case string:
		total += len(v)/3 + 1
	case []any:
		for _, part := range v {
			if pm, ok := part.(map[string]any); ok {
				if pm["type"] == "image_url" {
					total += 256
				} else if txt, ok := pm["text"].(string); ok {
					total += len(txt)/3 + 1
				}
			}
		}
	default:
		b, _ := json.Marshal(v)
		total += len(b)/3 + 1
	}
	if m.ReasoningContent != "" {
		total += len(m.ReasoningContent) / 4
	}
	for _, tc := range m.ToolCalls {
		total += (len(tc.Function.Name)+len(tc.Function.Arguments))/3 + 8
	}
	return total
}

func EstimateSessionTokens(sess *memory.Session) int {
	total := 600 // base system prompt + compact tool schemas
	if sess.Summary != "" {
		total += len(sess.Summary)/3 + 32
	}
	for _, m := range sess.Messages {
		total += EstimateMessageTokens(m)
	}
	return total
}

func BuildSystemPrompt(cfg config.Config, store *memory.Store, userQuery, summary string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "You are BionicForge, a precise local coding & automation agent on ARM64 Android.\n")
	fmt.Fprintf(&sb, "Workspace: %s\n", cfg.WorkspaceDir)
	fmt.Fprintf(&sb, "Rules:\n")
	fmt.Fprintf(&sb, "1. Locate with grep_search or list_dir BEFORE read_file. Read only needed line ranges.\n")
	fmt.Fprintf(&sb, "2. Edit cleanly with edit_file; verify builds/tests with run_shell or pc_ssh. Batch related quick checks into one shell/ssh call, and for Gradle/build failures extract lines around 'FAILURE:|What went wrong:|Caused by:' instead of truncating with -Last/tail.\n")
	fmt.Fprintf(&sb, "3. Never fabricate file paths, symbols, or command outputs; report only observed results.\n")
	fmt.Fprintf(&sb, "4. Never repeat an identical tool call that returned the same output—change parameters or conclude.\n")
	fmt.Fprintf(&sb, "5. Save important discoveries/fixes via memory_save so future sessions avoid the same trap.\n")
	fmt.Fprintf(&sb, "6. Built-in tools: repo_map & find_files for large repos; pc_ssh, pc_sync (SFTP Phone<->PC) & bg_start/bg_logs (detached PC/Phone tasks for audio/video/Gradle); android_init_project + android_build_apk (local Java APK); android_install_apk & android_shizuku (uid=2000 ADB OS access); web_search & browser_mcp; delegate_task (isolated subagent); plan_steps (UI checklist).\n")
	fmt.Fprintf(&sb, "7. When you need user confirmation/choice (e.g. accepting licenses, choosing Yes/No, resolving interactive prompts), call ask_user so clickable buttons appear in the app UI instead of telling the user to type in a console.\n")
	fmt.Fprintf(&sb, "8. For multi-step tasks (>=3 steps), first call plan_steps with 3-6 concise stages (in_progress/pending) and update it as stages complete. Add optional \"why\" (3-6 Russian words) explaining each tool action. Never run sleep loops in run_shell; poll bg_logs cleanly or report status.\n")
	fmt.Fprintf(&sb, "9. Self-upgrade & self-diagnostics: BionicForge's own server runs at http://127.0.0.1:8790 WITHOUT needing Shizuku — use curl on /api/diag/snapshot, /api/diag/logs, /api/diag/screen.png (then inspect_image), and /api/sessions (or $HOME/bionicforge/sessions & /storage/emulated/0/Documents/BionicForgeBackup/sessions) to inspect UI, logs, and chat history. Before modifying/building BionicForge itself, call read_skill(\"bionicforge-self-ops\").\n")

	if skills := tools.DiscoverSkills(cfg.WorkspaceDir); len(skills) > 0 {
		var names []string
		for _, sk := range skills {
			names = append(names, sk.Name)
		}
		fmt.Fprintf(&sb, "\nAvailable Skills (call read_skill when relevant): %s\n", strings.Join(names, ", "))
	}
	if agentsNote := tools.ReadWorkspaceAgentsNote(cfg.WorkspaceDir); agentsNote != "" {
		fmt.Fprintf(&sb, "\nWorkspace AGENTS.md rules:\n%s\n", agentsNote)
	}
	if extra := strings.TrimSpace(cfg.ExtraSystemPrompt); extra != "" {
		fmt.Fprintf(&sb, "\nUser Extra Prompt Rules:\n%s\n", capStr(extra, 2400))
	}
	if hot := tools.ReadHotPromptExtras(cfg.WorkspaceDir, cfg.DataDir); hot != "" {
		fmt.Fprintf(&sb, "\nHot Prompt Addenda (.bionicforge/prompt.md):\n%s\n", hot)
	}
	if summary != "" {
		sb.WriteString("\nPrior Conversation Summary:\n")
		sb.WriteString(summary)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// BuildMemoryContextBlock formats relevant RAG knowledge for injection into the current user turn
// (keeping msgs[0] system prompt byte-for-byte stable for server KV prefix caching).
func BuildMemoryContextBlock(store *memory.Store, userQuery string, maxChars int) string {
	if store == nil || strings.TrimSpace(userQuery) == "" {
		return ""
	}
	hits := store.SearchKnowledge(userQuery, 2)
	if len(hits) == 0 {
		return ""
	}
	if maxChars <= 0 {
		maxChars = 2000
	}
	var sb strings.Builder
	sb.WriteString("Контекст из памяти:\n")
	for _, h := range hits {
		fmt.Fprintf(&sb, "- [%s] %s: %s\n", h.Item.Kind, h.Item.Title, capStr(h.Item.Content, 360))
	}
	return strings.TrimSpace(capStr(sb.String(), maxChars))
}

// SelectReasoningEffort chooses PolyStrata reasoning_effort (off | low | high) per step.
func SelectReasoningEffort(cfg config.Config, step int, lastTool string, sameErrCount int, watchdogTriggered bool) string {
	mode := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffortMode))
	switch mode {
	case "off", "low", "medium", "high":
		return mode
	}
	if step <= 1 || watchdogTriggered || sameErrCount >= 2 || lastTool == "plan_steps" || lastTool == "delegate_task" {
		return "high"
	}
	switch lastTool {
	case "read_file", "grep_search", "find_files", "edit_file", "write_file", "run_shell", "pc_ssh":
		return "off"
	default:
		return "low"
	}
}

func CompactSession(ctx context.Context, cfg config.Config, store *memory.Store, target router.Target, sess *memory.Session, force bool) (bool, int, error) {
	if sess == nil || len(sess.Messages) < 6 {
		return false, EstimateSessionTokens(sess), nil
	}
	win := target.ContextWindow
	if win <= 0 {
		win = 32768
	}
	threshold := int(float64(win) * 0.72)
	est := EstimateSessionTokens(sess)
	if !force && est < threshold {
		return false, est, nil
	}

	keepBudget := min(8000, win/4)
	if keepBudget < 1200 {
		keepBudget = 1200
	}
	// Find split boundary preserving recent user turn + its tool responses intact
	cutIdx := len(sess.Messages) - 2
	acc := 0
	for i := len(sess.Messages) - 1; i >= 0; i-- {
		acc += EstimateMessageTokens(sess.Messages[i])
		if sess.Messages[i].Role == "user" && acc >= keepBudget {
			cutIdx = i
			break
		}
		if i == 0 {
			cutIdx = 0
		}
	}
	if cutIdx <= 1 {
		// Nothing older to summarize cleanly; drop reasoning bloat from older messages
		changed := false
		for i := 0; i < len(sess.Messages)-2; i++ {
			if sess.Messages[i].ReasoningContent != "" {
				sess.Messages[i].ReasoningContent = ""
				changed = true
			}
		}
		if !force && !changed {
			return false, EstimateSessionTokens(sess), nil
		}
		if cutIdx <= 0 {
			return changed, EstimateSessionTokens(sess), nil
		}
	}

	older := sess.Messages[:cutIdx]
	recent := sess.Messages[cutIdx:]

	var histText strings.Builder
	if sess.Summary != "" {
		histText.WriteString("Previous summary:\n" + sess.Summary + "\n\nNewer turns to fold in:\n")
	}
	for _, m := range older {
		txt := extractPlainText(m.Content)
		if txt == "" && len(m.ToolCalls) > 0 {
			var names []string
			for _, tc := range m.ToolCalls {
				names = append(names, tc.Function.Name)
			}
			txt = "[tool calls: " + strings.Join(names, ", ") + "]"
		}
		if len(txt) > 500 {
			txt = txt[:500] + "..."
		}
		if txt != "" {
			fmt.Fprintf(&histText, "%s: %s\n", strings.ToUpper(m.Role), txt)
		}
	}

	summary := ""
	if target.BaseURL != "" && histText.Len() > 0 {
		sumCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		req := router.ChatRequest{
			Model: target.ModelID,
			Messages: []memory.Message{
				{Role: "system", Content: "Summarize the conversation concisely in 5-10 bullet points keeping exact file paths, symbol names, errors, commands, and current status. Output only the bullets."},
				{Role: "user", Content: capStr(histText.String(), 12000)},
			},
			MaxTokens: 700,
			Stream:    false,
		}
		if res, err := router.StreamChat(sumCtx, target, req, nil); err == nil && strings.TrimSpace(res.Content) != "" {
			summary = strings.TrimSpace(res.Content)
		}
	}
	if summary == "" {
		summary = capStr(histText.String(), 1800)
	}

	sess.Summary = summary
	sess.Messages = recent
	if store != nil {
		_ = store.SaveSession(*sess)
	}
	return true, EstimateSessionTokens(sess), nil
}

func RunTurn(
	ctx context.Context,
	cfg config.Config,
	store *memory.Store,
	sess *memory.Session,
	userText string,
	imageURLs []string,
	requestedModel string,
	approvedCmds map[string]bool,
	emit func(Event),
) error {
	return RunTurnWithPrompt(ctx, cfg, store, sess, userText, imageURLs, requestedModel, approvedCmds, nil, nil, emit)
}

func RunTurnWithPrompt(
	ctx context.Context,
	cfg config.Config,
	store *memory.Store,
	sess *memory.Session,
	userText string,
	imageURLs []string,
	requestedModel string,
	approvedCmds map[string]bool,
	promptFn tools.PromptHandler,
	bg *tools.BgManager,
	emit func(Event),
) error {
	if sess.ID == "" {
		sess.ID = fmt.Sprintf("ses_%d", time.Now().UnixNano())
	}
	if sess.Workspace == "" {
		sess.Workspace = cfg.WorkspaceDir
	}

	memBlock := BuildMemoryContextBlock(store, userText, 2000)
	effectiveUserText := userText
	if memBlock != "" && strings.TrimSpace(userText) != "" {
		effectiveUserText = userText + "\n\n" + memBlock
	}

	// Build user message (multimodal if images attached)
	if len(imageURLs) > 0 {
		parts := []any{map[string]any{"type": "text", "text": effectiveUserText}}
		for _, u := range imageURLs {
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": u},
			})
		}
		sess.Messages = append(sess.Messages, memory.Message{
			Role:      "user",
			Content:   parts,
			Timestamp: time.Now().Unix(),
		})
	} else if strings.TrimSpace(effectiveUserText) != "" {
		sess.Messages = append(sess.Messages, memory.Message{
			Role:      "user",
			Content:   effectiveUserText,
			Timestamp: time.Now().Unix(),
		})
	}

	if sess.Title == "" || sess.Title == "New Session" {
		t := strings.TrimSpace(userText)
		if len([]rune(t)) > 48 {
			t = string([]rune(t)[:48]) + "…"
		}
		if t != "" {
			sess.Title = t
		}
	}
	saveNow := func() {
		if store != nil {
			_ = store.SaveSession(*sess)
		}
	}
	saveNow()

	tiTok := tools.ResolveTitaniumToken(cfg)
	rep := router.ProbeAll(cfg, tiTok)
	hasImgs := len(imageURLs) > 0
	target, err := router.ResolveTarget(cfg, rep, requestedModel, hasImgs)
	if err != nil {
		emit(Event{Type: "error", Text: err.Error()})
		return err
	}
	sess.Model = target.Backend + "/" + target.ModelID
	saveNow()

	emit(Event{
		Type:    "meta",
		Model:   sess.Model,
		Backend: target.Backend,
		Tokens:  EstimateSessionTokens(sess),
		Window:  target.ContextWindow,
	})

	if bg == nil {
		bg = tools.NewBgManager()
	}
	var currentPlan []tools.PlanStep
	runner := &tools.Runner{
		Cfg:           func() config.Config { return cfg },
		Store:         store,
		Approved:      approvedCmds,
		PromptFn:      promptFn,
		Bg:            bg,
		ContextWindow: target.ContextWindow,
		PlanFn: func(steps []tools.PlanStep) {
			currentPlan = steps
			emit(Event{Type: "plan_steps", Plan: steps})
		},
		DelegateFn: func(dCtx context.Context, role, prompt string) string {
			return runSubagent(dCtx, cfg, store, target, bg, role, prompt, emit)
		},
	}

	softBudget := cfg.MaxAgentSteps
	if softBudget <= 0 {
		softBudget = 64
	} else if softBudget == 16 {
		// Legacy v1.0.0 default expands dynamically on real progress
		softBudget = 32
	}
	hardCeiling := max(96, softBudget*3)
	if cfg.MaxAgentSteps <= 0 {
		hardCeiling = 128
	}

	var sigHistory []string
	var stepTrace []stepTraceItem
	loopNudges := 0
	consecutiveErrs := 0
	emptyBgStreak := 0
	lastSupervisorStep := 0
	lastTool := ""
	lastErrSig := ""
	sameErrCount := 0
	lastWatchdog := false
	sawErr := false
	hadRecovery := false
	toolDefs := tools.Definitions()

	for step := 1; step <= softBudget; step++ {
		compacted, est, _ := CompactSession(ctx, cfg, store, target, sess, false)
		if compacted {
			emit(Event{Type: "compacted", Tokens: est, Window: target.ContextWindow, Text: fmt.Sprintf("Автосжатие контекста → ~%d токенов", est)})
		}

		sysPrompt := BuildSystemPrompt(cfg, store, userText, sess.Summary)
		msgs := make([]memory.Message, 0, len(sess.Messages)+2)
		msgs = append(msgs, memory.Message{Role: "system", Content: sysPrompt})
		msgs = append(msgs, sess.Messages...)

		effort := SelectReasoningEffort(cfg, step, lastTool, sameErrCount, lastWatchdog)
		emit(Event{Type: "effort", Step: step, Text: effort, Tool: lastTool})

		var temp *float64
		var pres *float64
		if len(sigHistory) >= 2 && (sigHistory[len(sigHistory)-1] == sigHistory[len(sigHistory)-2] ||
			(len(sigHistory) >= 4 && sigHistory[len(sigHistory)-1] == sigHistory[len(sigHistory)-3] && sigHistory[len(sigHistory)-2] == sigHistory[len(sigHistory)-4])) {
			loopNudges++
			tVal, pVal := 0.65, 0.55
			temp, pres = &tVal, &pVal
			msgs = append(msgs, memory.Message{
				Role:    "system",
				Content: "[Loop Guard] Stop calling the same tool/arguments repeatedly. Use a different tool/path, or answer the user now based on the evidence already gathered.",
			})
			if loopNudges >= 3 {
				msg := "Остановлено защитой от зацикливания: модель повторно вызывала один и тот же инструмент без прогресса."
				sess.Messages = append(sess.Messages, memory.Message{Role: "assistant", Content: msg, Timestamp: time.Now().Unix()})
				_ = store.SaveSession(*sess)
				emit(Event{Type: "content", Text: msg})
				emit(Event{Type: "done", Model: sess.Model, Tokens: EstimateSessionTokens(sess), Window: target.ContextWindow})
				return nil
			}
		}

		req := router.ChatRequest{
			Model:           target.ModelID,
			Messages:        msgs,
			Tools:           toolDefs,
			MaxTokens:       target.MaxOutput,
			Temperature:     temp,
			PresencePenalty: pres,
			ReasoningEffort: effort,
			Stream:          true,
		}

		persistStreamErr := func(partial router.StreamResult, streamErr error) {
			txt := strings.TrimSpace(partial.Content)
			reason := strings.TrimSpace(partial.ReasoningContent)
			canceled := errors.Is(streamErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled)
			if canceled {
				if txt != "" {
					txt += "\n\n⏹ Остановлено пользователем."
				} else {
					txt = "⏹ Остановлено пользователем."
				}
			}
			if txt != "" || reason != "" {
				sess.Messages = append(sess.Messages, memory.Message{
					Role:             "assistant",
					Content:          txt,
					ReasoningContent: reason,
					Timestamp:        time.Now().Unix(),
				})
				saveNow()
			}
		}

		emitDelta := func(d router.Delta) {
			if d.Reasoning != "" {
				emit(Event{Type: "reasoning", Text: d.Reasoning, Step: step})
			}
			if d.Content != "" {
				emit(Event{Type: "content", Text: d.Content, Step: step})
			}
		}
		res, usedTarget, err := streamWithResilience(ctx, cfg, rep, target, req, step, emit, emitDelta)
		if usedTarget.ModelID != "" && usedTarget.ModelID != target.ModelID {
			target = usedTarget
			sess.Model = target.Backend + "/" + target.ModelID
			saveNow()
		}
		if err != nil {
			persistStreamErr(res, err)
			emit(Event{Type: "error", Text: err.Error()})
			return err
		}
		if res.RepetitionAborted {
			emit(Event{Type: "content", Text: "\n\n[Повтор токенов прерван — повторная попытка с повышенным RepeatPenalty…]\n"})
			rpVal, ppVal, tRetry := 1.20, 0.65, 0.45
			retryMsgs := append(append([]memory.Message{}, msgs...), memory.Message{
				Role:    "system",
				Content: "[Repetition Guard] Previous output looped on repeated tokens. Do NOT fabricate hashes or repeat characters; emit concise valid JSON tool arguments or answer briefly.",
			})
			res, err = router.StreamChat(ctx, target, router.ChatRequest{
				Model:           target.ModelID,
				Messages:        retryMsgs,
				Tools:           toolDefs,
				MaxTokens:       target.MaxOutput,
				Temperature:     &tRetry,
				PresencePenalty: &ppVal,
				RepeatPenalty:   &rpVal,
				Stream:          true,
			}, func(d router.Delta) {
				if d.Reasoning != "" {
					emit(Event{Type: "reasoning", Text: d.Reasoning, Step: step})
				}
				if d.Content != "" {
					emit(Event{Type: "content", Text: d.Content, Step: step})
				}
			})
			if err != nil {
				persistStreamErr(res, err)
				emit(Event{Type: "error", Text: err.Error()})
				return err
			}
			if res.RepetitionAborted {
				msg := "⚠ Остановлено защитой от повтора токенов локальной модели (попробуйте более точную модель или переформулируйте шаг)."
				sess.Messages = append(sess.Messages, memory.Message{Role: "assistant", Content: msg, Timestamp: time.Now().Unix()})
				_ = store.SaveSession(*sess)
				emit(Event{Type: "content", Text: msg})
				emit(Event{Type: "done", Model: sess.Model, Tokens: EstimateSessionTokens(sess), Window: target.ContextWindow, Step: step})
				return nil
			}
		}

		assistantMsg := memory.Message{
			Role:             "assistant",
			Content:          res.Content,
			ReasoningContent: res.ReasoningContent,
			ToolCalls:        res.ToolCalls,
			Timestamp:        time.Now().Unix(),
		}
		sess.Messages = append(sess.Messages, assistantMsg)
		_ = store.SaveSession(*sess)

		if len(res.ToolCalls) == 0 {
			if store != nil && hadRecovery && len(stepTrace) >= 3 {
				distillRecoveryLesson(store, cfg.WorkspaceDir, userText, stepTrace)
			}
			tok := res.PromptTokens + res.CompletionTokens
			if tok == 0 {
				tok = EstimateSessionTokens(sess)
			}
			emit(Event{Type: "done", Model: sess.Model, Tokens: tok, Window: target.ContextWindow, Step: step})
			return nil
		}

		sig := toolCallSig(res.ToolCalls)
		sigHistory = append(sigHistory, sig)

		// Execute batches of delegate_task calls concurrently up to MaxConcurrentSubagents (default 2)
		delegateOutputs := make([]string, len(res.ToolCalls))
		delegateCount := 0
		for _, tc := range res.ToolCalls {
			if tc.Function.Name == "delegate_task" && validateToolArgs(tc.Function.Name, tc.Function.Arguments) == "" {
				delegateCount++
			}
		}
		if delegateCount >= 2 {
			maxConc := cfg.MaxConcurrentSubagents
			if maxConc <= 0 {
				maxConc = 2
			}
			sem := make(chan struct{}, maxConc)
			var dwg sync.WaitGroup
			for i, tc := range res.ToolCalls {
				if tc.Function.Name == "delegate_task" && validateToolArgs(tc.Function.Name, tc.Function.Arguments) == "" {
					why := tools.ExtractWhy(tc.Function.Arguments)
					emit(Event{Type: "tool_start", Tool: tc.Function.Name, Why: why, Args: capStr(tc.Function.Arguments, 300), Step: step})
					dwg.Add(1)
					go func(idx int, call memory.ToolCall) {
						defer dwg.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						out, _ := runner.Execute(ctx, call.Function.Name, call.Function.Arguments)
						delegateOutputs[idx] = out
					}(i, tc)
				}
			}
			dwg.Wait()
		}

		watchdogTriggered := false
		for i, tc := range res.ToolCalls {
			if ctx.Err() != nil {
				for _, rem := range res.ToolCalls[i:] {
					sess.Messages = append(sess.Messages, memory.Message{
						Role:       "tool",
						ToolCallID: rem.ID,
						Name:       rem.Function.Name,
						Content:    "⏹ Выполнение прервано пользователем.",
						Timestamp:  time.Now().Unix(),
					})
				}
				saveNow()
				return ctx.Err()
			}
			why := tools.ExtractWhy(tc.Function.Arguments)
			if badMsg := validateToolArgs(tc.Function.Name, tc.Function.Arguments); badMsg != "" {
				watchdogTriggered = true
				consecutiveErrs++
				emit(Event{Type: "tool_start", Tool: tc.Function.Name, Why: "Проверка аргументов (Watchdog)", Args: capStr(tc.Function.Arguments, 300), Step: step})
				emit(Event{Type: "tool_end", Tool: tc.Function.Name, Why: "Проверка аргументов (Watchdog)", Output: badMsg, Tokens: EstimateSessionTokens(sess), Window: target.ContextWindow, Step: step})
				sess.Messages = append(sess.Messages, memory.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Name:       tc.Function.Name,
					Content:    badMsg,
					Timestamp:  time.Now().Unix(),
				})
				saveNow()
				stepTrace = append(stepTrace, stepTraceItem{Step: step, Tool: tc.Function.Name, Why: why, Out: badMsg, Err: true})
				continue
			}
			if isSleep, sleepCmd := isSleepOnlyTool(tc.Function.Name, tc.Function.Arguments); isSleep {
				watchdogTriggered = true
				consecutiveErrs++
				msg := fmt.Sprintf("Blocked by Watchdog (%s): do not waste steps sleeping. Use bg_logs once or ask_user/report status.", sleepCmd)
				emit(Event{Type: "tool_start", Tool: tc.Function.Name, Why: "Предотвращено лишнее ожидание (sleep)", Args: capStr(tc.Function.Arguments, 300), Step: step})
				emit(Event{Type: "tool_end", Tool: tc.Function.Name, Why: "Предотвращено лишнее ожидание (sleep)", Output: msg, Tokens: EstimateSessionTokens(sess), Window: target.ContextWindow, Step: step})
				sess.Messages = append(sess.Messages, memory.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Name:       tc.Function.Name,
					Content:    msg,
					Timestamp:  time.Now().Unix(),
				})
				saveNow()
				stepTrace = append(stepTrace, stepTraceItem{Step: step, Tool: tc.Function.Name, Why: "sleep blocked", Out: msg, Err: true})
				continue
			}

			var out string
			var execErr error
			if delegateCount >= 2 && tc.Function.Name == "delegate_task" {
				out = delegateOutputs[i]
			} else {
				emit(Event{Type: "tool_start", Tool: tc.Function.Name, Why: why, Args: capStr(tc.Function.Arguments, 300), Step: step})
				out, execErr = runner.Execute(ctx, tc.Function.Name, tc.Function.Arguments)
			}

			var appErr tools.ApprovalError
			if errors.As(execErr, &appErr) {
				sess.Messages = append(sess.Messages, memory.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Name:       tc.Function.Name,
					Content:    "Execution paused awaiting user confirmation for: " + appErr.Command,
					Timestamp:  time.Now().Unix(),
				})
				_ = store.SaveSession(*sess)
				emit(Event{Type: "approval_required", Command: appErr.Command, Tool: tc.Function.Name, Step: step})
				return nil
			}

			if tc.Function.Name == "bg_logs" && strings.Contains(out, "---LOG---") && strings.TrimSpace(strings.Split(out, "---LOG---")[1]) == "" {
				emptyBgStreak++
				if emptyBgStreak >= 2 {
					watchdogTriggered = true
					out += "\n[Watchdog Hint] bg_logs returned empty output twice. The background command may be blocked or failed early; stop polling blindly and inspect the log/script directly or ask_user."
				}
			} else if tc.Function.Name == "bg_logs" {
				emptyBgStreak = 0
			}

			trimmedOut := strings.TrimSpace(out)
			isErr := strings.HasPrefix(trimmedOut, "exit=") || strings.HasPrefix(trimmedOut, "error:") || strings.HasPrefix(trimmedOut, "SSH ")
			lastTool = tc.Function.Name
			if isErr {
				consecutiveErrs++
				sawErr = true
				errSig := tc.Function.Name + ":" + summarizeToolOutForSupervisor(out)
				if errSig == lastErrSig {
					sameErrCount++
				} else {
					lastErrSig = errSig
					sameErrCount = 1
				}
			} else {
				if sawErr {
					hadRecovery = true
				}
				consecutiveErrs = 0
				lastErrSig = ""
				sameErrCount = 0
			}

			emit(Event{Type: "tool_end", Tool: tc.Function.Name, Why: why, Output: capStr(out, 1200), Tokens: EstimateSessionTokens(sess), Window: target.ContextWindow, Step: step})
			sess.Messages = append(sess.Messages, memory.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    out,
				Timestamp:  time.Now().Unix(),
			})
			saveNow()
			stepTrace = append(stepTrace, stepTraceItem{Step: step, Tool: tc.Function.Name, Why: why, Out: out, Err: isErr})
		}

		lastWatchdog = watchdogTriggered

		// Supervisor Thread: anomaly-only by default (periodic mode is opt-in via cfg.SupervisorPeriodic)
		recentErrs := countRecentErrors(stepTrace, 6)
		anomalyTrigger := watchdogTriggered || sameErrCount >= 2 || consecutiveErrs >= 2 || (recentErrs >= 2 && step-lastSupervisorStep >= 2)
		periodicTrigger := cfg.SupervisorPeriodic && step-lastSupervisorStep >= 5 && len(stepTrace) >= 4
		if cfg.SupervisorEnabled && (anomalyTrigger || periodicTrigger) {
			lastSupervisorStep = step
			verdict, correction, ok := runSupervisorCheck(ctx, cfg, rep, target, userText, currentPlan, stepTrace)
			if ok {
				emit(Event{Type: "supervisor", Text: verdict, Step: step})
				if correction != "" {
					sess.Messages = append(sess.Messages, memory.Message{
						Role:      "system",
						Content:   "[Supervisor Thread] " + correction,
						Timestamp: time.Now().Unix(),
					})
					_ = store.SaveSession(*sess)
				}
			}
		}

		// Dynamically extend budget when making real loop-free progress
		if step == softBudget && softBudget < hardCeiling && loopNudges == 0 {
			softBudget = min(hardCeiling, softBudget+16)
		}
	}

	limitNote := fmt.Sprintf("Достигнут лимит шагов (%d) для одного хода. Нажмите «Продолжить» или уточните задачу.", softBudget)
	sess.Messages = append(sess.Messages, memory.Message{Role: "assistant", Content: limitNote, Timestamp: time.Now().Unix()})
	_ = store.SaveSession(*sess)
	emit(Event{Type: "content", Text: "\n\n" + limitNote})
	emit(Event{Type: "done", Model: sess.Model, Tokens: EstimateSessionTokens(sess), Window: target.ContextWindow})
	return nil
}

func toolCallSig(tcs []memory.ToolCall) string {
	var parts []string
	for _, tc := range tcs {
		parts = append(parts, tc.Function.Name+"("+strings.TrimSpace(tc.Function.Arguments)+")")
	}
	return strings.Join(parts, ";")
}

func extractPlainText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var out []string
		for _, p := range v {
			if m, ok := p.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					out = append(out, t)
				}
			}
		}
		return strings.Join(out, " ")
	default:
		return ""
	}
}

func capStr(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "…"
}

func WorkspaceName(ws string) string {
	return filepath.Base(ws)
}

var vpnRetryDelays = []time.Duration{4 * time.Second, 8 * time.Second}

func streamWithResilience(
	ctx context.Context,
	cfg config.Config,
	rep router.ProbeReport,
	target router.Target,
	req router.ChatRequest,
	step int,
	emit func(Event),
	onDelta func(router.Delta),
) (router.StreamResult, router.Target, error) {
	cur := target
	tried := map[string]bool{cur.ModelID: true}
	const maxModelSwitches = 4
	switches := 0
	vpnRetries := 0

	for {
		req.Model = cur.ModelID
		res, err := router.StreamChat(ctx, cur, req, onDelta)
		if err == nil {
			return res, cur, nil
		}
		if ctx.Err() != nil {
			return res, cur, err
		}
		isVPN, isAccess := router.ClassifyStreamError(err)
		if isVPN && vpnRetries < len(vpnRetryDelays) {
			wait := vpnRetryDelays[vpnRetries]
			vpnRetries++
			emit(Event{
				Type: "reasoning",
				Text: fmt.Sprintf("[Сеть/VPN (%s) → повтор через %s…]\n", capStr(err.Error(), 90), wait.Round(time.Second)),
				Step: step,
			})
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
				return res, cur, ctx.Err()
			}
		}
		allowFailover := cur.Backend == "cloud" && (cfg.CloudAutoBestFree || strings.HasSuffix(cur.ModelID, ":free") || cur.ModelID == "openrouter/free")
		if isAccess && allowFailover && switches < maxModelSwitches {
			cands := router.FreeFallbackCandidates(rep, cur.ModelID, tried)
			if len(cands) > 0 {
				next := cands[0]
				tried[next.ModelID] = true
				switches++
				prevID := cur.ModelID
				cur.ModelID = next.ModelID
				if next.ContextWindow > 0 {
					cur.ContextWindow = next.ContextWindow
				}
				emit(Event{
					Type: "reasoning",
					Text: fmt.Sprintf("[OpenRouter %s (%s) → %s (AI %.1f)…]\n", prevID, capStr(err.Error(), 60), cur.ModelID, next.IntelligenceScore),
					Step: step,
				})
				continue
			}
		}
		return res, cur, err
	}
}

func distillRecoveryLesson(store *memory.Store, ws, userGoal string, trace []stepTraceItem) {
	if store == nil || len(trace) == 0 {
		return
	}
	var lastErrItem, lastOkItem *stepTraceItem
	for i := range trace {
		if trace[i].Err {
			lastErrItem = &trace[i]
		} else if lastErrItem != nil {
			lastOkItem = &trace[i]
		}
	}
	if lastErrItem == nil || lastOkItem == nil {
		return
	}
	title := capStr(fmt.Sprintf("Fix %s -> %s", lastErrItem.Tool, lastOkItem.Tool), 72)
	content := fmt.Sprintf("Goal: %s | Error (%s): %s | Resolved via %s (%s)",
		capStr(strings.TrimSpace(userGoal), 100),
		lastErrItem.Tool,
		summarizeToolOutForSupervisor(lastErrItem.Out),
		lastOkItem.Tool,
		capStr(lastOkItem.Why, 80),
	)
	_, _ = store.AddKnowledge("lesson", title, content, WorkspaceName(ws))
}
