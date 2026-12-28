// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package prrender

import (
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/model"
)

func TestRenderInlineCommentWithSuggestionAndAIAgentPrompt(t *testing.T) {
	c := model.LlmComment{
		Path:           "internal/auth/token.go",
		StartLine:      42,
		EndLine:        45,
		Severity:       "critical",
		Category:       "security",
		Content:        "Token comparison uses `==`, exposing a timing side channel.",
		SuggestionCode: "if subtle.ConstantTimeCompare(got, want) != 1 {\n\treturn ErrUnauthorized\n}",
	}
	id := ComputeCommentID(c)
	rendered := RenderInlineComment(c, InlineOptions{
		AIAgentPrompts: true,
		CommentID:      id,
	})

	for _, want := range []string{
		"🔴 **Critical** · `security`",
		"```suggestion",
		"subtle.ConstantTimeCompare",
		"<summary>🤖 Prompt for AI Agents</summary>",
		"In `internal/auth/token.go` around lines 42-45:",
		CommentMarkerPrefix + id + " -->",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("RenderInlineComment missing %q:\n%s", want, rendered)
		}
	}

	// Safe fence handles triple backticks inside suggestion code.
	nested := model.LlmComment{
		Path:           "README.md",
		StartLine:      10,
		Severity:       "low",
		Category:       "style",
		Content:        "Close the fenced block.",
		SuggestionCode: "```go\nfmt.Println(\"ok\")\n```",
	}
	if !IsNitpick(nested) {
		t.Error("expected low/style comment to classify as nitpick")
	}
	out := RenderInlineComment(nested, InlineOptions{AIAgentPrompts: true})
	if !strings.Contains(out, "````suggestion") {
		t.Errorf("expected 4-backtick fence for nested backticks:\n%s", out)
	}
}

func TestValidateMermaidAndFallbackDiagram(t *testing.T) {
	valid, ok := ValidateMermaid("```mermaid\nsequenceDiagram\n  A->>B: ping\n```")
	if !ok || !strings.HasPrefix(valid, "sequenceDiagram") {
		t.Fatalf("expected valid mermaid, got (%q, %v)", valid, ok)
	}
	for _, bad := range []string{
		"",
		"not a diagram\nA --> B",
		"flowchart LR\n  A[\"unclosed]",
		"flowchart LR\n  A[\"<script>alert(1)</script>\"]",
		"```mermaid\nonly-two-lines```",
	} {
		if _, ok := ValidateMermaid(bad); ok {
			t.Errorf("expected invalid mermaid for %q", bad)
		}
	}

	files := []FileChange{
		{Path: "cmd/smort/review_cmd.go", Status: "modified", Insertions: 40, Deletions: 5},
		{Path: "internal/analyzers/runner.go", Status: "added", Insertions: 120},
		{Path: "schema/smort.v2.json", Status: "added", Insertions: 90},
	}
	diag := BuildComponentFlowDiagram(files)
	if !strings.HasPrefix(diag, "flowchart LR") || !strings.Contains(diag, "cmd/smort") || !strings.Contains(diag, "internal/analyzers") {
		t.Fatalf("unexpected fallback diagram:\n%s", diag)
	}
	if _, ok := ValidateMermaid(diag); !ok {
		t.Fatalf("fallback diagram failed ValidateMermaid:\n%s", diag)
	}
	// Single-bucket change returns no diagram.
	if single := BuildComponentFlowDiagram([]FileChange{{Path: "README.md"}}); single != "" {
		t.Errorf("expected empty diagram for single component, got %q", single)
	}
}

