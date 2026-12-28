// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmortYAMLBridgeResolvesPathInstructionsAndFilters(t *testing.T) {
	setTestHome(t, t.TempDir())
	repo := t.TempDir()

	// Both .smort.yaml and legacy .smort/rule.json exist; .smort.yaml takes priority.
	if err := os.MkdirAll(filepath.Join(repo, ".smort"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".smort", "rule.json"), []byte(`{
		"rules": [{"path": "**/*.go", "rule": "legacy-go-rule"}]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".smort.yaml"), []byte(`
reviews:
  path_filters:
    - "src/**"
    - "!**/generated/**"
  path_instructions:
    - path: "src/api/**/*.go"
      instructions: "Check auth headers on every handler."
    - path: "src/internal/**/*.go"
      instructions: "Replace built-in Go checklist."
      merge_system_rule: false
`), 0o644); err != nil {
		t.Fatal(err)
	}

	resolver, filter, err := NewResolver(repo, "", ResolverOptions{StrictProjectRules: true})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	if filter == nil || !filter.IsUserExcluded("src/generated/foo.go") || !filter.IsUserIncluded("src/api/auth.go") {
		t.Fatalf("unexpected filter: %+v", filter)
	}

	dr := resolver.(DetailResolver)
	apiDetail := dr.ResolveDetail("src/api/handler.go")
	if apiDetail.Source != "smort.yaml" || apiDetail.Pattern != "src/api/**/*.go" {
		t.Fatalf("apiDetail = %+v, want source=smort.yaml", apiDetail)
	}
	// Default merge_system_rule=true includes both system Go rules and user instructions.
	if !strings.Contains(apiDetail.Rule, "System-Specific Rules") || !strings.Contains(apiDetail.Rule, "Check auth headers") {
		t.Errorf("expected merged rule, got:\n%s", apiDetail.Rule)
	}

	// Explicit merge_system_rule=false replaces the system checklist.
	intRule := resolver.Resolve("src/internal/core.go")
	if intRule != "Replace built-in Go checklist." {
		t.Errorf("internal rule = %q, want exact override", intRule)
	}

	// Unmatched by .smort.yaml falls through to legacy .smort/rule.json.
	legacyDetail := dr.ResolveDetail("cmd/main.go")
	if legacyDetail.Source != "project" || legacyDetail.Rule != "legacy-go-rule" {
		t.Errorf("legacy fallback = %+v, want project/legacy-go-rule", legacyDetail)
	}

	// CanonicalConfig includes smort.yaml entries deterministically.
	cc := resolver.(canonicalConfigurer)
	joined := strings.Join(cc.CanonicalConfig(), "\x00")
	if !strings.Contains(joined, "smort.yaml") || !strings.Contains(joined, "Check auth headers") {
		t.Errorf("CanonicalConfig missing smort.yaml layer: %v", cc.CanonicalConfig())
	}
}
