// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package sarif

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/model"
)

func TestBuildAndMarshalFullSpec(t *testing.T) {
	comments := []model.LlmComment{
		{
			Path:           "./internal/auth/token.go",
			StartLine:      42,
			EndLine:        48,
			Severity:       "critical",
			Category:       "security",
			Content:        "JWT signature is not verified before reading claims.",
			ExistingCode:   "claims := parseUnverified(raw)",
			SuggestionCode: "claims, err := verifyAndParse(raw, pubKey)",
		},
		{
			Path:      `/cmd/smort/main.go`,
			StartLine: 15,
			EndLine:   15,
			Severity:  "high",
			Category:  "bug",
			Content:   "Unchecked nil pointer dereference.",
		},
		{
			Path:      `pkg\cache\store.go`,
			StartLine: 100,
			EndLine:   50, // inverted endLine must be omitted
			Severity:  "medium",
			Category:  "performance",
			Content:   "Avoid O(n^2) scan inside lock.",
		},
		{
			Path:      "internal/auth/helper.go",
			StartLine: 0, // clamped to 1
			EndLine:   0,
			Severity:  "low",
			Category:  "security", // duplicate rule should be deduplicated
			Content:   "Prefer constant-time comparison.",
		},
		{
			Path:      "internal/util/custom.go",
			StartLine: 5,
			EndLine:   0,
			Severity:  "",
			Category:  "API_Rate Limit!",
			Content:   "",
		},
		{
			Path:      "",
			StartLine: 0,
			EndLine:   0,
			Severity:  "info",
			Category:  "",
			Content:   "General repository note.",
		},
	}

	raw, err := Marshal(comments, Options{ToolVersion: "1.2.3"})
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	if !strings.HasSuffix(string(raw), "\n") {
		t.Fatalf("expected trailing newline in marshaled SARIF")
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid SARIF JSON: %v\n%s", err, raw)
	}

	if doc["$schema"] != SchemaURI {
		t.Errorf("$schema = %v, want %q", doc["$schema"], SchemaURI)
	}
	if doc["version"] != Version {
		t.Errorf("version = %v, want %q", doc["version"], Version)
	}

	log := Build(comments, Options{ToolVersion: "1.2.3"})
	if len(log.Runs) != 1 {
		t.Fatalf("runs len = %d, want 1", len(log.Runs))
	}
	run := log.Runs[0]
	driver := run.Tool.Driver
	if driver.Name != DefaultToolName {
		t.Errorf("driver.name = %q, want %q", driver.Name, DefaultToolName)
	}
	if driver.Version != "1.2.3" {
		t.Errorf("driver.version = %q, want 1.2.3", driver.Version)
	}
	if driver.InformationURI != DefaultInformationURI {
		t.Errorf("driver.informationUri = %q, want %q", driver.InformationURI, DefaultInformationURI)
	}

	// 6 comments across 5 distinct categories (security appears twice).
	if len(driver.Rules) != 5 {
		t.Fatalf("deduplicated rules len = %d, want 5: %+v", len(driver.Rules), driver.Rules)
	}
	ruleIDs := make(map[string]Rule, len(driver.Rules))
	for _, r := range driver.Rules {
		if _, dup := ruleIDs[r.ID]; dup {
			t.Errorf("duplicate rule ID %q", r.ID)
		}
		ruleIDs[r.ID] = r
	}
	for _, wantID := range []string{
		"smort/api-rate-limit",
		"smort/bug",
		"smort/other",
		"smort/performance",
		"smort/security",
	} {
		if _, ok := ruleIDs[wantID]; !ok {
			t.Errorf("missing expected rule %q", wantID)
		}
	}
	if ruleIDs["smort/api-rate-limit"].Name != "SmortApiRateLimit" {
		t.Errorf("custom rule name = %q, want SmortApiRateLimit", ruleIDs["smort/api-rate-limit"].Name)
	}

	if len(run.Results) != len(comments) {
		t.Fatalf("results len = %d, want %d", len(run.Results), len(comments))
	}

	// Check result 0: critical security with suggestion.
	r0 := run.Results[0]
	if r0.RuleID != "smort/security" || r0.Level != "error" {
		t.Errorf("r0 rule/level = %q/%q, want smort/security/error", r0.RuleID, r0.Level)
	}
	if !strings.Contains(r0.Message.Text, "JWT signature") || !strings.Contains(r0.Message.Text, "Suggested fix:") || !strings.Contains(r0.Message.Text, "verifyAndParse") {
		t.Errorf("r0 message missing content or suggestion: %q", r0.Message.Text)
	}
	if len(r0.Locations) != 1 {
		t.Fatalf("r0 locations len = %d, want 1", len(r0.Locations))
	}
	pl0 := r0.Locations[0].PhysicalLocation
	if pl0.ArtifactLocation.URI != "internal/auth/token.go" {
		t.Errorf("r0 uri = %q, want internal/auth/token.go", pl0.ArtifactLocation.URI)
	}
	if pl0.Region == nil || pl0.Region.StartLine != 42 || pl0.Region.EndLine != 48 {
		t.Errorf("r0 region = %+v, want 42..48", pl0.Region)
	}
	if fp := r0.PartialFingerprints[PrimaryLocationLineHashKey]; len(fp) != 32 {
		t.Errorf("r0 fingerprint = %q (len %d), want 32-char hex", fp, len(fp))
	}
	if r0.Properties["severity"] != "critical" || r0.Properties["category"] != "security" {
		t.Errorf("r0 properties severity/category = %v/%v", r0.Properties["severity"], r0.Properties["category"])
	}
	if r0.Properties["suggestionCode"] != "claims, err := verifyAndParse(raw, pubKey)" {
		t.Errorf("r0 suggestionCode = %v", r0.Properties["suggestionCode"])
	}
	prompt0, _ := r0.Properties["aiAgentPrompt"].(string)
	if !strings.Contains(prompt0, "internal/auth/token.go") || !strings.Contains(prompt0, "verifyAndParse") {
		t.Errorf("r0 aiAgentPrompt = %q", prompt0)
	}

	// Check result 1: leading slash cleaned, high -> error, no suggestionCode property.
	r1 := run.Results[1]
	if r1.Level != "error" || r1.Locations[0].PhysicalLocation.ArtifactLocation.URI != "cmd/smort/main.go" {
		t.Errorf("r1 unexpected: %+v", r1)
	}
	if _, hasSug := r1.Properties["suggestionCode"]; hasSug {
		t.Errorf("r1 should omit suggestionCode when empty")
	}

	// Check result 2: Windows backslash cleaned, medium -> warning, inverted endLine omitted.
	r2 := run.Results[2]
	if r2.Level != "warning" {
		t.Errorf("r2 level = %q, want warning", r2.Level)
	}
	if r2.Locations[0].PhysicalLocation.ArtifactLocation.URI != "pkg/cache/store.go" {
		t.Errorf("r2 uri = %q, want pkg/cache/store.go", r2.Locations[0].PhysicalLocation.ArtifactLocation.URI)
	}
	if r2.Locations[0].PhysicalLocation.Region.StartLine != 100 || r2.Locations[0].PhysicalLocation.Region.EndLine != 0 {
		t.Errorf("r2 region = %+v, want startLine=100 endLine=0", r2.Locations[0].PhysicalLocation.Region)
	}

	// Check result 3: startLine 0 clamped to 1, low -> note.
	r3 := run.Results[3]
	if r3.Level != "note" || r3.Locations[0].PhysicalLocation.Region.StartLine != 1 {
		t.Errorf("r3 unexpected: %+v", r3)
	}

	// Check result 4: empty content gets default fallback message.
	r4 := run.Results[4]
	if r4.Message.Text != "Code review finding." || r4.Properties["severity"] != "low" {
		t.Errorf("r4 unexpected: msg=%q props=%+v", r4.Message.Text, r4.Properties)
	}

	// Check result 5: empty path omits locations, category defaults to other.
	r5 := run.Results[5]
	if r5.RuleID != "smort/other" || len(r5.Locations) != 0 {
		t.Errorf("r5 unexpected: rule=%q locs=%+v", r5.RuleID, r5.Locations)
	}

	// Every result ruleId must resolve to a rule in driver.rules.
	for i, res := range run.Results {
		if _, ok := ruleIDs[res.RuleID]; !ok {
			t.Errorf("result[%d] ruleId %q not found in driver.rules", i, res.RuleID)
		}
	}
}

