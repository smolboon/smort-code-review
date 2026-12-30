// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package botcmd parses interactive @smort PR comments, slash-style commands,
// and Walkthrough Finishing Touches checkbox triggers.
package botcmd

import (
	"fmt"
	"strings"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
)

// Kind identifies an interactive @smort action.
type Kind string

const (
	CmdNone               Kind = ""
	CmdReview             Kind = "review"
	CmdFullReview         Kind = "full_review"
	CmdSummary            Kind = "summary"
	CmdPause              Kind = "pause"
	CmdResume             Kind = "resume"
	CmdResolve            Kind = "resolve"
	CmdGenerateDiagram    Kind = "generate_sequence_diagram"
	CmdGenerateDocstrings Kind = "generate_docstrings"
	CmdGenerateUnitTests  Kind = "generate_unit_tests"
	CmdConfiguration      Kind = "configuration"
	CmdRemember           Kind = "remember"
	CmdDescribe           Kind = "describe"
	CmdHelp               Kind = "help"
	CmdChat               Kind = "chat"
)

// ParsedCommand represents a parsed @smort invocation from a PR or review comment.
type ParsedCommand struct {
	Kind      Kind   `json:"kind"`
	Arguments string `json:"arguments,omitempty"`
	Mention   string `json:"mention,omitempty"`
	RawLine   string `json:"raw_line,omitempty"`
}

var mentionHandles = []string{"@smort-review", "@smort"}

// Parse extracts the first @smort command or chat question from a GitHub comment body.
// Lines inside fenced code blocks (``` / ~~~) and blockquote lines (> ...) are
// ignored so quoting Smort's own help or review comments never re-triggers the bot.
func Parse(body string) (ParsedCommand, bool) {
	inFence := false
	fenceChar := byte(0)

	for rawLine := range strings.SplitSeq(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			ch := trimmed[0]
			if !inFence {
				inFence = true
				fenceChar = ch
			} else if ch == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(trimmed, ">") {
			continue
		}

		handle, after, ok := findMention(trimmed)
		if !ok {
			continue
		}
		return classifyCommand(handle, trimmed, after), true
	}
	return ParsedCommand{}, false
}

func findMention(line string) (handle, rest string, ok bool) {
	lower := strings.ToLower(line)
	bestIdx := -1
	bestHandle := ""

	for _, h := range mentionHandles {
		searchFrom := 0
		for {
			idx := strings.Index(lower[searchFrom:], h)
			if idx < 0 {
				break
			}
			absIdx := searchFrom + idx
			// Preceding char must be start-of-line or whitespace/punctuation (not an email address).
			beforeOK := absIdx == 0 || isMentionBoundary(lower[absIdx-1], true)
			afterPos := absIdx + len(h)
			afterOK := afterPos == len(lower) || isMentionBoundary(lower[afterPos], false)
			if beforeOK && afterOK {
				if bestIdx < 0 || absIdx < bestIdx || (absIdx == bestIdx && len(h) > len(bestHandle)) {
					bestIdx = absIdx
					bestHandle = h
				}
				break
			}
			searchFrom = absIdx + len(h)
		}
	}
	if bestIdx < 0 {
		return "", "", false
	}
	after := strings.TrimSpace(line[bestIdx+len(bestHandle):])
	after = strings.TrimLeft(after, ":,")
	after = strings.TrimSpace(after)
	return bestHandle, after, true
}

func isMentionBoundary(b byte, before bool) bool {
	if b == ' ' || b == '\t' || b == '(' || b == '[' {
		return true
	}
	if !before && (b == ':' || b == ',' || b == '.' || b == '?' || b == '!' || b == ')' || b == ']') {
		return true
	}
	return false
}

func classifyCommand(handle, rawLine, rest string) ParsedCommand {
	if rest == "" {
		return ParsedCommand{Kind: CmdHelp, Mention: handle, RawLine: rawLine}
	}
	lower := strings.ToLower(rest)

	// Ordered longest-prefix-first so "full review" beats "review", etc.
	type prefixRule struct {
		prefix string
		kind   Kind
	}
	rules := []prefixRule{
		{"full review", CmdFullReview},
		{"generate sequence diagram", CmdGenerateDiagram},
		{"generate diagram", CmdGenerateDiagram},
		{"generate docstrings", CmdGenerateDocstrings},
		{"generate unit tests", CmdGenerateUnitTests},
		{"generate tests", CmdGenerateUnitTests},
		{"generate description", CmdDescribe},
		{"configuration", CmdConfiguration},
		{"config", CmdConfiguration},
		{"describe", CmdDescribe},
		{"summary", CmdSummary},
		{"review", CmdReview},
		{"pause", CmdPause},
		{"resume", CmdResume},
		{"resolve", CmdResolve},
		{"remember", CmdRemember},
		{"help", CmdHelp},
	}

	for _, r := range rules {
		if lower == r.prefix {
			return ParsedCommand{Kind: r.kind, Mention: handle, RawLine: rawLine}
		}
		if strings.HasPrefix(lower, r.prefix+" ") || strings.HasPrefix(lower, r.prefix+"\t") {
			args := strings.TrimSpace(rest[len(r.prefix):])
			return ParsedCommand{Kind: r.kind, Arguments: args, Mention: handle, RawLine: rawLine}
		}
	}

	return ParsedCommand{
		Kind:      CmdChat,
		Arguments: rest,
		Mention:   handle,
		RawLine:   rawLine,
	}
}

