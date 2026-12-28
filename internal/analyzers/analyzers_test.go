// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package analyzers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
)

func fakeLookPath(available ...string) LookPathFunc {
	set := make(map[string]bool, len(available))
	for _, a := range available {
		set[a] = true
	}
	return func(file string) (string, error) {
		if set[file] {
			return "/usr/local/bin/" + file, nil
		}
		return "", errors.New("not found")
	}
}

func TestAllBuiltinAnalyzersParsingAndScoping(t *testing.T) {
	repo := t.TempDir()
	// Create ast-grep rule dir so ast-grep invokes.
	ruleDir := filepath.Join(repo, ".smort", "ast-grep-rules")
	if err := os.MkdirAll(ruleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ruleDir, "no-eval.yml"), []byte("id: no-eval\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changed := []string{
		"main.go",
		"app.py",
		"web/app.ts",
		"scripts/deploy.sh",
		".github/workflows/ci.yml",
		"Dockerfile",
	}

	fakeExec := func(_ context.Context, dir, bin string, args ...string) ([]byte, []byte, int, error) {
		base := filepath.Base(bin)
		switch base {
		case "ast-grep":
			return []byte(`[{"file":"web/app.ts","ruleId":"no-eval","severity":"error","message":"Avoid eval","replacement":"safeParse()","range":{"start":{"line":4},"end":{"line":4}}}]`), nil, 0, nil
		case "gitleaks":
			return []byte(`[{"RuleID":"aws-key","Description":"AWS key exposed","File":"main.go","StartLine":12,"EndLine":12,"Secret":"AKIA-DO-NOT-LEAK"},{"RuleID":"ignored","Description":"Untouched file","File":"other.go","StartLine":1,"EndLine":1}]`), nil, 1, nil
		case "semgrep":
			return []byte(`{"results":[{"check_id":"go.security.sqli","path":"main.go","start":{"line":20},"end":{"line":21},"extra":{"message":"SQL injection","severity":"ERROR","fix":"db.Query(q, arg)"}}]}`), nil, 0, nil
		case "golangci-lint":
			return []byte(`{"Issues":[{"FromLinter":"errcheck","Text":"Error return value is not checked","Severity":"warning","Pos":{"Filename":"main.go","Line":8}}]}`), nil, 0, nil
		case "ruff":
			return []byte(`[{"code":"S105","message":"Hardcoded password","filename":"app.py","location":{"row":3},"end_location":{"row":3}},{"code":"F401","message":"Unused import","filename":"app.py","location":{"row":1},"end_location":{"row":1}}]`), nil, 0, nil
		case "eslint":
			return []byte(`[{"filePath":"` + filepath.ToSlash(filepath.Join(dir, "web/app.ts")) + `","messages":[{"ruleId":"no-unused-vars","severity":2,"message":"x is unused","line":9,"endLine":9},{"ruleId":"prefer-const","severity":1,"message":"use const","line":2,"endLine":2}]}]`), nil, 1, nil
		case "biome":
			return []byte(`{"diagnostics":[{"category":"lint/suspicious/noDebugger","severity":"error","description":"Unexpected debugger statement","location":{"path":{"file":"web/app.ts"}}}]}`), nil, 1, nil
		case "shellcheck":
			return []byte(`{"comments":[{"file":"scripts/deploy.sh","line":7,"endLine":7,"level":"warning","code":2086,"message":"Double quote to prevent globbing"}]}`), nil, 1, nil
		case "actionlint":
			return []byte(`[{"filepath":".github/workflows/ci.yml","line":14,"kind":"expression","message":"unknown variable"}]`), nil, 1, nil
		case "hadolint":
			return []byte(`[{"file":"Dockerfile","line":3,"code":"DL3008","level":"warning","message":"Pin versions in apt-get install"}]`), nil, 1, nil
		default:
			return nil, nil, 0, nil
		}
	}

	cfg := smortyaml.Default().Reviews.Tools
	cfg.AstGrep.RuleDirs = []string{".smort/ast-grep-rules"}

	runner := &Runner{
		Analyzers: DefaultAnalyzers(),
		LookPath: fakeLookPath(
			"ast-grep", "gitleaks", "semgrep", "golangci-lint",
			"ruff", "eslint", "biome", "shellcheck", "actionlint", "hadolint",
		),
		Exec:           fakeExec,
		MaxConcurrency: 4,
	}

	report := runner.Run(context.Background(), repo, changed, cfg)
	if len(report.Statuses) != 10 {
		t.Fatalf("statuses = %d, want 10", len(report.Statuses))
	}
	for _, st := range report.Statuses {
		if st.State != "ran" {
			t.Errorf("analyzer %s state = %q (%s), want ran", st.Name, st.State, st.Reason)
		}
	}
	// Expect 12 scoped findings (other.go from gitleaks filtered out).
	if len(report.Findings) != 12 {
		t.Fatalf("findings count = %d, want 12: %+v", len(report.Findings), report.Findings)
	}

	// Verify ForPaths + FormatPromptContext and no raw secret leak.
	mainFindings := report.ForPaths([]string{"main.go"})
	if len(mainFindings) != 3 {
		t.Fatalf("main.go findings = %d, want 3", len(mainFindings))
	}
	prompt := FormatPromptContext(mainFindings, 0)
	if !strings.Contains(prompt, "<static_analysis_findings>") || !strings.Contains(prompt, "AWS key exposed") || !strings.Contains(prompt, "db.Query(q, arg)") {
		t.Errorf("unexpected prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, "AKIA-DO-NOT-LEAK") {
		t.Fatal("raw secret leaked into prompt context")
	}

	// Prompt budget truncation works deterministically.
	truncated := FormatPromptContext(report.Findings, 300)
	if !strings.Contains(truncated, "omitted due to prompt budget") {
		t.Errorf("expected truncation note:\n%s", truncated)
	}
}

func TestRunnerSkipsDisabledMissingAndIsolatesErrors(t *testing.T) {
	repo := t.TempDir()
	cfg := smortyaml.Default().Reviews.Tools
	disabled := false
	cfg.Ruff.Enabled = &disabled

	runner := &Runner{
		Analyzers: []Analyzer{ruffAnalyzer{}, golangciLintAnalyzer{}, shellcheckAnalyzer{}},
		LookPath:  fakeLookPath("golangci-lint"),
		Exec: func(_ context.Context, _, _ string, _ ...string) ([]byte, []byte, int, error) {
			return nil, []byte("boom"), 2, nil
		},
	}

	report := runner.Run(context.Background(), repo, []string{"a.go", "b.py", "c.sh"}, cfg)
	if len(report.Statuses) != 3 {
		t.Fatalf("got %d statuses, want 3", len(report.Statuses))
	}
	if report.Statuses[0].State != "skipped" || !strings.Contains(report.Statuses[0].Reason, "disabled") {
		t.Errorf("ruff status = %+v, want disabled skip", report.Statuses[0])
	}
	if report.Statuses[1].State != "failed" || !strings.Contains(report.Statuses[1].Reason, "boom") {
		t.Errorf("golangci-lint status = %+v, want failed", report.Statuses[1])
	}
	if report.Statuses[2].State != "skipped" || !strings.Contains(report.Statuses[2].Reason, "PATH") {
		t.Errorf("shellcheck status = %+v, want missing binary skip", report.Statuses[2])
	}
}

func TestNormalizePathAndDefaultRunnerEdgeCases(t *testing.T) {
	repo := t.TempDir()
	if got := NormalizePath(repo, filepath.Join(repo, "sub", "file.go")); got != "sub/file.go" {
		t.Errorf("NormalizePath abs = %q, want sub/file.go", got)
	}
	if got := NormalizePath(repo, "./a/b.go"); got != "a/b.go" {
		t.Errorf("NormalizePath rel = %q, want a/b.go", got)
	}
	if got := NormalizePath(repo, "../outside.go"); got != "" {
		t.Errorf("NormalizePath traversal = %q, want empty", got)
	}
	if got := NormalizePath(repo, ""); got != "" {
		t.Errorf("NormalizePath empty = %q, want empty", got)
	}

	var nilRunner *Runner
	if rep := nilRunner.Run(context.Background(), repo, []string{"a.go"}, smortyaml.ToolsConfig{}); len(rep.Findings) != 0 {
		t.Error("nil Runner should return empty Report")
	}
	def := NewDefaultRunner()
	if len(def.Analyzers) != 10 {
		t.Errorf("DefaultRunner analyzers = %d, want 10", len(def.Analyzers))
	}
	if FormatPromptContext(nil, 0) != "" {
		t.Error("FormatPromptContext(nil) should be empty")
	}

	// Verify DefaultExec executes a real simple command cleanly and handles non-zero exits.
	out, _, code, err := DefaultExec(context.Background(), repo, "sh", "-c", "printf ok")
	if err != nil || code != 0 || string(out) != "ok" {
		t.Fatalf("DefaultExec ok = (%q, %d, %v)", out, code, err)
	}
	_, _, code, err = DefaultExec(context.Background(), repo, "sh", "-c", "exit 3")
	if err != nil || code != 3 {
		t.Fatalf("DefaultExec exit 3 = (%d, %v)", code, err)
	}
	_, _, code, err = DefaultExec(context.Background(), repo, "nonexistent-binary-smort-xyz")
	if err == nil || code != -1 {
		t.Fatalf("DefaultExec missing = (%d, %v)", code, err)
	}
}

func TestSeverityMappingAndDeduplication(t *testing.T) {
	for input, want := range map[string]string{
		"CRITICAL": "critical",
		"error":    "high",
		"WARNING":  "medium",
		"style":    "low",
		"other":    "medium",
	} {
		if got := mapGenericSeverity(input); got != want {
			t.Errorf("mapGenericSeverity(%q) = %q, want %q", input, got, want)
		}
	}

	dup := Finding{Analyzer: "ruff", RuleID: "F401", Path: "a.py", StartLine: 0, Message: "unused"}
	res := sortAndDedupeFindings([]Finding{
		dup,
		dup,
		{Analyzer: "gitleaks", RuleID: "k", Severity: "critical", Path: "a.py", StartLine: 1, Message: "secret"},
	})
	if len(res) != 2 {
		t.Fatalf("dedup len = %d, want 2", len(res))
	}
	if res[0].Severity != "critical" {
		t.Errorf("expected critical finding sorted first, got %+v", res[0])
	}
}
