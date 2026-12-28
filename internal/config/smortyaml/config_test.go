// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package smortyaml

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseStarterYAMLAndDefaults(t *testing.T) {
	cfg, err := Parse([]byte(StarterYAML()))
	if err != nil {
		t.Fatalf("Parse(StarterYAML()) failed: %v", err)
	}
	if cfg.Language != "en-US" {
		t.Errorf("Language = %q, want en-US", cfg.Language)
	}
	if cfg.EffectiveProfile() != ProfileAssertive {
		t.Errorf("EffectiveProfile = %q, want assertive", cfg.EffectiveProfile())
	}
	if !cfg.EffectiveAISlopDetection() {
		t.Error("expected AISlopDetection true by default")
	}
	if !cfg.EffectiveCodeGuidelinesEnabled() || !cfg.EffectiveCodeGuidelinesAutoDetect() {
		t.Error("expected code guidelines enabled and auto_detect true")
	}
	for _, tool := range []string{"ast-grep", "ast_grep", "gitleaks", "semgrep", "golangci-lint", "golangci_lint", "ruff", "eslint", "biome", "shellcheck", "actionlint", "hadolint"} {
		if !cfg.Reviews.Tools.ToolEnabled(tool) {
			t.Errorf("expected tool %q enabled", tool)
		}
	}
	if cfg.Reviews.Tools.ToolEnabled("unknown-tool") {
		t.Error("unknown tool should not be enabled")
	}

	def := Default()
	if err := def.Validate(); err != nil {
		t.Fatalf("Default().Validate() failed: %v", err)
	}
	var nilCfg *Config
	if nilCfg.EffectiveProfile() != ProfileAssertive {
		t.Error("nil Config EffectiveProfile should default to assertive")
	}
	if !nilCfg.EffectiveAISlopDetection() || !nilCfg.EffectiveCodeGuidelinesEnabled() || !nilCfg.EffectiveCodeGuidelinesAutoDetect() {
		t.Error("nil Config accessors should return true defaults")
	}
	if err := nilCfg.Validate(); err != nil {
		t.Errorf("nil Config Validate() = %v, want nil", err)
	}
}

func TestParseEmptyAndComments(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "   \n\t\n"},
		{"comments_only", "# just a comment\n# another\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.raw))
			if err != nil {
				t.Fatalf("Parse(%s): %v", tc.name, err)
			}
			if cfg.EffectiveProfile() != ProfileAssertive {
				t.Errorf("EffectiveProfile = %q, want assertive", cfg.EffectiveProfile())
			}
		})
	}
}

