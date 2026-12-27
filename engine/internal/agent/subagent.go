package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"bionicforge/internal/config"
	"bionicforge/internal/memory"
	"bionicforge/internal/router"
	"bionicforge/internal/tools"
)

func subagentToolDefs() []any {
	all := tools.Definitions()
	filtered := make([]any, 0, len(all))
	for _, item := range all {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fn, _ := m["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if name == "delegate_task" || name == "ask_user" || name == "plan_steps" {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func runSubagent(
	ctx context.Context,
	cfg config.Config,
	store *memory.Store,
	target router.Target,
	bg *tools.BgManager,
	role, taskPrompt string,
	parentEmit func(Event),
) string {
	if strings.TrimSpace(taskPrompt) == "" {
		return "error: prompt is required"
	}
	if strings.TrimSpace(role) == "" {
		role = "Subagent"
	}
	subCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	runner := &tools.Runner{
		Cfg:           func() config.Config { return cfg },
		Store:         store,
		Bg:            bg,
		ContextWindow: target.ContextWindow,
	}
	toolDefs := subagentToolDefs()
	msgs := []memory.Message{
		{
			Role: "system",
			Content: fmt.Sprintf(
				"You are an isolated BionicForge subagent (%s). Workspace: %s.\nExplore thoroughly using repo_map, find_files, grep_search, read_file, git_tool, pc_ssh, android_shizuku, or web_search, then return a concise, factual summary of verified findings (file paths, symbols, command outputs).",
				role, cfg.WorkspaceDir,
			),
		},
		{
			Role:      "user",
			Content:   taskPrompt,
			Timestamp: time.Now().Unix(),
		},
	}

	var sigHist []string
	var lastContent string
	for step := 1; step <= 14; step++ {
		if len(sigHist) >= 2 && sigHist[len(sigHist)-1] == sigHist[len(sigHist)-2] {
			msgs = append(msgs, memory.Message{Role: "system", Content: "Stop repeating tool calls. Conclude with your findings now."})
		}
		res, err := router.StreamChat(subCtx, target, router.ChatRequest{
			Model:     target.ModelID,
			Messages:  msgs,
			Tools:     toolDefs,
			MaxTokens: min(target.MaxOutput, 3072),
			Stream:    false,
		}, nil)
		if err != nil {
			return fmt.Sprintf("[Subagent %s error at step %d]: %v", role, step, err)
		}
		if strings.TrimSpace(res.Content) != "" {
			lastContent = res.Content
		}
		msgs = append(msgs, memory.Message{
			Role:      "assistant",
			Content:   res.Content,
			ToolCalls: res.ToolCalls,
			Timestamp: time.Now().Unix(),
		})
		if len(res.ToolCalls) == 0 {
			return fmt.Sprintf("[Subagent %s (%d steps)]\n%s", role, step, capStr(lastContent, 6000))
		}
		sigHist = append(sigHist, toolCallSig(res.ToolCalls))
		for _, tc := range res.ToolCalls {
			if parentEmit != nil {
				parentEmit(Event{Type: "reasoning", Text: fmt.Sprintf("[%s step %d] %s\n", role, step, tc.Function.Name), Step: step})
			}
			out, _ := runner.Execute(subCtx, tc.Function.Name, tc.Function.Arguments)
			msgs = append(msgs, memory.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    capStr(out, 4000),
				Timestamp:  time.Now().Unix(),
			})
		}
	}
	return fmt.Sprintf("[Subagent %s reached 14 steps]\n%s", role, capStr(lastContent, 4000))
}
