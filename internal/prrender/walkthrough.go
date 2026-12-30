// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package prrender

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/model"
)

// SummaryMarker anchors Smort's sticky PR walkthrough comment.
const SummaryMarker = "<!-- smort-summary -->"

// FileChange describes one file modified in a pull request.
type FileChange struct {
	Path       string `json:"path"`
	OldPath    string `json:"old_path,omitempty"`
	Status     string `json:"status"` // added | modified | deleted | renamed
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
	Summary    string `json:"summary,omitempty"`
}

// ReviewEffort quantifies expected human review effort on a 1–5 scale.
type ReviewEffort struct {
	Score            int    `json:"score"` // 1..5
	Label            string `json:"label"`
	EstimatedMinutes int    `json:"estimated_minutes"`
	Visual           string `json:"visual"`
}

// WalkthroughInput carries all data needed to render a CodeRabbit-style PR walkthrough.
type WalkthroughInput struct {
	Title            string
	BaseRef          string
	HeadSHA          string
	HighLevelSummary string
	Files            []FileChange
	LinkedIssues     []LinkedIssue
	MermaidDiagram   string
	ActionableCount  int
	Nitpicks         []model.LlmComment
	OutsideDiff      []model.LlmComment
	PreMergeChecks   *PreMergeReport
	Config           *smortyaml.Config
	CheckpointMarker string
}

// ComputeReviewEffort scores review complexity (1–5) from churn, breadth, and finding severity.
func ComputeReviewEffort(files []FileChange, comments []model.LlmComment) ReviewEffort {
	totalChurn := 0
	dirs := make(map[string]struct{})
	for _, f := range files {
		totalChurn += f.Insertions + f.Deletions
		dirs[componentBucket(f.Path)] = struct{}{}
	}

	highRiskFindings := 0
	for _, c := range comments {
		sev := strings.ToLower(strings.TrimSpace(c.Severity))
		if sev == "critical" || sev == "high" {
			highRiskFindings++
		}
	}

	score := 1
	switch {
	case totalChurn >= 800 || len(files) >= 25 || highRiskFindings >= 3:
		score = 5
	case totalChurn >= 350 || len(files) >= 12 || len(dirs) >= 6 || highRiskFindings >= 2:
		score = 4
	case totalChurn >= 120 || len(files) >= 5 || len(dirs) >= 3 || highRiskFindings >= 1:
		score = 3
	case totalChurn >= 30 || len(files) >= 2:
		score = 2
	}

	labels := map[int]string{
		1: "Trivial",
		2: "Simple",
		3: "Moderate",
		4: "Complex",
		5: "High Risk",
	}
	minutes := map[int]int{
		1: 2,
		2: 5,
		3: 12,
		4: 25,
		5: 45,
	}

	visual := strings.Repeat("🔵", score) + strings.Repeat("⚪", 5-score)
	return ReviewEffort{
		Score:            score,
		Label:            labels[score],
		EstimatedMinutes: minutes[score],
		Visual:           visual,
	}
}

var allowedMermaidHeaders = []string{
	"sequencediagram",
	"flowchart ",
	"graph ",
	"statediagram",
	"classdiagram",
	"erdiagram",
}

// ValidateMermaid sanitizes and validates a candidate Mermaid diagram.
// Returns the cleaned source and true when valid; returns ("", false) on invalid or unsafe input.
func ValidateMermaid(src string) (string, bool) {
	cleaned := strings.TrimSpace(src)
	if cleaned == "" || len(cleaned) > 20000 {
		return "", false
	}
	if strings.HasPrefix(cleaned, "```") {
		lines := strings.Split(cleaned, "\n")
		if len(lines) < 3 {
			return "", false
		}
		cleaned = strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
	}
	lower := strings.ToLower(cleaned)
	if strings.Contains(lower, "<script") || strings.Contains(lower, "javascript:") {
		return "", false
	}
	firstLine := strings.ToLower(strings.TrimSpace(strings.Split(cleaned, "\n")[0]))
	validHeader := false
	for _, h := range allowedMermaidHeaders {
		if strings.HasPrefix(firstLine, h) {
			validHeader = true
			break
		}
	}
	if !validHeader {
		return "", false
	}
	// Basic quote balance check prevents broken Mermaid renders in GitHub Markdown.
	if strings.Count(cleaned, "\"")%2 != 0 {
		return "", false
	}
	return cleaned, true
}

