// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/model"
)

func TestLearningsCommandsLifecycle(t *testing.T) {
	t.Setenv("SMORT_HOME", t.TempDir())

	var buf bytes.Buffer
	if err := runLearningsList(&buf, "", "", "", "text"); err != nil {
		t.Fatalf("empty list: %v", err)
	}
	if !strings.Contains(buf.String(), "No learnings stored") {
		t.Errorf("unexpected empty output: %q", buf.String())
	}

	buf.Reset()
	if err := runLearningsAdd(&buf, "Prefer table-driven unit tests", "repo", "smolboon/smort-code-review", "**/*_test.go"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if !strings.Contains(buf.String(), "Saved learning lrn_") {
		t.Fatalf("unexpected add output: %q", buf.String())
	}
	fields := strings.Fields(buf.String())
	id := fields[2]

	buf.Reset()
	if err := runLearningsList(&buf, "repo", "smolboon/smort-code-review", "table", "text"); err != nil {
		t.Fatalf("list text: %v", err)
	}
	if !strings.Contains(buf.String(), id) || !strings.Contains(buf.String(), "**/*_test.go") {
		t.Errorf("unexpected list text: %q", buf.String())
	}

	buf.Reset()
	if err := runLearningsList(&buf, "", "", "", "json"); err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(buf.String(), `"Prefer table-driven unit tests"`) {
		t.Errorf("unexpected list json: %q", buf.String())
	}

	buf.Reset()
	if err := runLearningsRm(&buf, id); err != nil {
		t.Fatalf("rm: %v", err)
	}
	if err := runLearningsRm(&buf, id); err == nil {
		t.Error("expected not found on second rm")
	}
}

func TestEmitPlainAndPromptOnly(t *testing.T) {
	comments := []model.LlmComment{
		{
			Path:           "api/auth.go",
			StartLine:      10,
			EndLine:        12,
			Severity:       "high",
			Category:       "security",
			Content:        "Check token signature.",
			SuggestionCode: "verifySig(tok)",
		},
	}

	var plainBuf bytes.Buffer
	emitPlainComments(comments, &plainBuf)
	if !strings.Contains(plainBuf.String(), "api/auth.go:10-12 [high/security] Check token signature.") {
		t.Errorf("unexpected plain output:\n%s", plainBuf.String())
	}

	var promptBuf bytes.Buffer
	emitPromptOnlyComments(comments, &promptBuf)
	if !strings.Contains(promptBuf.String(), "In `api/auth.go` around lines 10-12:") || !strings.Contains(promptBuf.String(), "verifySig(tok)") {
		t.Errorf("unexpected prompt-only output:\n%s", promptBuf.String())
	}

	var emptyBuf bytes.Buffer
	emitPlainComments(nil, &emptyBuf)
	emitPromptOnlyComments(nil, &emptyBuf)
	if !strings.Contains(emptyBuf.String(), "No issues found.") {
		t.Errorf("expected empty message, got %q", emptyBuf.String())
	}
}
