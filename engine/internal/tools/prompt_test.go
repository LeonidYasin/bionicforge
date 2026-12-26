package tools

import (
	"context"
	"strings"
	"testing"

	"bionicforge/internal/config"
)

func TestInteractivePromptDetection(t *testing.T) {
	ok, opts := looksLikeInteractivePrompt("8 of 8 SDK package licenses not accepted.\r\nReview licenses that have not been accepted (y/N)? ")
	if !ok || len(opts) != 3 || opts[0] != "Yes (y)" {
		t.Fatalf("expected y/N match for sdkmanager, got ok=%v opts=%v", ok, opts)
	}
	ok2, _ := looksLikeInteractivePrompt("Downloading dependencies...\n[====>   ] 45%")
	if ok2 {
		t.Fatal("unexpected prompt match on progress bar")
	}
	ok3, opts3 := looksLikeInteractivePrompt("Press Enter to continue...")
	if !ok3 || len(opts3) != 1 || opts3[0] != "Enter (↵)" {
		t.Fatalf("expected Enter prompt match, got ok=%v opts=%v", ok3, opts3)
	}
}

func TestRunShellInteractivePromptAutoYes(t *testing.T) {
	cfg := config.Default(t.TempDir())
	promptsSeen := 0
	r := &Runner{
		Cfg: func() config.Config { return cfg },
		PromptFn: func(ctx context.Context, req PromptRequest) (PromptReply, error) {
			promptsSeen++
			if req.Mode != "stdin" || !strings.Contains(req.OutputTail, "(y/N)") {
				t.Fatalf("unexpected stdin prompt request: %+v", req)
			}
			return PromptReply{Value: "Yes ко всем", YesAll: true}, nil
		},
	}
	out, err := r.Execute(context.Background(), "run_shell", `{"command":"printf 'License 1 (y/N)? '; read a; printf 'Accept (y/N)? '; read b; printf 'GOT:%s:%s\n' \"$a\" \"$b\""}`)
	if err != nil {
		t.Fatalf("run_shell err: %v", err)
	}
	if !strings.Contains(out, "GOT:y:y") {
		t.Fatalf("expected multi-prompt yes_all completion, got: %q", out)
	}
	if promptsSeen != 1 {
		t.Fatalf("expected user to be prompted once with Yes ко всем, got %d", promptsSeen)
	}
}

func TestAskUserTool(t *testing.T) {
	cfg := config.Default(t.TempDir())
	r := &Runner{
		Cfg: func() config.Config { return cfg },
		PromptFn: func(ctx context.Context, req PromptRequest) (PromptReply, error) {
			if req.Mode != "ask" || req.Question != "Accept terms?" {
				t.Fatalf("unexpected ask request: %+v", req)
			}
			return PromptReply{Value: "Yes"}, nil
		},
	}
	out, err := r.Execute(context.Background(), "ask_user", `{"question":"Accept terms?","options":["Yes","No"]}`)
	if err != nil {
		t.Fatalf("ask_user err: %v", err)
	}
	if out != "User answered: Yes" {
		t.Fatalf("unexpected ask_user output: %q", out)
	}
}