// BuildComponentFlowDiagram generates a deterministic, syntax-safe Mermaid
// flowchart summarizing changed repository components when >= 2 components change.
func BuildComponentFlowDiagram(files []FileChange) string {
	type bucketStats struct {
		files      int
		insertions int
		deletions  int
	}
	buckets := make(map[string]*bucketStats)
	for _, f := range files {
		key := componentBucket(f.Path)
		st := buckets[key]
		if st == nil {
			st = &bucketStats{}
			buckets[key] = st
		}
		st.files++
		st.insertions += f.Insertions
		st.deletions += f.Deletions
	}
	if len(buckets) < 2 {
		return ""
	}

	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if len(keys) > 10 {
		keys = keys[:10]
	}

	var sb strings.Builder
	sb.WriteString("flowchart LR\n")
	sb.WriteString("  PR[\"Pull Request Changes\"]\n")
	for i, k := range keys {
		st := buckets[k]
		label := sanitizeMermaidLabel(fmt.Sprintf("%s (%d file(s), +%d/-%d)", k, st.files, st.insertions, st.deletions))
		fmt.Fprintf(&sb, "  C%d[\"%s\"]\n", i, label)
		fmt.Fprintf(&sb, "  PR --> C%d\n", i)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func componentBucket(path string) string {
	slash := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(path)), "./")
	parts := strings.Split(slash, "/")
	switch {
	case len(parts) <= 1:
		return "root"
	case len(parts) == 2:
		return parts[0]
	default:
		return parts[0] + "/" + parts[1]
	}
}

func sanitizeMermaidLabel(s string) string {
	r := strings.NewReplacer("\"", "'", "\n", " ", "\r", " ", "<", "", ">", "")
	return r.Replace(s)
}

