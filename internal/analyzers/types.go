// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package analyzers executes deterministic static analysis tools (ast-grep,
// gitleaks, semgrep, and language linters) and normalizes their output so the
// LLM review agent can deduplicate, verify, and attach commitable fixes.
package analyzers

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Finding is a normalized static analysis diagnostic scoped to a repository file.
type Finding struct {
	Analyzer    string `json:"analyzer"`
	RuleID      string `json:"rule_id,omitempty"`
	Severity    string `json:"severity"` // critical | high | medium | low | info
	Category    string `json:"category"` // security | bug | performance | maintainability | style | other
	Path        string `json:"path"`     // repo-relative POSIX path
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line,omitempty"`
	Message     string `json:"message"`
	Suggestion  string `json:"suggestion,omitempty"`
	Fingerprint string `json:"fingerprint"`
}

// AnalyzerStatus records the execution outcome of one static analyzer.
type AnalyzerStatus struct {
	Name          string `json:"name"`
	State         string `json:"state"` // ran | skipped | failed
	FindingsCount int    `json:"findings_count"`
	DurationMs    int64  `json:"duration_ms,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// Report bundles normalized findings and per-analyzer diagnostics from a run.
type Report struct {
	Findings []Finding        `json:"findings,omitempty"`
	Statuses []AnalyzerStatus `json:"statuses,omitempty"`
}

// ForPaths returns the subset of findings whose Path matches one of targetPaths.
func (r Report) ForPaths(targetPaths []string) []Finding {
	if len(r.Findings) == 0 || len(targetPaths) == 0 {
		return nil
	}
	want := make(map[string]struct{}, len(targetPaths))
	for _, p := range targetPaths {
		want[filepath.ToSlash(p)] = struct{}{}
	}
	var out []Finding
	for _, f := range r.Findings {
		if _, ok := want[f.Path]; ok {
			out = append(out, f)
		}
	}
	return out
}

const defaultPromptMaxBytes = 16 * 1024

// FormatPromptContext renders static analyzer findings into a deterministic XML
// block for injection into the LLM review prompt. Findings are truncated cleanly
// at maxBytes (default 16 KiB) with a summary note if more exist.
func FormatPromptContext(findings []Finding, maxBytes int) string {
	if len(findings) == 0 {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = defaultPromptMaxBytes
	}
	var sb strings.Builder
	sb.WriteString("<static_analysis_findings>\n")
	sb.WriteString("Verified deterministic static analyzer findings on files in this review group.\n")
	sb.WriteString("Inspect the diff and surrounding code to confirm each issue, suppress false positives, avoid duplicate comments, and provide concrete fixes.\n")

	included := 0
	for _, f := range findings {
		entry := formatFindingXML(f)
		if included > 0 && sb.Len()+len(entry)+80 > maxBytes {
			fmt.Fprintf(&sb, "\n<!-- %d additional static analysis finding(s) omitted due to prompt budget -->", len(findings)-included)
			break
		}
		sb.WriteString("\n")
		sb.WriteString(entry)
		included++
	}
	sb.WriteString("\n</static_analysis_findings>")
	return sb.String()
}

func formatFindingXML(f Finding) string {
	lineSpec := fmt.Sprintf("%d", f.StartLine)
	if f.EndLine > f.StartLine {
		lineSpec = fmt.Sprintf("%d-%d", f.StartLine, f.EndLine)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "<finding analyzer=%q rule=%q severity=%q category=%q path=%q lines=%q>\n",
		f.Analyzer, f.RuleID, f.Severity, f.Category, f.Path, lineSpec)
	sb.WriteString(strings.TrimSpace(f.Message))
	if sug := strings.TrimSpace(f.Suggestion); sug != "" {
		sb.WriteString("\nSuggested replacement:\n")
		sb.WriteString(sug)
	}
	sb.WriteString("\n</finding>")
	return sb.String()
}

// ComputeFingerprint produces a stable identifier for deduplication.
func ComputeFingerprint(f Finding) string {
	h := sha256.New()
	for _, part := range []string{
		f.Analyzer,
		f.RuleID,
		f.Path,
		fmt.Sprintf("%d", f.StartLine),
		strings.TrimSpace(f.Message),
	} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// NormalizePath converts a tool-reported file path to a clean repo-relative
// POSIX path. Returns "" if rawPath escapes repoDir or is empty.
func NormalizePath(repoDir, rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if filepath.IsAbs(cleaned) && repoDir != "" {
		rel, err := filepath.Rel(repoDir, cleaned)
		if err != nil {
			// Also compare against canonical repoDir in case macOS /var -> /private/var differs.
			if canonRepo, cerr := filepath.EvalSymlinks(repoDir); cerr == nil {
				if canonPath, perr := filepath.EvalSymlinks(cleaned); perr == nil {
					rel, err = filepath.Rel(canonRepo, canonPath)
				}
			}
		}
		if err != nil {
			return ""
		}
		cleaned = rel
	}
	slash := filepath.ToSlash(cleaned)
	slash = strings.TrimPrefix(slash, "./")
	if slash == "." || slash == ".." || strings.HasPrefix(slash, "../") || strings.HasPrefix(slash, "/") {
		return ""
	}
	return slash
}

func severityRank(sev string) int {
	switch strings.ToLower(sev) {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

func sortAndDedupeFindings(findings []Finding) []Finding {
	if len(findings) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(findings))
	out := make([]Finding, 0, len(findings))
	for _, f := range findings {
		if f.StartLine < 1 {
			f.StartLine = 1
		}
		if f.EndLine < f.StartLine {
			f.EndLine = f.StartLine
		}
		if f.Severity == "" {
			f.Severity = "medium"
		}
		if f.Category == "" {
			f.Category = "other"
		}
		if f.Fingerprint == "" {
			f.Fingerprint = ComputeFingerprint(f)
		}
		if _, dup := seen[f.Fingerprint]; dup {
			continue
		}
		seen[f.Fingerprint] = struct{}{}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Finding) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if a.StartLine != b.StartLine {
			if a.StartLine < b.StartLine {
				return -1
			}
			return 1
		}
		if ra, rb := severityRank(a.Severity), severityRank(b.Severity); ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.Analyzer, b.Analyzer); c != 0 {
			return c
		}
		return strings.Compare(a.RuleID, b.RuleID)
	})
	return out
}