func TestParseRejectsUnknownFieldsAndInvalidValues(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "unknown_top_level_key",
			yaml:    "reivews:\n  profile: chill\n",
			wantErr: "not found",
		},
		{
			name:    "invalid_profile",
			yaml:    "reviews:\n  profile: aggressive\n",
			wantErr: "reviews.profile",
		},
		{
			name:    "invalid_effort",
			yaml:    "reviews:\n  effort: turbo\n",
			wantErr: "reviews.effort",
		},
		{
			name:    "negative_budget",
			yaml:    "reviews:\n  max_tokens_budget: -10\n",
			wantErr: "max_tokens_budget",
		},
		{
			name:    "empty_path_filter",
			yaml:    "reviews:\n  path_filters: [\"!\"]\n",
			wantErr: "path_filters[0]",
		},
		{
			name:    "bad_glob_path_filter",
			yaml:    "reviews:\n  path_filters: [\"[unclosed\"]\n",
			wantErr: "valid glob",
		},
		{
			name:    "empty_path_instruction",
			yaml:    "reviews:\n  path_instructions:\n    - path: \"\"\n      instructions: \"\"\n",
			wantErr: "path_instructions[0].path",
		},
		{
			name:    "bad_glob_path_instruction",
			yaml:    "reviews:\n  path_instructions:\n    - path: \"[bad\"\n      instructions: \"check\"\n",
			wantErr: "valid glob",
		},
		{
			name:    "invalid_custom_check",
			yaml:    "reviews:\n  pre_merge_checks:\n    custom_checks:\n      - name: \"\"\n        instructions: \"\"\n        mode: fatal\n",
			wantErr: "custom_checks[0]",
		},
		{
			name:    "ast_grep_rule_dir_traversal",
			yaml:    "reviews:\n  tools:\n    ast_grep:\n      rule_dirs: [\"\", \"../outside\"]\n",
			wantErr: "rule_dirs",
		},
		{
			name:    "invalid_learnings_scope",
			yaml:    "knowledge_base:\n  learnings:\n    scope: planet\n",
			wantErr: "learnings.scope",
		},
		{
			name:    "invalid_guideline_pattern",
			yaml:    "knowledge_base:\n  code_guidelines:\n    file_patterns: [\"\", \"[broken\"]\n",
			wantErr: "file_patterns",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestSplitPathFiltersAndEffectiveMerge(t *testing.T) {
	inc, exc := SplitPathFilters([]string{"src/**/*.go", "!**/vendor/**", "!", "  ", "!**/*.pb.go"})
	if len(inc) != 1 || inc[0] != "src/**/*.go" {
		t.Errorf("include = %v, want [src/**/*.go]", inc)
	}
	if len(exc) != 2 || exc[0] != "**/vendor/**" || exc[1] != "**/*.pb.go" {
		t.Errorf("exclude = %v, want [**/vendor/** **/*.pb.go]", exc)
	}

	piDefault := PathInstruction{Path: "*.go", Instructions: "check"}
	if !piDefault.EffectiveMergeSystemRule() {
		t.Error("expected EffectiveMergeSystemRule default true")
	}
	piFalse := PathInstruction{Path: "*.go", Instructions: "check", MergeSystemRule: boolPtr(false)}
	if piFalse.EffectiveMergeSystemRule() {
		t.Error("expected EffectiveMergeSystemRule false")
	}
}

func TestDiscoverLoadRepoAndSecurityConfinement(t *testing.T) {
	if p, found, err := Discover(""); err != nil || found || p != "" {
		t.Fatalf("Discover empty = (%q, %v, %v)", p, found, err)
	}
	if cfg, p, err := LoadRepo("", true); err != nil || cfg != nil || p != "" {
		t.Fatalf("LoadRepo empty = (%v, %q, %v)", cfg, p, err)
	}

	repo := t.TempDir()
	if cfg, p, err := LoadRepo(repo, true); err != nil || cfg != nil || p != "" {
		t.Fatalf("LoadRepo missing = (%v, %q, %v)", cfg, p, err)
	}

	// Fallback .smort.yml works when .smort.yaml absent.
	ymlPath := filepath.Join(repo, FallbackFilename)
	if err := os.WriteFile(ymlPath, []byte("reviews:\n  profile: chill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, path, err := LoadRepo(repo, true)
	if err != nil {
		t.Fatalf("LoadRepo(.smort.yml): %v", err)
	}
	if path != ymlPath || cfg.EffectiveProfile() != ProfileChill {
		t.Fatalf("got (%q, %q), want (%q, chill)", path, cfg.EffectiveProfile(), ymlPath)
	}

	// Primary .smort.yaml takes precedence over .smort.yml.
	yamlPath := filepath.Join(repo, PrimaryFilename)
	if err := os.WriteFile(yamlPath, []byte("reviews:\n  profile: assertive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, path, err = LoadRepo(repo, true)
	if err != nil {
		t.Fatalf("LoadRepo(.smort.yaml): %v", err)
	}
	if path != yamlPath || cfg.EffectiveProfile() != ProfileAssertive {
		t.Fatalf("got (%q, %q), want (%q, assertive)", path, cfg.EffectiveProfile(), yamlPath)
	}

	// Symlink escaping repoDir must be rejected in strict mode and ignored in non-strict mode.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "evil.yaml")
	if err := os.WriteFile(outsideFile, []byte("reviews:\n  profile: chill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	escapeRepo := t.TempDir()
	if err := os.Symlink(outsideFile, filepath.Join(escapeRepo, PrimaryFilename)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, _, err := LoadRepo(escapeRepo, true); err == nil || !strings.Contains(err.Error(), "escapes repo dir") {
		t.Fatalf("strict symlink escape error = %v, want escapes repo dir", err)
	}
	if cfg, _, err := LoadRepo(escapeRepo, false); err != nil || cfg != nil {
		t.Fatalf("non-strict symlink escape = (%v, %v), want (nil, nil)", cfg, err)
	}

	// Broken symlink in non-strict mode returns nil; strict mode returns error.
	brokenRepo := t.TempDir()
	if err := os.Symlink(filepath.Join(brokenRepo, "missing.yaml"), filepath.Join(brokenRepo, PrimaryFilename)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, _, err := LoadRepo(brokenRepo, true); err == nil {
		t.Fatal("expected error for broken symlink in strict mode")
	}
	if cfg, _, err := LoadRepo(brokenRepo, false); err != nil || cfg != nil {
		t.Fatalf("non-strict broken symlink = (%v, %v), want (nil, nil)", cfg, err)
	}
}

func TestLoadFileValidationAndSizeLimit(t *testing.T) {
	dir := t.TempDir()
	validPath := filepath.Join(dir, ".smort.yaml")
	if err := os.WriteFile(validPath, []byte(StarterYAML()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(validPath); err != nil {
		t.Fatalf("LoadFile valid: %v", err)
	}
	if _, err := LoadFile(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("LoadFile dir = %v, want not a regular file", err)
	}
	bigPath := filepath.Join(dir, "huge.yaml")
	if err := os.WriteFile(bigPath, make([]byte, maxConfigBytes+10), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(bigPath); err == nil || !strings.Contains(err.Error(), "exceeds max size") {
		t.Fatalf("LoadFile oversized = %v, want exceeds max size", err)
	}
	if _, err := LoadFile(filepath.Join(dir, "nonexistent.yaml")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestMergeLayers(t *testing.T) {
	org := Default()
	org.Reviews.PathFilters = []string{"!**/org-ignored/**"}
	org.Reviews.PathInstructions = []PathInstruction{
		{Path: "**/*.go", Instructions: "org go rule"},
	}
	org.Reviews.AutoReview.BaseBranches = []string{"main"}
	org.Reviews.PreMergeChecks.CustomChecks = []CustomCheck{
		{Name: "Org check", Instructions: "check org policy"},
	}

	repo, err := Parse([]byte(`
language: en-GB
tone_instructions: "Be concise."
reviews:
  profile: chill
  ai_slop_detection: false
  effort: high
  max_tokens_budget: 250000
  auto_review:
    drafts: true
    base_branches: ["main", "release/*"]
    ignore_title_keywords: ["WIP"]
  path_filters:
    - "!dist/**"
  path_instructions:
    - path: "cmd/**/*.go"
      instructions: "repo cmd rule"
      merge_system_rule: false
  pre_merge_checks:
    custom_checks:
      - name: "Repo check"
        instructions: "check migrations"
        mode: error
  tools:
    ast_grep:
      rule_dirs: [".smort/ast-grep"]
    gitleaks:
      enabled: false
chat:
  auto_reply: false
knowledge_base:
  learnings:
    scope: local
  code_guidelines:
    file_patterns: ["docs/CODING.md"]
`))
	if err != nil {
		t.Fatalf("Parse repo: %v", err)
	}

	merged := Merge(org, repo)
	if merged.Language != "en-GB" || merged.ToneInstructions != "Be concise." {
		t.Errorf("top-level merge failed: %+v", merged)
	}
	if merged.EffectiveProfile() != ProfileChill || merged.EffectiveAISlopDetection() {
		t.Errorf("profile/slop merge failed: profile=%q slop=%v", merged.EffectiveProfile(), merged.EffectiveAISlopDetection())
	}
	if merged.Reviews.Effort != "high" || merged.Reviews.MaxTokensBudget != 250000 {
		t.Errorf("effort/budget merge failed: %q / %d", merged.Reviews.Effort, merged.Reviews.MaxTokensBudget)
	}
	if merged.Reviews.Tools.ToolEnabled("gitleaks") {
		t.Error("expected gitleaks disabled after merge")
	}
	if !merged.Reviews.Tools.ToolEnabled("ruff") {
		t.Error("expected ruff inherited as enabled")
	}
	if len(merged.Reviews.PathInstructions) != 2 || merged.Reviews.PathInstructions[0].Path != "cmd/**/*.go" {
		t.Errorf("expected repo path instructions ahead of org: %+v", merged.Reviews.PathInstructions)
	}
	if len(merged.Reviews.PathFilters) != 2 {
		t.Errorf("expected combined path filters, got %v", merged.Reviews.PathFilters)
	}
	if len(merged.Reviews.PreMergeChecks.CustomChecks) != 2 {
		t.Errorf("expected combined custom checks, got %+v", merged.Reviews.PreMergeChecks.CustomChecks)
	}
	if merged.KnowledgeBase.Learnings.Scope != LearningsScopeLocal {
		t.Errorf("learnings scope = %q, want local", merged.KnowledgeBase.Learnings.Scope)
	}
	// Merging nil override returns a deep copy of base.
	copied := Merge(org, nil)
	if copied == org {
		t.Error("Merge(org, nil) should return a copy, not alias org")
	}
	if mergedFromNil := Merge(nil, repo); mergedFromNil.EffectiveProfile() != ProfileChill {
		t.Errorf("Merge(nil, repo) profile = %q, want chill", mergedFromNil.EffectiveProfile())
	}
}

func TestProfileInstructions(t *testing.T) {
	chill := ProfileInstructions(ProfileChill, true, "Stay factual.")
	if !strings.Contains(chill, "Review Profile: Chill") || !strings.Contains(chill, "AI-Generated Code Quality Checks") || !strings.Contains(chill, "Stay factual.") {
		t.Errorf("unexpected chill instructions:\n%s", chill)
	}
	assertive := ProfileInstructions(ProfileAssertive, false, "")
	if !strings.Contains(assertive, "Review Profile: Assertive") || strings.Contains(assertive, "AI-Generated Code Quality Checks") {
		t.Errorf("unexpected assertive instructions:\n%s", assertive)
	}
}

func TestJSONSchemaFileIsValidAndCoversTopLevelKeys(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "..", "schema", "smort.v2.json")
	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read %s: %v", schemaPath, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", schemaPath, err)
	}
	if doc["$id"] != SchemaURL {
		t.Errorf("$id = %v, want %q", doc["$id"], SchemaURL)
	}
	props, ok := doc["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema missing top-level properties")
	}
	for _, key := range []string{"language", "tone_instructions", "reviews", "chat", "knowledge_base"} {
		if _, exists := props[key]; !exists {
			t.Errorf("schema missing top-level key %q", key)
		}
	}
}
