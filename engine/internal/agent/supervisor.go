package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
	"bionicforge/internal/router"
	"bionicforge/internal/tools"
)

type stepTraceItem struct {
	Step int
	Tool string
	Why  string
	Out  string
	Err  bool
}

var sleepOnlyRe = regexp.MustCompile(`(?is)^\s*(?:sleep|Start-Sleep)\b[^&|;\n]*(?:(?:&&|;)\s*(?:echo|Write-Output)\b[^\n]*)?\s*$`)

func isSleepOnlyTool(name, rawArgs string) (bool, string) {
	if name != "run_shell" && name != "pc_ssh" {
		return false, ""
	}
	var m map[string]any
	if json.Unmarshal([]byte(rawArgs), &m) != nil {
		return false, ""
	}
	cmd, _ := m["command"].(string)
	if sleepOnlyRe.MatchString(cmd) {
		return true, strings.TrimSpace(cmd)
	}
	return false, ""
}

var requiredParamByTool = map[string]string{
	"pc_ssh":              "command",
	"run_shell":           "command",
	"read_file":           "path",
	"edit_file":           "path",
	"write_file":          "path",
	"grep_search":         "pattern",
	"find_files":          "pattern",
	"web_fetch":           "url",
	"web_search":          "query",
	"ask_user":            "question",
	"android_shizuku":     "command",
	"android_install_apk": "apk_path",
	"bg_start":            "command",
	"bg_logs":             "task_id",
	"delegate_task":       "prompt",
}

func validateToolArgs(name, rawArgs string) string {
	trimmed := strings.TrimSpace(rawArgs)
	reqKey, hasReq := requiredParamByTool[name]
	if trimmed == "" {
		if hasReq {
			return fmt.Sprintf("error: empty JSON arguments for %s (%s is required). Re-emit valid JSON.", name, reqKey)
		}
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
		return fmt.Sprintf("error: malformed JSON arguments for %s (%v). Re-emit valid JSON.", name, err)
	}
	if hasReq {
		v, _ := m[reqKey].(string)
		// Also accept common aliases used by apk_builder
		if strings.TrimSpace(v) == "" && reqKey == "apk_path" {
			v, _ = m["path"].(string)
		}
		if strings.TrimSpace(v) == "" {
			return fmt.Sprintf("error: %s is required in %s arguments.", reqKey, name)
		}
	}
	return ""
}

func countRecentErrors(trace []stepTraceItem, lastN int) int {
	start := max(0, len(trace)-lastN)
	n := 0
	for _, it := range trace[start:] {
		if it.Err {
			n++
		}
	}
	return n
}

func summarizeToolOutForSupervisor(out string) string {
	clean := strings.TrimSpace(out)
	if clean == "" {
		return ""
	}
	lines := strings.Split(clean, "\n")
	var key []string
	for i, ln := range lines {
		low := strings.ToLower(ln)
		if strings.Contains(low, "what went wrong") ||
			strings.Contains(low, "failure:") ||
			strings.Contains(low, "caused by:") ||
			strings.Contains(low, "build failed") ||
			strings.Contains(low, "error:") {
			end := min(len(lines), i+3)
			for j := i; j < end; j++ {
				t := strings.TrimSpace(lines[j])
				if t != "" {
					key = append(key, t)
				}
			}
			if len(key) >= 4 {
				break
			}
		}
	}
	if len(key) > 0 {
		return capStr(strings.Join(key, " | "), 260)
	}
	return capStr(strings.ReplaceAll(clean, "\n", " "), 180)
}

func runSupervisorCheck(
	ctx context.Context,
	cfg config.Config,
	rep router.ProbeReport,
	execTarget router.Target,
	userGoal string,
	plan []tools.PlanStep,
	trace []stepTraceItem,
) (verdict string, correction string, ok bool) {
	supTarget := execTarget
	if strings.TrimSpace(cfg.SupervisorModel) != "" && cfg.SupervisorModel != "auto" {
		if cand, err := router.ResolveTarget(cfg, rep, cfg.SupervisorModel, false); err == nil {
			supTarget = cand
		}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Goal: %s\n", capStr(strings.TrimSpace(userGoal), 320))
	if len(plan) > 0 {
		sb.WriteString("Plan: ")
		for i, p := range plan {
			if i > 0 {
				sb.WriteString(" | ")
			}
			fmt.Fprintf(&sb, "[%s] %s", p.Status, p.Title)
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("Recent Steps:\n")
	start := max(0, len(trace)-6)
	for _, it := range trace[start:] {
		status := "OK"
		if it.Err {
			status = "ERR"
		}
		fmt.Fprintf(&sb, "- #%d %s (%s) [%s]: %s\n", it.Step, it.Tool, capStr(it.Why, 50), status, summarizeToolOutForSupervisor(it.Out))
	}

	sCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	res, err := router.StreamChat(sCtx, supTarget, router.ChatRequest{
		Model: supTarget.ModelID,
		Messages: []memory.Message{
			{
				Role: "system",
				Content: "You are a strict Supervisor watching an Executor coding agent. Reply in one short line.\n" +
					"If progress toward the goal is healthy, reply strictly: OK\n" +
					"If the Executor is wasting steps (sleep loops, polling empty bg_logs repeatedly, stuck on an interactive prompt/license, repeating build/command failures, or cutting Gradle/build logs with trailing -Last/tail so 'What went wrong:'/'Caused by:' is lost), reply strictly: CORRECT: <concise 1-sentence Russian instruction>",
			},
			{
				Role:    "user",
				Content: sb.String(),
			},
		},
		MaxTokens: 140,
		Stream:    false,
	}, nil)
	if err != nil {
		return "", "", false
	}

	raw := strings.TrimSpace(res.Content)
	if raw == "" {
		return "", "", false
	}
	up := strings.ToUpper(raw)
	if strings.HasPrefix(up, "OK") && len(raw) <= 24 {
		return "Курс в норме (OK)", "", true
	}
	if idx := strings.Index(up, "CORRECT:"); idx >= 0 {
		corr := strings.TrimSpace(raw[idx+len("CORRECT:"):])
		return corr, corr, true
	}
	return capStr(raw, 160), capStr(raw, 160), true
}
