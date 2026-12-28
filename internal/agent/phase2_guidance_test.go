// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/analyzers"
	"github.com/smolboon/smort-code-review/internal/config/guidelines"
	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/model"
)

func TestResolveGroupGuidanceMergesProfileGuidelinesAndStaticFindings(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("Use context.Context on all IO."), 0o644); err != nil {
		t.Fatal(err)
	}
	gs, err := guidelines.Discover(repo, guidelines.Options{Enabled: true, AutoDetect: true})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	learnStore, err := knowledge.Open(filepath.Join(repo, "learnings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := learnStore.Add(knowledge.Learning{
		Scope:    knowledge.ScopeRepo,
		Repo:     "smolboon/demo",
		PathGlob: "api/**/*.go",
		Rule:     "API handlers must enforce per-route rate limits.",
	}); err != nil {
		t.Fatal(err)
	}

	ag := &Agent{
		args: Args{
			RepoDir:          repo,
			ReviewProfile:    smortyaml.ProfileChill,
			AISlopDetection:  true,
			ToneInstructions: "Be concise.",
			Guidelines:       gs,
			Learnings:        learnStore,
			RepoSlug:         "smolboon/demo",
		},
		staticFindings: []analyzers.Finding{
			{
				Analyzer:  "gitleaks",
				RuleID:    "generic-api-key",
				Severity:  "critical",
				Category:  "security",
				Path:      "api/client.go",
				StartLine: 18,
				EndLine:   18,
				Message:   "Hardcoded API key",
			},
			{
				Analyzer:  "ruff",
				RuleID:    "F401",
				Severity:  "medium",
				Category:  "bug",
				Path:      "scripts/other.py",
				StartLine: 2,
				Message:   "Unused import",
			},
		},
	}

	got := ag.resolveGroupGuidance([]model.Diff{{NewPath: "api/client.go"}})
	for _, want := range []string{
		"Review Profile: Chill",
		"AI-Generated Code Quality Checks",
		"Be concise.",
		"Use context.Context on all IO.",
		"<team_learnings>",
		"enforce per-route rate limits",
		"<static_analysis_findings>",
		"Hardcoded API key",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("resolveGroupGuidance missing %q:\n%s", want, got)
		}
	}
	// Findings from other files must not leak into this group's prompt.
	if strings.Contains(got, "Unused import") {
		t.Errorf("unexpected unrelated finding in group guidance:\n%s", got)
	}

	// Changing profile/slop/tone changes ruleConfigSHA256.
	baseAgent := &Agent{}
	if ag.ruleConfigSHA256() == baseAgent.ruleConfigSHA256() {
		t.Error("expected profile/slop/tone to change ruleConfigSHA256")
	}
}

func TestRunStaticAnalyzersPopulatesFindingsAndReport(t *testing.T) {
	repo := t.TempDir()
	runner := &analyzers.Runner{
		Analyzers: analyzers.DefaultAnalyzers(),
		LookPath: func(file string) (string, error) {
			if file == "ruff" {
				return "/bin/ruff", nil
			}
			return "", os.ErrNotExist
		},
		Exec: func(_ context.Context, _, _ string, _ ...string) ([]byte, []byte, int, error) {
			return []byte(`[{"code":"F401","message":"Unused os import","filename":"tool.py","location":{"row":1},"end_location":{"row":1}}]`), nil, 0, nil
		},
	}

	ag := &Agent{
		args: Args{
			RepoDir:        repo,
			AnalyzerRunner: runner,
			AnalyzerConfig: smortyaml.Default().Reviews.Tools,
		},
		diffs: []model.Diff{
			{NewPath: "tool.py"},
			{NewPath: "/dev/null", IsDeleted: true},
		},
	}

	ag.runStaticAnalyzers(context.Background())
	if len(ag.staticFindings) != 1 || ag.staticFindings[0].RuleID != "F401" {
		t.Fatalf("staticFindings = %+v, want 1 ruff F401 finding", ag.staticFindings)
	}
	if len(ag.AnalyzerReport().Findings) != 1 {
		t.Fatalf("AnalyzerReport findings = %d, want 1", len(ag.AnalyzerReport().Findings))
	}
}