// DetectFinishingTouchTriggers compares before/after bodies of Smort's sticky
// walkthrough comment and returns any newly checked Finishing Touches actions.
func DetectFinishingTouchTriggers(beforeBody, afterBody string) []Kind {
	type box struct {
		needle string
		kind   Kind
	}
	boxes := []box{
		{"[x] generate docstrings", CmdGenerateDocstrings},
		{"[x] generate unit tests", CmdGenerateUnitTests},
	}
	beforeLower := strings.ToLower(beforeBody)
	afterLower := strings.ToLower(afterBody)

	var triggered []Kind
	for _, b := range boxes {
		if !strings.Contains(beforeLower, b.needle) && strings.Contains(afterLower, b.needle) {
			triggered = append(triggered, b.kind)
		}
	}
	return triggered
}

// HelpMarkdown returns the formatted help reference for `@smort help`.
func HelpMarkdown() string {
	return `### 🤖 Smort Commands

| Command | Action |
|---|---|
| ` + "`@smort review`" + ` | Run an incremental review on new commits |
| ` + "`@smort full review`" + ` | Re-review the entire pull request from scratch |
| ` + "`@smort summary`" + ` | Regenerate the PR walkthrough and file summary |
| ` + "`@smort describe`" + ` | Generate a PR title, summary, changes table, and checklist |
| ` + "`@smort generate sequence diagram`" + ` | Regenerate the Mermaid sequence / architecture diagram |
| ` + "`@smort generate docstrings`" + ` | Suggest docstrings for changed symbols |
| ` + "`@smort generate unit tests`" + ` | Generate unit test suggestions for changed code |
| ` + "`@smort resolve`" + ` | Resolve all open Smort review threads on this PR |
| ` + "`@smort pause`" + ` / ` + "`@smort resume`" + ` | Pause or resume automatic reviews on this PR |
| ` + "`@smort remember <rule>`" + ` | Save a team review convention for future PRs |
| ` + "`@smort configuration`" + ` | Show the effective ` + "`.smort.yaml`" + ` configuration |
| ` + "`@smort <question>`" + ` | Ask a question about the PR diff or codebase |`
}

// ConfigurationMarkdown renders a summary of the repository's effective .smort.yaml.
func ConfigurationMarkdown(cfg *smortyaml.Config) string {
	if cfg == nil {
		cfg = smortyaml.Default()
	}
	inc, exc := smortyaml.SplitPathFilters(cfg.Reviews.PathFilters)
	enabledTools := 0
	for _, name := range []string{"ast-grep", "gitleaks", "semgrep", "golangci-lint", "ruff", "eslint", "biome", "shellcheck", "actionlint", "hadolint"} {
		if cfg.Reviews.Tools.ToolEnabled(name) {
			enabledTools++
		}
	}
	effort := cfg.Reviews.Effort
	if effort == "" {
		effort = "medium"
	}
	return fmt.Sprintf(`### ⚙️ Effective Smort Configuration

- **Profile:** `+"`%s`"+`
- **Effort:** `+"`%s`"+`
- **AI-slop detection:** `+"`%v`"+`
- **Path filters:** %d include, %d exclude
- **Path instructions:** %d rule(s)
- **Static analyzers enabled:** %d / 10
- **Coding guidelines:** enabled=`+"`%v`"+`, auto_detect=`+"`%v`"+`
- **Schema:** `+"`%s`",
		cfg.EffectiveProfile(),
		effort,
		cfg.EffectiveAISlopDetection(),
		len(inc), len(exc),
		len(cfg.Reviews.PathInstructions),
		enabledTools,
		cfg.EffectiveCodeGuidelinesEnabled(),
		cfg.EffectiveCodeGuidelinesAutoDetect(),
		smortyaml.SchemaURL,
	)
}
