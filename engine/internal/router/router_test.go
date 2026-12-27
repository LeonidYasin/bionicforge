package router

import (
	"strings"
	"testing"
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
