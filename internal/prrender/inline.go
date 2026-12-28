// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package prrender formats CodeRabbit-style pull request walkthroughs,
// Mermaid flow diagrams, actionable inline comments with AI agent prompts,
// and structured Pre-Merge Checks.
package prrender

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/smolboon/smort-code-review/internal/model"
)

// InlineOptions controls rendering of an inline PR review finding.
type InlineOptions struct {
	// AIAgentPrompts appends a collapsible "Prompt for AI Agents" copy block.
	AIAgentPrompts bool
	// CommentID, when non-empty, embeds a hidden HTML marker for deduplication
	// and outdated-thread auto-resolution.
	CommentID string
}

// CommentMarkerPrefix identifies Smort-authored inline review threads.
const CommentMarkerPrefix = "<!-- smort-id:"

// ComputeCommentID returns a deterministic short ID for a review finding.
func ComputeCommentID(c model.LlmComment) string {
	h := sha256.New()
	for _, part := range []string{
		c.Path,
		fmt.Sprintf("%d:%d", c.StartLine, c.EndLine),
		strings.ToLower(strings.TrimSpace(c.Category)),
		strings.TrimSpace(c.Content),
	} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return "smort-" + hex.EncodeToString(h.Sum(nil))[:12]
}

// IsNitpick reports whether c is a low-priority / style finding suited for the
// collapsible Nitpick Comments section rather than noisy inline threads.
func IsNitpick(c model.LlmComment) bool {
	sev := strings.ToLower(strings.TrimSpace(c.Severity))
	cat := strings.ToLower(strings.TrimSpace(c.Category))
	return sev == "low" || (sev == "" && cat == "style")
}

// SeverityBadge returns a human-readable Markdown badge for severity and category.
func SeverityBadge(severity, category string) string {
	var sevLabel string
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		sevLabel = "🔴 **Critical**"
	case "high":
		sevLabel = "🟠 **High**"
	case "medium":
		sevLabel = "🟡 **Medium**"
	case "low":
		sevLabel = "🔵 **Nitpick**"
	default:
		sevLabel = "🟡 **Issue**"
	}
	if cat := strings.ToLower(strings.TrimSpace(category)); cat != "" {
		return fmt.Sprintf("%s · `%s`", sevLabel, cat)
	}
	return sevLabel
}

// RenderInlineComment formats a single finding for a GitHub PR review thread,
// including severity badge, explanation, commitable suggestion block, optional
// copyable "Prompt for AI Agents", and optional hidden thread marker.
func RenderInlineComment(c model.LlmComment, opts InlineOptions) string {
	var parts []string
	parts = append(parts, SeverityBadge(c.Severity, c.Category))

	if body := strings.TrimSpace(c.Content); body != "" {
		parts = append(parts, body)
	}

	if sug := strings.TrimRight(c.SuggestionCode, "\n"); sug != "" {
		fence := safeFence(sug)
		parts = append(parts, fmt.Sprintf("%ssuggestion\n%s\n%s", fence, sug, fence))
	}

	if opts.AIAgentPrompts {
		prompt := BuildAIAgentPrompt(c)
		fence := safeFence(prompt)
		block := fmt.Sprintf("<details>\n<summary>🤖 Prompt for AI Agents</summary>\n\n%stext\n%s\n%s\n</details>", fence, prompt, fence)
		parts = append(parts, block)
	}

	if opts.CommentID != "" {
		parts = append(parts, fmt.Sprintf("%s%s -->", CommentMarkerPrefix, opts.CommentID))
	}

	return strings.Join(parts, "\n\n")
}

// BuildAIAgentPrompt generates a concise, self-contained fix prompt ready to
// paste into Cursor, Claude Code, Codex, or Antigravity.
func BuildAIAgentPrompt(c model.LlmComment) string {
	lineDesc := formatLineRange(c.StartLine, c.EndLine)
	var sb strings.Builder
	if c.Path != "" && lineDesc != "" {
		fmt.Fprintf(&sb, "In `%s` around %s:\n", c.Path, lineDesc)
	} else if c.Path != "" {
		fmt.Fprintf(&sb, "In `%s`:\n", c.Path)
	}
	sb.WriteString(strings.TrimSpace(c.Content))
	if sug := strings.TrimSpace(c.SuggestionCode); sug != "" {
		sb.WriteString("\n\nApply or adapt this fix:\n")
		sb.WriteString(sug)
	} else {
		sb.WriteString("\n\nUpdate the code to resolve this issue and add or update unit tests covering the fix.")
	}
	return sb.String()
}

func formatLineRange(start, end int) string {
	if start <= 0 {
		return ""
	}
	if end > start {
		return fmt.Sprintf("lines %d-%d", start, end)
	}
	return fmt.Sprintf("line %d", start)
}

// safeFence returns a backtick fence strictly longer than any backtick run in content.
func safeFence(content string) string {
	maxRun := 2
	cur := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	return strings.Repeat("`", maxRun+1)
}