func TestRenderWalkthroughFullExperience(t *testing.T) {
	files := []FileChange{
		{Path: "cmd/smort/review_cmd.go", Status: "modified", Insertions: 55, Deletions: 10, Summary: "Wire static analyzers and profiles"},
		{Path: "internal/analyzers/runner.go", Status: "added", Insertions: 160},
		{Path: "old.go", OldPath: "legacy.go", Status: "renamed", Insertions: 2, Deletions: 2},
	}
	checks := EvaluatePreMergeChecks(PRMetadata{
		Title: "feat: add static analyzer pipeline",
		Body:  "Integrates ast-grep, gitleaks, and linters into the review pipeline. Fixes #42.",
		Files: files,
	}, smortyaml.Default().Reviews.PreMergeChecks)

	body := RenderWalkthrough(WalkthroughInput{
		HeadSHA:         "abcdef1234567890",
		Files:           files,
		ActionableCount: 2,
		Nitpicks: []model.LlmComment{
			{Path: "cmd/smort/review_cmd.go", StartLine: 15, Severity: "low", Category: "style", Content: "Extract helper constant."},
		},
		OutsideDiff: []model.LlmComment{
			{Path: "internal/analyzers/runner.go", StartLine: 99, Severity: "medium", Category: "maintainability", Content: "Consider bounding stderr size."},
		},
		PreMergeChecks:   &checks,
		Config:           smortyaml.Default(),
		CheckpointMarker: "<!-- smort-checkpoint:{\"v\":1} -->",
	})

	for _, want := range []string{
		SummaryMarker,
		"## Walkthrough by Smort",
		"Estimated review effort:",
		"Commit `abcdef1`",
		"**Findings:** 2 actionable inline · 1 nitpick(s) · 1 outside-diff",
		"```mermaid",
		"| File | Status | Lines | Summary |",
		"`legacy.go` → `old.go`",
		"### Pre-Merge Checks",
		"🧹 Nitpick comments (1)",
		"⚠️ Outside diff range comments (1)",
		"### ✨ Finishing Touches",
		"@smort generate docstrings",
		"@smort generate unit tests",
		"@smort full review",
		"<!-- smort-checkpoint:",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("walkthrough missing %q:\n%s", want, body)
		}
	}

	// Verify collapse_walkthrough option wraps the changes table in <details>.
	collapsedCfg := smortyaml.Default()
	tr := true
	collapsedCfg.Reviews.CollapseWalkthrough = &tr
	collapsed := RenderWalkthrough(WalkthroughInput{Files: files, Config: collapsedCfg})
	if !strings.Contains(collapsed, "<summary>📂 Changes (3 file(s))</summary>") {
		t.Errorf("expected collapsed changes table:\n%s", collapsed)
	}
}

func TestEvaluatePreMergeChecksVerdicts(t *testing.T) {
	cfg := smortyaml.Default().Reviews.PreMergeChecks
	cfg.CustomChecks = []smortyaml.CustomCheck{
		{Name: "Migration safety", Instructions: "Check SQL rollback", Mode: "error"},
		{Name: "API changelog", Instructions: "Update changelog"},
	}

	// Failing error-mode custom check drives conclusion to failure.
	rep := EvaluatePreMergeChecks(PRMetadata{
		Title: "wip",
		Body:  "<!-- template only -->",
		Files: []FileChange{{Path: "db/001.sql", Insertions: 150}},
		CustomCheckOutcomes: map[string]CheckItem{
			"Migration safety": {Status: "fail", Summary: "DROP TABLE lacks rollback."},
		},
	}, cfg)

	if rep.Conclusion != "failure" {
		t.Errorf("Conclusion = %q, want failure", rep.Conclusion)
	}
	if !strings.Contains(rep.SummaryMarkdown, "❌ Failed") || !strings.Contains(rep.SummaryMarkdown, "⚠️ Warning") || !strings.Contains(rep.SummaryMarkdown, "⏭️ Skipped") {
		t.Errorf("unexpected checks table:\n%s", rep.SummaryMarkdown)
	}

	// Clean small PR passes cleanly.
	clean := EvaluatePreMergeChecks(PRMetadata{
		Title: "fix: handle empty config gracefully",
		Body:  "Handles empty files.",
		Files: []FileChange{{Path: "a.go", Insertions: 5}},
	}, smortyaml.Default().Reviews.PreMergeChecks)
	if clean.Conclusion != "success" {
		t.Errorf("clean Conclusion = %q, want success (%s)", clean.Conclusion, clean.SummaryMarkdown)
	}

	// Empty title fails warning-mode check -> neutral conclusion.
	emptyTitle := EvaluatePreMergeChecks(PRMetadata{
		Title: "",
		Body:  "Long enough body to satisfy description check easily.",
		Files: []FileChange{{Path: "a.go", Insertions: 5}},
	}, smortyaml.Default().Reviews.PreMergeChecks)
	if emptyTitle.Conclusion != "neutral" {
		t.Errorf("emptyTitle Conclusion = %q, want neutral", emptyTitle.Conclusion)
	}
}
