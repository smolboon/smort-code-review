// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package prrender

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
)

// LinkedIssue holds fetched metadata for an issue linked to a pull request.
type LinkedIssue struct {
	Owner  string `json:"owner,omitempty"`
	Repo   string `json:"repo,omitempty"`
	Number int    `json:"number"`
	Title  string `json:"title,omitempty"`
	Body   string `json:"body,omitempty"`
	State  string `json:"state,omitempty"`
	URL    string `json:"url,omitempty"`
}

// PRMetadata captures pull request context used by Pre-Merge Checks.
type PRMetadata struct {
	Title               string
	Body                string
	HeadSHA             string
	BaseBranch          string
	Draft               bool
	Files               []FileChange
	LinkedIssues        []LinkedIssue
	CustomCheckOutcomes map[string]CheckItem
}

// CheckItem is a single Pre-Merge Check verdict.
type CheckItem struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // pass | warn | fail | skipped
	Mode    string `json:"mode"`   // warning | error
	Summary string `json:"summary"`
}

// PreMergeReport aggregates all Pre-Merge Check outcomes into a GitHub Check Run verdict.
type PreMergeReport struct {
	Items           []CheckItem `json:"items"`
	Conclusion      string      `json:"conclusion"` // success | neutral | failure
	Title           string      `json:"title"`
	SummaryMarkdown string      `json:"summary_markdown"`
}

var (
	htmlCommentRE = regexp.MustCompile(`(?s)<!--.*?-->`)
	issueRefRE    = regexp.MustCompile(`(?i)\b(?:(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?|refs?|see)\s+)?(?:[a-z0-9_.-]+/[a-z0-9_.-]+)?#\d+\b|\b[A-Z]{2,10}-\d+\b`)
)

var genericTitles = map[string]bool{
	"wip": true, "tbd": true, "fix": true, "update": true,
	"changes": true, "test": true, "misc": true, "asdf": true, "tmp": true,
}

// EvaluatePreMergeChecks runs deterministic PR hygiene checks (title, description,
// linked issue assessment) and merges any configured custom checks.
func EvaluatePreMergeChecks(pr PRMetadata, cfg smortyaml.PreMergeChecksConfig) PreMergeReport {
	var items []CheckItem

	totalChurn := 0
	for _, f := range pr.Files {
		totalChurn += f.Insertions + f.Deletions
	}

	if boolSetting(cfg.TitleCheck, true) {
		items = append(items, evaluateTitle(pr.Title))
	}
	if boolSetting(cfg.DescriptionCheck, true) {
		items = append(items, evaluateDescription(pr.Body, totalChurn))
	}
	if boolSetting(cfg.IssueAssessment, true) {
		items = append(items, evaluateIssueLink(pr.Title, pr.Body, totalChurn, pr.LinkedIssues))
	}
	if len(pr.LinkedIssues) > 0 {
		items = append(items, evaluateIssueContext(pr.LinkedIssues))
	}

	for _, cc := range cfg.CustomChecks {
		mode := strings.ToLower(strings.TrimSpace(cc.Mode))
		if mode == "" {
			mode = "warning"
		}
		if outcome, ok := pr.CustomCheckOutcomes[cc.Name]; ok {
			if outcome.Name == "" {
				outcome.Name = cc.Name
			}
			if outcome.Mode == "" {
				outcome.Mode = mode
			}
			items = append(items, outcome)
			continue
		}
		items = append(items, CheckItem{
			Name:    cc.Name,
			Status:  "skipped",
			Mode:    mode,
			Summary: "Configured custom check awaiting evaluator outcome.",
		})
	}

	conclusion := "success"
	passed, warned, failed := 0, 0, 0
	for _, item := range items {
		switch item.Status {
		case "fail":
			failed++
			if item.Mode == "error" {
				conclusion = "failure"
			} else if conclusion == "success" {
				conclusion = "neutral"
			}
		case "warn":
			warned++
			if conclusion == "success" {
				conclusion = "neutral"
			}
		case "pass":
			passed++
		}
	}

	title := fmt.Sprintf("Pre-Merge Checks: %d passed", passed)
	if failed > 0 {
		title = fmt.Sprintf("Pre-Merge Checks: %d failed, %d passed", failed, passed)
	} else if warned > 0 {
		title = fmt.Sprintf("Pre-Merge Checks: %d warning(s), %d passed", warned, passed)
	}

	return PreMergeReport{
		Items:           items,
		Conclusion:      conclusion,
		Title:           title,
		SummaryMarkdown: renderChecksTable(items),
	}
}

