// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package chat

import (
	"context"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/llm"
)

type stubLLMClient struct {
	lastReq llm.ChatRequest
	reply   string
	err     error
}

func (s *stubLLMClient) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	s.lastReq = req
	if s.err != nil {
		return nil, s.err
	}
	reply := s.reply
	return &llm.ChatResponse{
		Choices: []llm.Choice{{Message: llm.ResponseMessage{Role: "assistant", Content: &reply}}},
	}, nil
}

func TestRespondAndExtractLearning(t *testing.T) {
	stub := &stubLLMClient{
		reply: "Got it — `sync.Pool` reuse is safe here because the slice is reset before Put.\n\n```smort-learning\n{\"scope\":\"repo\",\"path_glob\":\"internal/parser/**/*.go\",\"rule\":\"Buffers pooled in internal/parser are always reset before Put.\"}\n```",
	}

	res, err := Respond(context.Background(), stub, ChatRequest{
		Model:        "claude-sonnet-4-6",
		PRTitle:      "perf: pool parser buffers",
		FilePath:     "internal/parser/buf.go",
		DiffHunk:     "+buf = pool.Get().(*bytes.Buffer)",
		ChangedFiles: []string{"internal/parser/buf.go"},
		ThreadHistory: []ThreadMessage{
			{Author: "smort", Body: "Ensure pooled buffers are reset.", IsBot: true},
		},
		Question:       "We always reset buffers before Put in internal/parser.",
		ToneGuidance:   "Be concise.",
		GuidelinesText: "Follow Go idioms.",
	})
	if err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if res.ExtractedLearning == nil || res.ExtractedLearning.PathGlob != "internal/parser/**/*.go" {
		t.Fatalf("unexpected ExtractedLearning: %+v", res.ExtractedLearning)
	}
	if strings.Contains(res.Reply, "```smort-learning") {
		t.Errorf("raw learning fence should be stripped from Reply:\n%s", res.Reply)
	}
	if !strings.Contains(res.Reply, "Learned for future reviews") {
		t.Errorf("expected learning callout in Reply:\n%s", res.Reply)
	}

	// Plain reply without learning block stays clean.
	plainStub := &stubLLMClient{reply: "Line 14 checks nil before dereferencing."}
	plain, err := Respond(context.Background(), plainStub, ChatRequest{
		Model:    "gpt-5.4",
		Question: "Is line 14 safe?",
	})
	if err != nil || plain.ExtractedLearning != nil || plain.Reply != "Line 14 checks nil before dereferencing." {
		t.Fatalf("plain Respond = (%+v, %v)", plain, err)
	}

	// Input validation.
	if _, err := Respond(context.Background(), nil, ChatRequest{Question: "hi"}); err == nil {
		t.Error("expected nil client error")
	}
	if _, err := Respond(context.Background(), plainStub, ChatRequest{}); err == nil {
		t.Error("expected empty question error")
	}
}

func TestGenerateFinishingTouch(t *testing.T) {
	stub := &stubLLMClient{reply: "```go\n// Parse loads config.\n```"}

	docRes, err := GenerateFinishingTouch(context.Background(), stub, FinishingTouchRequest{
		Model:   "claude-sonnet-4-6",
		Kind:    TouchDocstrings,
		PRTitle: "feat: add parser",
		Files:   []ChangedFileSnippet{{Path: "parser.go", Diff: "+func Parse() {}"}},
	})
	if err != nil {
		t.Fatalf("GenerateFinishingTouch docstrings: %v", err)
	}
	if !strings.Contains(docRes.Markdown, "Suggested Docstrings") || !strings.Contains(docRes.Markdown, "never merges generated code") {
		t.Errorf("unexpected docstrings markdown:\n%s", docRes.Markdown)
	}

	testRes, err := GenerateFinishingTouch(context.Background(), stub, FinishingTouchRequest{
		Model:   "claude-sonnet-4-6",
		Kind:    TouchUnitTests,
		PRTitle: "feat: add parser",
		Files:   []ChangedFileSnippet{{Path: "parser.go", Diff: "+func Parse() {}"}},
	})
	if err != nil || !strings.Contains(testRes.Markdown, "Suggested Unit Tests") {
		t.Fatalf("GenerateFinishingTouch unit_tests = (%+v, %v)", testRes, err)
	}

	if _, err := GenerateFinishingTouch(context.Background(), stub, FinishingTouchRequest{Kind: "bogus", Files: []ChangedFileSnippet{{Path: "a.go"}}}); err == nil {
		t.Error("expected unsupported kind error")
	}
	if _, err := GenerateFinishingTouch(context.Background(), stub, FinishingTouchRequest{Kind: TouchDocstrings}); err == nil {
		t.Error("expected empty files error")
	}
}