func TestBuildEmptyCommentsAndCustomOptions(t *testing.T) {
	raw, err := Marshal(nil, Options{
		ToolName:       "Custom Reviewer",
		ToolVersion:    "9.9.9",
		InformationURI: "https://example.com/tool",
	})
	if err != nil {
		t.Fatalf("Marshal(nil): %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	run := doc["runs"].([]any)[0].(map[string]any)
	results, ok := run["results"].([]any)
	if !ok || len(results) != 0 {
		t.Fatalf("results = %T len=%d, want non-nil empty array", run["results"], len(results))
	}
	driver := run["tool"].(map[string]any)["driver"].(map[string]any)
	rules, ok := driver["rules"].([]any)
	if !ok || len(rules) != 0 {
		t.Fatalf("rules = %T len=%d, want non-nil empty array", driver["rules"], len(rules))
	}
	if driver["name"] != "Custom Reviewer" || driver["informationUri"] != "https://example.com/tool" {
		t.Errorf("driver metadata mismatch: %+v", driver)
	}
}

func TestFingerprintStabilityAndCleanURI(t *testing.T) {
	c1 := model.LlmComment{
		Path:      "./a/b.go",
		StartLine: 10,
		Category:  "bug",
		Content:   "Nil dereference on err.",
	}
	c2 := model.LlmComment{
		Path:      "/a/b.go",
		StartLine: 10,
		Category:  "BUG",
		Content:   "  Nil dereference on err.  ",
	}
	c3 := model.LlmComment{
		Path:      "a/b.go",
		StartLine: 11,
		Category:  "bug",
		Content:   "Nil dereference on err.",
	}

	l1 := Build([]model.LlmComment{c1}, Options{})
	l2 := Build([]model.LlmComment{c2}, Options{})
	l3 := Build([]model.LlmComment{c3}, Options{})

	fp1 := l1.Runs[0].Results[0].PartialFingerprints[PrimaryLocationLineHashKey]
	fp2 := l2.Runs[0].Results[0].PartialFingerprints[PrimaryLocationLineHashKey]
	fp3 := l3.Runs[0].Results[0].PartialFingerprints[PrimaryLocationLineHashKey]

	if fp1 != fp2 {
		t.Errorf("equivalent findings produced different fingerprints: %q vs %q", fp1, fp2)
	}
	if fp1 == fp3 {
		t.Errorf("different line numbers produced colliding fingerprints: %q", fp1)
	}

	uriCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{".", ""},
		{"..", ""},
		{"/", ""},
		{"./", ""},
		{"../secret.go", "secret.go"},
		{"../../nested/a.go", "nested/a.go"},
		{"./a//b/../c.go", "a/c.go"},
		{`.\win\dir\file.go`, "win/dir/file.go"},
	}
	for _, tc := range uriCases {
		if got := cleanArtifactURI(tc.in); got != tc.want {
			t.Errorf("cleanArtifactURI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if got := normalizeCategory("!!!"); got != "other" {
		t.Errorf("normalizeCategory(\"!!!\") = %q, want other", got)
	}
	if got := toPascalSlug("a--b"); got != "AB" {
		t.Errorf("toPascalSlug(\"a--b\") = %q, want AB", got)
	}
}