func evaluateTitle(raw string) CheckItem {
	title := strings.TrimSpace(raw)
	item := CheckItem{Name: "PR Title", Mode: "warning"}
	switch {
	case title == "":
		item.Status = "fail"
		item.Summary = "PR title is empty."
	case len(title) < 8 || genericTitles[strings.ToLower(title)]:
		item.Status = "warn"
		item.Summary = fmt.Sprintf("PR title %q is too brief or generic; summarize the user-facing change.", title)
	case len(title) > 120:
		item.Status = "warn"
		item.Summary = fmt.Sprintf("PR title is %d characters (recommended <= 120).", len(title))
	default:
		item.Status = "pass"
		item.Summary = "Title clearly summarizes the change."
	}
	return item
}

func evaluateDescription(raw string, totalChurn int) CheckItem {
	cleaned := strings.TrimSpace(htmlCommentRE.ReplaceAllString(raw, ""))
	item := CheckItem{Name: "PR Description", Mode: "warning"}
	switch {
	case len(cleaned) >= 20:
		item.Status = "pass"
		item.Summary = "PR description provides change context."
	case totalChurn <= 20:
		item.Status = "pass"
		item.Summary = "Small change; short description is acceptable."
	default:
		item.Status = "warn"
		item.Summary = "Add a brief description explaining motivation, behavioral impact, and verification."
	}
	return item
}

func evaluateIssueLink(title, body string, totalChurn int, linkedIssues []LinkedIssue) CheckItem {
	combined := title + "\n" + htmlCommentRE.ReplaceAllString(body, "")
	item := CheckItem{Name: "Linked Issue", Mode: "warning"}
	if len(linkedIssues) > 0 || issueRefRE.MatchString(combined) {
		item.Status = "pass"
		item.Summary = "References a tracking issue."
		return item
	}
	if totalChurn <= 100 {
		item.Status = "pass"
		item.Summary = "No linked issue required for small change."
		return item
	}
	item.Status = "warn"
	item.Summary = "Large PR without a linked issue reference (e.g. `Fixes #123`)."
	return item
}

func evaluateIssueContext(issues []LinkedIssue) CheckItem {
	parts := make([]string, 0, len(issues))
	for _, iss := range issues {
		ref := fmt.Sprintf("#%d", iss.Number)
		title := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(iss.Title, "\r", " "), "\n", " "))
		if title != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", ref, title))
		} else {
			parts = append(parts, ref)
		}
	}
	return CheckItem{
		Name:    "Issue Context",
		Status:  "pass",
		Mode:    "warning",
		Summary: "Cross-checked against linked issue(s): " + strings.Join(parts, ", "),
	}
}

func renderChecksTable(items []CheckItem) string {
	var sb strings.Builder
	sb.WriteString("| Check | Status | Details |\n")
	sb.WriteString("|---|---|---|\n")
	for _, item := range items {
		icon := "⏭️ Skipped"
		switch item.Status {
		case "pass":
			icon = "✅ Passed"
		case "warn":
			icon = "⚠️ Warning"
		case "fail":
			icon = "❌ Failed"
		}
		summary := strings.TrimSpace(item.Summary)
		summary = strings.ReplaceAll(summary, "|", "\\|")
		summary = strings.ReplaceAll(summary, "\r", " ")
		summary = strings.ReplaceAll(summary, "\n", " ")
		fmt.Fprintf(&sb, "| %s | %s | %s |\n", item.Name, icon, summary)
	}
	return strings.TrimRight(sb.String(), "\n")
}
