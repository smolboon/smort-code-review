// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package analyzers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
)

// LookPathFunc resolves an executable name on PATH.
type LookPathFunc func(file string) (string, error)

// ExecFunc invokes an external analyzer binary and returns stdout, stderr, exit code, and error.
type ExecFunc func(ctx context.Context, dir, bin string, args ...string) (stdout, stderr []byte, exitCode int, err error)

// RunRequest carries inputs for a single analyzer invocation.
type RunRequest struct {
	RepoDir      string
	ChangedFiles []string
	Binary       string
	Config       smortyaml.ToolsConfig
	Exec         ExecFunc
}

// Analyzer defines a deterministic static analysis integration.
type Analyzer interface {
	Name() string
	Detect(lookPath LookPathFunc) (string, bool)
	MatchesFiles(files []string) []string
	Run(ctx context.Context, req RunRequest) ([]Finding, error)
}

// DefaultExec runs a subprocess directly without a shell, returning the exit code
// separately so linters that exit non-zero on findings are parsed cleanly.
func DefaultExec(ctx context.Context, dir, bin string, args ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), stderr.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.Bytes(), stderr.Bytes(), exitErr.ExitCode(), nil
	}
	return stdout.Bytes(), stderr.Bytes(), -1, err
}

// DefaultAnalyzers returns Smort's built-in deterministic static analyzers.
func DefaultAnalyzers() []Analyzer {
	return []Analyzer{
		astGrepAnalyzer{},
		gitleaksAnalyzer{},
		semgrepAnalyzer{},
		golangciLintAnalyzer{},
		ruffAnalyzer{},
		eslintAnalyzer{},
		biomeAnalyzer{},
		shellcheckAnalyzer{},
		actionlintAnalyzer{},
		hadolintAnalyzer{},
	}
}

func filterByExt(files []string, exts ...string) []string {
	set := make(map[string]struct{}, len(exts))
	for _, e := range exts {
		set[strings.ToLower(e)] = struct{}{}
	}
	var out []string
	for _, f := range files {
		if _, ok := set[strings.ToLower(filepath.Ext(f))]; ok {
			out = append(out, f)
		}
	}
	return out
}

func uniqueDirs(files []string) []string {
	seen := make(map[string]struct{}, len(files))
	var out []string
	for _, f := range files {
		dir := filepath.ToSlash(filepath.Dir(f))
		if dir == "." {
			dir = "./"
		} else {
			dir = "./" + dir
		}
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		out = append(out, dir)
	}
	slices.Sort(out)
	return out
}

func detectFirst(lookPath LookPathFunc, names ...string) (string, bool) {
	for _, name := range names {
		if path, err := lookPath(name); err == nil && path != "" {
			return path, true
		}
	}
	return "", false
}

// --- 1. ast-grep ---

type astGrepAnalyzer struct{}

func (astGrepAnalyzer) Name() string { return "ast-grep" }
func (astGrepAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "ast-grep", "sg")
}
func (astGrepAnalyzer) MatchesFiles(files []string) []string { return append([]string(nil), files...) }

type astGrepMatch struct {
	File        string `json:"file"`
	RuleID      string `json:"ruleId"`
	Severity    string `json:"severity"`
	Message     string `json:"message"`
	Replacement string `json:"replacement"`
	Range       struct {
		Start struct {
			Line int `json:"line"`
		} `json:"start"`
		End struct {
			Line int `json:"line"`
		} `json:"end"`
	} `json:"range"`
}