// RenderWalkthrough builds the full sticky GitHub PR walkthrough comment.
func RenderWalkthrough(in WalkthroughInput) string {
	cfg := in.Config
	if cfg == nil {
		cfg = smortyaml.Default()
	}

	showSummary := boolSetting(cfg.Reviews.HighLevelSummary, true)
	showDiagram := boolSetting(cfg.Reviews.SequenceDiagrams, true)
	collapseTable := boolSetting(cfg.Reviews.CollapseWalkthrough, false)
	showDocstrings := boolSetting(cfg.Reviews.FinishingTouches.Docstrings.Enabled, true)
	showUnitTests := boolSetting(cfg.Reviews.FinishingTouches.UnitTests.Enabled, true)
	aiPrompts := boolSetting(cfg.Reviews.AIAgentPrompts, true)

	allComments := make([]model.LlmComment, 0, len(in.Nitpicks)+len(in.OutsideDiff))
	allComments = append(allComments, in.Nitpicks...)
	allComments = append(allComments, in.OutsideDiff...)
	effort := ComputeReviewEffort(in.Files, allComments)

	var sections []string
	sections = append(sections, SummaryMarker)

	// Header + effort badge.
	var header strings.Builder
	header.WriteString("## Walkthrough by Smort\n\n")
	fmt.Fprintf(&header, "🎯 **Estimated review effort:** %s `%d/5` (%s) · ~%d min",
		effort.Visual, effort.Score, effort.Label, effort.EstimatedMinutes)
	if in.HeadSHA != "" {
		shortSHA := in.HeadSHA
		if len(shortSHA) > 7 {
			shortSHA = shortSHA[:7]
		}
		fmt.Fprintf(&header, " · Commit `%s`", shortSHA)
	}
	fmt.Fprintf(&header, "\n\n**Findings:** %d actionable inline · %d nitpick(s) · %d outside-diff",
		in.ActionableCount, len(in.Nitpicks), len(in.OutsideDiff))
	sections = append(sections, header.String())

	// High-level summary.
	if showSummary {
		summary := strings.TrimSpace(in.HighLevelSummary)
		if summary == "" {
			summary = defaultHighLevelSummary(in.Files)
		}
		sections = append(sections, "### Summary\n\n"+summary)
	}

	// Linked issues context.
	if len(in.LinkedIssues) > 0 {
		sections = append(sections, "### Linked Issues\n\n"+renderLinkedIssuesList(in.LinkedIssues))
	}

	// Mermaid diagram (validated LLM diagram or deterministic component fallback).
	if showDiagram {
		diagram, ok := ValidateMermaid(in.MermaidDiagram)
		if !ok {
			diagram = BuildComponentFlowDiagram(in.Files)
		}
		if diagram != "" {
			sections = append(sections, "### Architecture & Change Flow\n\n```mermaid\n"+diagram+"\n```")
		}
	}

	// Per-file changes table.
	if len(in.Files) > 0 {
		table := renderChangesTable(in.Files)
		if collapseTable {
			sections = append(sections, fmt.Sprintf("<details>\n<summary>📂 Changes (%d file(s))</summary>\n\n%s\n</details>", len(in.Files), table))
		} else {
			sections = append(sections, fmt.Sprintf("### Changes (%d file(s))\n\n%s", len(in.Files), table))
		}
	}

	// Pre-Merge Checks table.
	if in.PreMergeChecks != nil && len(in.PreMergeChecks.Items) > 0 {
		sections = append(sections, "### Pre-Merge Checks\n\n"+in.PreMergeChecks.SummaryMarkdown)
	}

	// Collapsible Nitpick Comments.
	if len(in.Nitpicks) > 0 {
		sections = append(sections, renderCollapsedComments(
			fmt.Sprintf("🧹 Nitpick comments (%d)", len(in.Nitpicks)),
			in.Nitpicks,
			aiPrompts,
		))
	}

	// Collapsible Outside-Diff Range Comments.
	if len(in.OutsideDiff) > 0 {
		sections = append(sections, renderCollapsedComments(
			fmt.Sprintf("⚠️ Outside diff range comments (%d)", len(in.OutsideDiff)),
			in.OutsideDiff,
			aiPrompts,
		))
	}

	// Finishing Touches checkboxes.
	if showDocstrings || showUnitTests {
		var ft strings.Builder
		ft.WriteString("### ✨ Finishing Touches\n\n")
		if showDocstrings {
			ft.WriteString("- [ ] Generate docstrings (`@smort generate docstrings`)\n")
		}
		if showUnitTests {
			ft.WriteString("- [ ] Generate unit tests (`@smort generate unit tests`)\n")
		}
		sections = append(sections, strings.TrimRight(ft.String(), "\n"))
	}

	// Compact @smort commands cheat sheet.
	sections = append(sections, `<details>
<summary>💡 Smort Commands</summary>

- `+"`@smort review`"+` — Trigger an incremental review
- `+"`@smort full review`"+` — Re-review the entire pull request from scratch
- `+"`@smort summary`"+` — Regenerate this walkthrough summary
- `+"`@smort describe`"+` — Generate a PR title, summary, changes table, and checklist
- `+"`@smort generate sequence diagram`"+` — Regenerate the Mermaid diagram
- `+"`@smort resolve`"+` — Resolve all Smort review comments
- `+"`@smort pause`"+` / `+"`@smort resume`"+` — Pause or resume automatic reviews on this PR
- `+"`@smort help`"+` — Show all commands
</details>`)

	if marker := strings.TrimSpace(in.CheckpointMarker); marker != "" {
		sections = append(sections, marker)
	}

	return strings.Join(sections, "\n\n")
}

func defaultHighLevelSummary(files []FileChange) string {
	if len(files) == 0 {
		return "No reviewable file changes were detected in this pull request."
	}
	ins, del := 0, 0
	buckets := make(map[string]struct{})
	for _, f := range files {
		ins += f.Insertions
		del += f.Deletions
		buckets[componentBucket(f.Path)] = struct{}{}
	}
	names := make([]string, 0, len(buckets))
	for k := range buckets {
		names = append(names, "`"+k+"`")
	}
	slices.Sort(names)
	if len(names) > 6 {
		names = append(names[:6], fmt.Sprintf("and %d more", len(names)-6))
	}
	return fmt.Sprintf("Updates **%d file(s)** (+%d / -%d lines) across %s.",
		len(files), ins, del, strings.Join(names, ", "))
}

