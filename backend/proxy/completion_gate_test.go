package proxy

import (
	"encoding/json"
	"testing"
)

func TestIsEmptyCompletionEdgeCases(t *testing.T) {
	thinkingOnly := &Response{Choices: []Choice{{
		Message: Message{Content: []interface{}{
			map[string]interface{}{"type": "thinking", "thinking": "plan the answer"},
		}},
	}}}
	if isEmptyCompletion(thinkingOnly) {
		t.Fatal("thinking block with text must count as a completion")
	}

	reasoningText := &Response{Choices: []Choice{{
		Message: Message{Content: []interface{}{
			map[string]interface{}{"type": "reasoning", "thinking": "because"},
		}},
	}}}
	if isEmptyCompletion(reasoningText) {
		t.Fatal("reasoning block with thinking field must count as a completion")
	}

	reasoningPlainText := &Response{Choices: []Choice{{
		Message: Message{Content: []interface{}{
			map[string]interface{}{"type": "reasoning", "text": "because"},
		}},
	}}}
	if isEmptyCompletion(reasoningPlainText) {
		t.Fatal("reasoning block with text field must count as a completion")
	}

	mixedBlocks := &Response{Choices: []Choice{{
		Message: Message{Content: []interface{}{
			"skip-me",
			map[string]interface{}{"type": "thinking", "thinking": "plan"},
		}},
	}}}
	if isEmptyCompletion(mixedBlocks) {
		t.Fatal("non-object content entries must not hide a later thinking block")
	}

	whitespaceThinking := &Response{Choices: []Choice{{
		Message: Message{Content: []interface{}{
			map[string]interface{}{"type": "thinking", "thinking": " \n\t"},
		}},
	}}}
	if !isEmptyCompletion(whitespaceThinking) {
		t.Fatal("whitespace-only thinking block is an empty completion")
	}

	refusalOnly := &Response{Choices: []Choice{{
		Message: Message{Refusal: "no"},
	}}}
	if isEmptyCompletion(refusalOnly) {
		t.Fatal("refusal must count as a completion")
	}

	whitespaceRefusal := &Response{Choices: []Choice{{
		Message: Message{Refusal: "  "},
	}}}
	if !isEmptyCompletion(whitespaceRefusal) {
		t.Fatal("whitespace refusal is an empty completion")
	}

	deltaOnly := &Response{Choices: []Choice{{
		Message: Message{Content: ""},
		Delta:   &Message{Content: "token"},
	}}}
	if isEmptyCompletion(deltaOnly) {
		t.Fatal("substantive delta must count even when message is empty")
	}

	if !isEmptyCompletion(nil) {
		t.Fatal("nil response is empty")
	}
	if !isEmptyCompletion(&Response{}) {
		t.Fatal("response with no choices is empty")
	}

	for _, raw := range []string{"", "null", "[]", "  [] "} {
		msg := &Message{ToolCalls: json.RawMessage(raw), Content: ""}
		if !messageLacksContent(msg) {
			t.Fatalf("tool_calls %q must not count as content", raw)
		}
	}

	withCall := &Message{ToolCalls: json.RawMessage(`[{"id":"c1"}]`), Content: ""}
	if messageLacksContent(withCall) {
		t.Fatal("non-empty tool_calls must count as content")
	}
}

func TestSSELineHasSubstantiveContent(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{line: "data: {\"choices\":[{\"delta\":{\"content\":[{\"type\":\"thinking\",\"thinking\":\"plan\"}]}}]}", want: true},
		{line: "data: {\"choices\":[{\"delta\":{\"content\":\"  \\n\"}}]}", want: false},
		{line: "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}", want: false},
		{line: "data: {\"choices\":[{\"message\":{\"content\":\"hi\"}}]}", want: true},
		{line: "data: {\"choices\":[{\"delta\":{\"tool_calls\":null}}]}", want: false},
		{line: "data: {\"choices\":[{\"delta\":{\"tool_calls\":[]}}]}", want: false},
		{line: "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"c1\"}]}}]}", want: true},
		{line: "data: [DONE]", want: false},
		{line: "data: ", want: false},
		{line: "data: {not-json", want: false},
		{line: ": comment", want: false},
	}

	for _, tc := range cases {
		if got := sseLineHasSubstantiveContent(tc.line); got != tc.want {
			t.Errorf("sseLineHasSubstantiveContent(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}