func (astGrepAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	hasConfig := fileExists(filepath.Join(req.RepoDir, "sgconfig.yml")) ||
		fileExists(filepath.Join(req.RepoDir, "sgconfig.yaml"))

	var ruleFiles []string
	for _, dir := range req.Config.AstGrep.RuleDirs {
		absDir := filepath.Join(req.RepoDir, filepath.FromSlash(dir))
		entries, err := os.ReadDir(absDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext == ".yml" || ext == ".yaml" {
				ruleFiles = append(ruleFiles, filepath.ToSlash(filepath.Join(dir, e.Name())))
			}
		}
	}
	if !hasConfig && len(ruleFiles) == 0 {
		return nil, nil
	}

	args := []string{"scan", "--json=compact"}
	if !hasConfig {
		for _, rf := range ruleFiles {
			args = append(args, "--rule", rf)
		}
	}
	args = append(args, req.ChangedFiles...)

	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code != 0 && code != 1 {
			return nil, fmt.Errorf("ast-grep exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var matches []astGrepMatch
	if err := json.Unmarshal(trimmed, &matches); err != nil {
		return nil, fmt.Errorf("parse ast-grep json: %w", err)
	}
	findings := make([]Finding, 0, len(matches))
	for _, m := range matches {
		p := NormalizePath(req.RepoDir, m.File)
		if p == "" {
			continue
		}
		findings = append(findings, Finding{
			Analyzer:   "ast-grep",
			RuleID:     m.RuleID,
			Severity:   mapGenericSeverity(m.Severity),
			Category:   "maintainability",
			Path:       p,
			StartLine:  m.Range.Start.Line + 1,
			EndLine:    m.Range.End.Line + 1,
			Message:    m.Message,
			Suggestion: m.Replacement,
		})
	}
	return findings, nil
}

// --- 2. gitleaks ---

type gitleaksAnalyzer struct{}

func (gitleaksAnalyzer) Name() string { return "gitleaks" }
func (gitleaksAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "gitleaks")
}
func (gitleaksAnalyzer) MatchesFiles(files []string) []string { return append([]string(nil), files...) }

type gitleaksFinding struct {
	RuleID      string `json:"RuleID"`
	Description string `json:"Description"`
	File        string `json:"File"`
	StartLine   int    `json:"StartLine"`
	EndLine     int    `json:"EndLine"`
}

func (gitleaksAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := []string{"detect", "--no-git", "--source", ".", "--report-format", "json", "--report-path", "-", "--exit-code", "0", "--redact"}
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		if code != 0 && code != 1 {
			return nil, fmt.Errorf("gitleaks exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var raw []gitleaksFinding
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, fmt.Errorf("parse gitleaks json: %w", err)
	}
	findings := make([]Finding, 0, len(raw))
	for _, g := range raw {
		p := NormalizePath(req.RepoDir, g.File)
		if p == "" {
			continue
		}
		// Never copy raw secret values into findings or prompt context.
		msg := strings.TrimSpace(g.Description)
		if msg == "" {
			msg = "Potential hardcoded secret detected"
		}
		findings = append(findings, Finding{
			Analyzer:  "gitleaks",
			RuleID:    g.RuleID,
			Severity:  "critical",
			Category:  "security",
			Path:      p,
			StartLine: g.StartLine,
			EndLine:   g.EndLine,
			Message:   msg,
		})
	}
	return findings, nil
}

// --- 3. semgrep ---

type semgrepAnalyzer struct{}

func (semgrepAnalyzer) Name() string { return "semgrep" }
func (semgrepAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "semgrep")
}
func (semgrepAnalyzer) MatchesFiles(files []string) []string { return append([]string(nil), files...) }

type semgrepOutput struct {
	Results []struct {
		CheckID string `json:"check_id"`
		Path    string `json:"path"`
		Start   struct {
			Line int `json:"line"`
		} `json:"start"`
		End struct {
			Line int `json:"line"`
		} `json:"end"`
		Extra struct {
			Message  string `json:"message"`
			Severity string `json:"severity"`
			Fix      string `json:"fix"`
		} `json:"extra"`
	} `json:"results"`
}

func (semgrepAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := append([]string{"scan", "--json", "--quiet", "--metrics=off"}, req.ChangedFiles...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code != 0 && code != 1 {
			return nil, fmt.Errorf("semgrep exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var out semgrepOutput
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, fmt.Errorf("parse semgrep json: %w", err)
	}
	findings := make([]Finding, 0, len(out.Results))
	for _, r := range out.Results {
		p := NormalizePath(req.RepoDir, r.Path)
		if p == "" {
			continue
		}
		cat := "bug"
		if strings.Contains(strings.ToLower(r.CheckID), "security") {
			cat = "security"
		}
		findings = append(findings, Finding{
			Analyzer:   "semgrep",
			RuleID:     r.CheckID,
			Severity:   mapGenericSeverity(r.Extra.Severity),
			Category:   cat,
			Path:       p,
			StartLine:  r.Start.Line,
			EndLine:    r.End.Line,
			Message:    r.Extra.Message,
			Suggestion: r.Extra.Fix,
		})
	}
	return findings, nil
}

// --- 4. golangci-lint ---

type golangciLintAnalyzer struct{}

func (golangciLintAnalyzer) Name() string { return "golangci-lint" }
func (golangciLintAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "golangci-lint")
}
func (golangciLintAnalyzer) MatchesFiles(files []string) []string { return filterByExt(files, ".go") }

type golangciOutput struct {
	Issues []struct {
		FromLinter string `json:"FromLinter"`
		Text       string `json:"Text"`
		Severity   string `json:"Severity"`
		Pos        struct {
			Filename string `json:"Filename"`
			Line     int    `json:"Line"`
		} `json:"Pos"`
	} `json:"Issues"`
}

func (golangciLintAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	dirs := uniqueDirs(req.ChangedFiles)
	args := append([]string{"run", "--output.json.path", "stdout", "--issues-exit-code", "0"}, dirs...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code != 0 && code != 1 {
			return nil, fmt.Errorf("golangci-lint exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var out golangciOutput
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, fmt.Errorf("parse golangci-lint json: %w", err)
	}
	findings := make([]Finding, 0, len(out.Issues))
	for _, issue := range out.Issues {
		p := NormalizePath(req.RepoDir, issue.Pos.Filename)
		if p == "" {
			continue
		}
		findings = append(findings, Finding{
			Analyzer:  "golangci-lint",
			RuleID:    issue.FromLinter,
			Severity:  mapGenericSeverity(issue.Severity),
			Category:  "bug",
			Path:      p,
			StartLine: issue.Pos.Line,
			Message:   issue.Text,
		})
	}
	return findings, nil
}

// --- 5. ruff ---

type ruffAnalyzer struct{}

func (ruffAnalyzer) Name() string { return "ruff" }
func (ruffAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "ruff")
}
func (ruffAnalyzer) MatchesFiles(files []string) []string {
	return filterByExt(files, ".py", ".pyi")
}

type ruffDiagnostic struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Filename string `json:"filename"`
	Location struct {
		Row int `json:"row"`
	} `json:"location"`
	EndLocation struct {
		Row int `json:"row"`
	} `json:"end_location"`
}

func (ruffAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := append([]string{"check", "--output-format", "json", "--exit-zero"}, req.ChangedFiles...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code != 0 {
			return nil, fmt.Errorf("ruff exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var diags []ruffDiagnostic
	if err := json.Unmarshal(trimmed, &diags); err != nil {
		return nil, fmt.Errorf("parse ruff json: %w", err)
	}
	findings := make([]Finding, 0, len(diags))
	for _, d := range diags {
		p := NormalizePath(req.RepoDir, d.Filename)
		if p == "" {
			continue
		}
		cat := "maintainability"
		if strings.HasPrefix(d.Code, "S") {
			cat = "security"
		} else if strings.HasPrefix(d.Code, "F") || strings.HasPrefix(d.Code, "B") {
			cat = "bug"
		}
		findings = append(findings, Finding{
			Analyzer:  "ruff",
			RuleID:    d.Code,
			Severity:  "medium",
			Category:  cat,
			Path:      p,
			StartLine: d.Location.Row,
			EndLine:   d.EndLocation.Row,
			Message:   d.Message,
		})
	}
	return findings, nil
}

// --- 6. eslint ---

type eslintAnalyzer struct{}

func (eslintAnalyzer) Name() string { return "eslint" }
func (eslintAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "eslint")
}
func (eslintAnalyzer) MatchesFiles(files []string) []string {
	return filterByExt(files, ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts")
}

type eslintFileResult struct {
	FilePath string `json:"filePath"`
	Messages []struct {
		RuleID   string `json:"ruleId"`
		Severity int    `json:"severity"` // 1=warn, 2=error
		Message  string `json:"message"`
		Line     int    `json:"line"`
		EndLine  int    `json:"endLine"`
	} `json:"messages"`
}

func (eslintAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := append([]string{"--format", "json"}, req.ChangedFiles...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code > 1 {
			return nil, fmt.Errorf("eslint exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var results []eslintFileResult
	if err := json.Unmarshal(trimmed, &results); err != nil {
		return nil, fmt.Errorf("parse eslint json: %w", err)
	}
	var findings []Finding
	for _, r := range results {
		p := NormalizePath(req.RepoDir, r.FilePath)
		if p == "" {
			continue
		}
		for _, m := range r.Messages {
			sev := "low"
			if m.Severity >= 2 {
				sev = "high"
			}
			findings = append(findings, Finding{
				Analyzer:  "eslint",
				RuleID:    m.RuleID,
				Severity:  sev,
				Category:  "maintainability",
				Path:      p,
				StartLine: m.Line,
				EndLine:   m.EndLine,
				Message:   m.Message,
			})
		}
	}
	return findings, nil
}

// --- 7. biome ---

type biomeAnalyzer struct{}

func (biomeAnalyzer) Name() string { return "biome" }
func (biomeAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "biome")
}
func (biomeAnalyzer) MatchesFiles(files []string) []string {
	return filterByExt(files, ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".json", ".jsonc", ".css")
}

type biomeOutput struct {
	Diagnostics []struct {
		Category    string `json:"category"`
		Severity    string `json:"severity"`
		Description string `json:"description"`
		Location    struct {
			Path struct {
				File string `json:"file"`
			} `json:"path"`
		} `json:"location"`
	} `json:"diagnostics"`
}

func (biomeAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := append([]string{"check", "--reporter=json"}, req.ChangedFiles...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code != 0 && code != 1 {
			return nil, fmt.Errorf("biome exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var out biomeOutput
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, fmt.Errorf("parse biome json: %w", err)
	}
	findings := make([]Finding, 0, len(out.Diagnostics))
	for _, d := range out.Diagnostics {
		p := NormalizePath(req.RepoDir, d.Location.Path.File)
		if p == "" {
			continue
		}
		findings = append(findings, Finding{
			Analyzer:  "biome",
			RuleID:    d.Category,
			Severity:  mapGenericSeverity(d.Severity),
			Category:  "maintainability",
			Path:      p,
			StartLine: 1,
			Message:   d.Description,
		})
	}
	return findings, nil
}

// --- 8. shellcheck ---

type shellcheckAnalyzer struct{}

func (shellcheckAnalyzer) Name() string { return "shellcheck" }
func (shellcheckAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "shellcheck")
}
func (shellcheckAnalyzer) MatchesFiles(files []string) []string {
	return filterByExt(files, ".sh", ".bash", ".ksh", ".dash")
}

type shellcheckOutput struct {
	Comments []struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		EndLine int    `json:"endLine"`
		Level   string `json:"level"`
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"comments"`
}

func (shellcheckAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := append([]string{"-f", "json1"}, req.ChangedFiles...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code > 1 {
			return nil, fmt.Errorf("shellcheck exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var out shellcheckOutput
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, fmt.Errorf("parse shellcheck json: %w", err)
	}
	findings := make([]Finding, 0, len(out.Comments))
	for _, c := range out.Comments {
		p := NormalizePath(req.RepoDir, c.File)
		if p == "" {
			continue
		}
		findings = append(findings, Finding{
			Analyzer:  "shellcheck",
			RuleID:    fmt.Sprintf("SC%d", c.Code),
			Severity:  mapGenericSeverity(c.Level),
			Category:  "bug",
			Path:      p,
			StartLine: c.Line,
			EndLine:   c.EndLine,
			Message:   c.Message,
		})
	}
	return findings, nil
}

// --- 9. actionlint ---

type actionlintAnalyzer struct{}

func (actionlintAnalyzer) Name() string { return "actionlint" }
func (actionlintAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "actionlint")
}
func (actionlintAnalyzer) MatchesFiles(files []string) []string {
	var out []string
	for _, f := range files {
		slash := strings.ToLower(filepath.ToSlash(f))
		if strings.HasPrefix(slash, ".github/workflows/") &&
			(strings.HasSuffix(slash, ".yml") || strings.HasSuffix(slash, ".yaml")) {
			out = append(out, f)
		}
	}
	return out
}

type actionlintItem struct {
	Filepath string `json:"filepath"`
	Line     int    `json:"line"`
	Kind     string `json:"kind"`
	Message  string `json:"message"`
}

func (actionlintAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := append([]string{"-format", "{{json .}}"}, req.ChangedFiles...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		if code > 1 {
			return nil, fmt.Errorf("actionlint exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var items []actionlintItem
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, fmt.Errorf("parse actionlint json: %w", err)
	}
	findings := make([]Finding, 0, len(items))
	for _, item := range items {
		p := NormalizePath(req.RepoDir, item.Filepath)
		if p == "" {
			continue
		}
		findings = append(findings, Finding{
			Analyzer:  "actionlint",
			RuleID:    item.Kind,
			Severity:  "high",
			Category:  "bug",
			Path:      p,
			StartLine: item.Line,
			Message:   item.Message,
		})
	}
	return findings, nil
}

// --- 10. hadolint ---

type hadolintAnalyzer struct{}

func (hadolintAnalyzer) Name() string { return "hadolint" }
func (hadolintAnalyzer) Detect(lookPath LookPathFunc) (string, bool) {
	return detectFirst(lookPath, "hadolint")
}
func (hadolintAnalyzer) MatchesFiles(files []string) []string {
	var out []string
	for _, f := range files {
		base := strings.ToLower(filepath.Base(f))
		if base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") || strings.HasSuffix(base, ".dockerfile") {
			out = append(out, f)
		}
	}
	return out
}

type hadolintItem struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Code    string `json:"code"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

func (hadolintAnalyzer) Run(ctx context.Context, req RunRequest) ([]Finding, error) {
	args := append([]string{"-f", "json"}, req.ChangedFiles...)
	stdout, stderr, code, err := req.Exec(ctx, req.RepoDir, req.Binary, args...)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		if code > 1 {
			return nil, fmt.Errorf("hadolint exited %d: %s", code, strings.TrimSpace(string(stderr)))
		}
		return nil, nil
	}
	var items []hadolintItem
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, fmt.Errorf("parse hadolint json: %w", err)
	}
	findings := make([]Finding, 0, len(items))
	for _, item := range items {
		p := NormalizePath(req.RepoDir, item.File)
		if p == "" {
			continue
		}
		findings = append(findings, Finding{
			Analyzer:  "hadolint",
			RuleID:    item.Code,
			Severity:  mapGenericSeverity(item.Level),
			Category:  "maintainability",
			Path:      p,
			StartLine: item.Line,
			Message:   item.Message,
		})
	}
	return findings, nil
}

func mapGenericSeverity(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "critical":
		return "critical"
	case "error", "high", "fatal":
		return "high"
	case "warning", "warn", "medium":
		return "medium"
	case "info", "style", "hint", "low", "note":
		return "low"
	default:
		return "medium"
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