func renderChangesTable(files []FileChange) string {
	sorted := slices.Clone(files)
	slices.SortFunc(sorted, func(a, b FileChange) int {
		return strings.Compare(a.Path, b.Path)
	})

	var sb strings.Builder
	sb.WriteString("| File | Status | Lines | Summary |\n")
	sb.WriteString("|---|---|---|---|\n")
	for _, f := range sorted {
		status := strings.TrimSpace(f.Status)
		if status == "" {
			status = "modified"
		}
		summary := strings.TrimSpace(f.Summary)
		if summary == "" {
			summary = defaultFileSummary(f, status)
		}
		summary = strings.ReplaceAll(summary, "|", "\\|")
		summary = strings.ReplaceAll(summary, "\n", " ")
		pathLabel := fmt.Sprintf("`%s`", f.Path)
		if f.OldPath != "" && f.OldPath != f.Path {
			pathLabel = fmt.Sprintf("`%s` → `%s`", f.OldPath, f.Path)
		}
		fmt.Fprintf(&sb, "| %s | %s | `+%d/-%d` | %s |\n", pathLabel, status, f.Insertions, f.Deletions, summary)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func defaultFileSummary(f FileChange, status string) string {
	switch strings.ToLower(status) {
	case "added":
		return fmt.Sprintf("Added file (%d line(s)).", f.Insertions)
	case "deleted":
		return fmt.Sprintf("Deleted file (%d line(s) removed).", f.Deletions)
	case "renamed":
		return "Renamed file with updates."
	default:
		return fmt.Sprintf("Modified (%d addition(s), %d deletion(s)).", f.Insertions, f.Deletions)
	}
}

func renderCollapsedComments(summaryTitle string, comments []model.LlmComment, aiPrompts bool) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<details>\n<summary>%s</summary>\n", summaryTitle)
	for i, c := range comments {
		if i > 0 {
			sb.WriteString("\n---\n")
		}
		loc := fmt.Sprintf("`%s`", c.Path)
		if lr := formatLineRange(c.StartLine, c.EndLine); lr != "" {
			loc = fmt.Sprintf("`%s` (%s)", c.Path, lr)
		}
		fmt.Fprintf(&sb, "\n**%s** — %s\n\n", loc, SeverityBadge(c.Severity, c.Category))
		sb.WriteString(strings.TrimSpace(c.Content))
		sb.WriteString("\n")
		if sug := strings.TrimRight(c.SuggestionCode, "\n"); sug != "" {
			fence := safeFence(sug)
			fmt.Fprintf(&sb, "\n%ssuggestion\n%s\n%s\n", fence, sug, fence)
		}
		if aiPrompts {
			prompt := BuildAIAgentPrompt(c)
			fence := safeFence(prompt)
			fmt.Fprintf(&sb, "\n<details>\n<summary>🤖 Prompt for AI Agents</summary>\n\n%stext\n%s\n%s\n</details>\n", fence, prompt, fence)
		}
	}
	sb.WriteString("</details>")
	return sb.String()
}

func boolSetting(p *bool, fallback bool) bool {
	if p == nil {
		return fallback
	}
	return *p
}

func renderLinkedIssuesList(issues []LinkedIssue) string {
	var sb strings.Builder
	for _, iss := range issues {
		ref := fmt.Sprintf("#%d", iss.Number)
		if iss.Owner != "" && iss.Repo != "" {
			ref = fmt.Sprintf("%s/%s#%d", iss.Owner, iss.Repo, iss.Number)
		}
		label := ref
		if u := strings.TrimSpace(iss.URL); u != "" {
			label = fmt.Sprintf("[%s](%s)", ref, u)
		}
		line := "- " + label
		if title := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(iss.Title, "\r", " "), "\n", " ")); title != "" {
			line += " — " + title
		}
		if st := strings.TrimSpace(iss.State); st != "" {
			line += fmt.Sprintf(" (`%s`)", st)
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	return strings.TrimRight(sb.String(), "\n")
}
