// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package sarif emits SARIF 2.1.0 documents compatible with GitHub Code
// Scanning (github/codeql-action/upload-sarif).
package sarif

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

const (
	// SchemaURI is the OASIS SARIF 2.1.0 JSON schema identifier.
	SchemaURI = "https://json.schemastore.org/sarif-2.1.0.json"
	// Version is the SARIF specification version emitted by this package.
	Version = "2.1.0"
	// DefaultToolName is the default driver.name when Options.ToolName is empty.
	DefaultToolName = "Smort Code Review"
	// DefaultInformationURI is the default driver.informationUri when unset.
	DefaultInformationURI = "https://smort-code-review.vercel.app"
	// PrimaryLocationLineHashKey is the GitHub Code Scanning partial fingerprint key.
	PrimaryLocationLineHashKey = "primaryLocationLineHash"
)

// Options configures tool metadata embedded in the SARIF run driver.
type Options struct {
	ToolName       string
	ToolVersion    string
	InformationURI string
}

// Log is the root SARIF 2.1.0 document.
type Log struct {
	Schema  string `json:"$schema"`
	Version string `json:"version"`
	Runs    []Run  `json:"runs"`
}

// Run represents a single analysis run in a SARIF log.
type Run struct {
	Tool    Tool     `json:"tool"`
	Results []Result `json:"results"`
}

// Tool wraps the SARIF driver component.
type Tool struct {
	Driver Driver `json:"driver"`
}

// Driver describes the analysis tool and its deduplicated rule definitions.
type Driver struct {
	Name           string `json:"name"`
	Version        string `json:"version,omitempty"`
	InformationURI string `json:"informationUri,omitempty"`
	Rules          []Rule `json:"rules"`
}

// Rule is a SARIF reportingDescriptor entry in driver.rules.
type Rule struct {
	ID                   string             `json:"id"`
	Name                 string             `json:"name,omitempty"`
	ShortDescription     Message            `json:"shortDescription"`
	HelpURI              string             `json:"helpUri,omitempty"`
	DefaultConfiguration *RuleConfiguration `json:"defaultConfiguration,omitempty"`
	Properties           map[string]any     `json:"properties,omitempty"`
}

// RuleConfiguration carries the default severity level for a SARIF rule.
type RuleConfiguration struct {
	Level string `json:"level"`
}

// Result represents a single SARIF finding.
type Result struct {
	RuleID              string            `json:"ruleId"`
	Level               string            `json:"level"`
	Message             Message           `json:"message"`
	Locations           []Location        `json:"locations,omitempty"`
	PartialFingerprints map[string]string `json:"partialFingerprints,omitempty"`
	Properties          map[string]any    `json:"properties,omitempty"`
}

// Message holds a SARIF text message.
type Message struct {
	Text string `json:"text"`
}

// Location wraps a SARIF physicalLocation.
type Location struct {
	PhysicalLocation PhysicalLocation `json:"physicalLocation"`
}

// PhysicalLocation identifies a file URI and optional source region.
type PhysicalLocation struct {
	ArtifactLocation ArtifactLocation `json:"artifactLocation"`
	Region           *Region          `json:"region,omitempty"`
}

// ArtifactLocation identifies a repository-relative file path.
type ArtifactLocation struct {
	URI string `json:"uri"`
}

// Region identifies a 1-based line range within an artifact.
type Region struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine,omitempty"`
}

type ruleMetadata struct {
	name             string
	shortDescription string
	defaultLevel     string
	tags             []string
}

var builtinRuleMetadata = map[string]ruleMetadata{
	"security": {
		name:             "SmortSecurity",
		shortDescription: "Security vulnerability or hardening issue",
		defaultLevel:     "error",
		tags:             []string{"security"},
	},
	"bug": {
		name:             "SmortBug",
		shortDescription: "Defect or logic error",
		defaultLevel:     "error",
		tags:             []string{"correctness", "bug"},
	},
	"performance": {
		name:             "SmortPerformance",
		shortDescription: "Performance or resource efficiency issue",
		defaultLevel:     "warning",
		tags:             []string{"performance"},
	},
	"maintainability": {
		name:             "SmortMaintainability",
		shortDescription: "Maintainability or design concern",
		defaultLevel:     "warning",
		tags:             []string{"maintainability"},
	},
	"style": {
		name:             "SmortStyle",
		shortDescription: "Code style or formatting issue",
		defaultLevel:     "note",
		tags:             []string{"style"},
	},
	"test": {
		name:             "SmortTest",
		shortDescription: "Test coverage or test quality issue",
		defaultLevel:     "warning",
		tags:             []string{"testing"},
	},
	"documentation": {
		name:             "SmortDocumentation",
		shortDescription: "Documentation issue",
		defaultLevel:     "note",
		tags:             []string{"documentation"},
	},
	"other": {
		name:             "SmortOther",
		shortDescription: "General code review finding",
		defaultLevel:     "note",
		tags:             []string{"code-review"},
	},
}

// Build constructs a SARIF 2.1.0 Log from review comments.
func Build(comments []model.LlmComment, opts Options) Log {
	toolName := strings.TrimSpace(opts.ToolName)
	if toolName == "" {
		toolName = DefaultToolName
	}
	infoURI := strings.TrimSpace(opts.InformationURI)
	if infoURI == "" {
		infoURI = DefaultInformationURI
	}
	toolVersion := strings.TrimSpace(opts.ToolVersion)

	ruleMap := make(map[string]Rule)
	results := make([]Result, 0, len(comments))

	for _, c := range comments {
		category := normalizeCategory(c.Category)
		ruleID := "smort/" + category
		if _, exists := ruleMap[ruleID]; !exists {
			ruleMap[ruleID] = buildRule(ruleID, category, infoURI)
		}

		severity := normalizeSeverity(c.Severity)
		level := severityToLevel(severity)
		uri := cleanArtifactURI(c.Path)

		startLine := c.StartLine
		if startLine < 1 {
			startLine = 1
		}
		endLine := 0
		if c.EndLine >= startLine {
			endLine = c.EndLine
		}

		normalizedComment := c
		normalizedComment.Path = uri
		if uri != "" {
			normalizedComment.StartLine = startLine
			normalizedComment.EndLine = endLine
		}

		props := map[string]any{
			"severity":      severity,
			"category":      category,
			"aiAgentPrompt": prrender.BuildAIAgentPrompt(normalizedComment),
		}
		if sug := strings.TrimSpace(c.SuggestionCode); sug != "" {
			props["suggestionCode"] = sug
		}

		res := Result{
			RuleID:  ruleID,
			Level:   level,
			Message: Message{Text: buildMessageText(c)},
			PartialFingerprints: map[string]string{
				PrimaryLocationLineHashKey: computeFingerprint(uri, startLine, ruleID, c.Content),
			},
			Properties: props,
		}

		if uri != "" {
			res.Locations = []Location{{
				PhysicalLocation: PhysicalLocation{
					ArtifactLocation: ArtifactLocation{URI: uri},
					Region: &Region{
						StartLine: startLine,
						EndLine:   endLine,
					},
				},
			}}
		}

		results = append(results, res)
	}

	rules := make([]Rule, 0, len(ruleMap))
	for _, r := range ruleMap {
		rules = append(rules, r)
	}
	sort.Slice(rules, func(i, j int) bool {
		return rules[i].ID < rules[j].ID
	})

	return Log{
		Schema:  SchemaURI,
		Version: Version,
		Runs: []Run{{
			Tool: Tool{
				Driver: Driver{
					Name:           toolName,
					Version:        toolVersion,
					InformationURI: infoURI,
					Rules:          rules,
				},
			},
			Results: results,
		}},
	}
}

// Marshal serializes review comments into formatted SARIF 2.1.0 JSON.
func Marshal(comments []model.LlmComment, opts Options) ([]byte, error) {
	log := Build(comments, opts)
	data, err := json.MarshalIndent(log, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func buildRule(ruleID, category, infoURI string) Rule {
	if meta, ok := builtinRuleMetadata[category]; ok {
		tags := append([]string(nil), meta.tags...)
		return Rule{
			ID:                   ruleID,
			Name:                 meta.name,
			ShortDescription:     Message{Text: meta.shortDescription},
			HelpURI:              infoURI,
			DefaultConfiguration: &RuleConfiguration{Level: meta.defaultLevel},
			Properties:           map[string]any{"tags": tags},
		}
	}
	return Rule{
		ID:                   ruleID,
		Name:                 "Smort" + toPascalSlug(category),
		ShortDescription:     Message{Text: fmt.Sprintf("Code review finding (%s)", category)},
		HelpURI:              infoURI,
		DefaultConfiguration: &RuleConfiguration{Level: "note"},
		Properties:           map[string]any{"tags": []string{category}},
	}
}

func normalizeCategory(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "other"
	}
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == '_' || r == ' ' || r == '/':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "other"
	}
	return slug
}

func toPascalSlug(slug string) string {
	parts := strings.Split(slug, "-")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		if len(p) > 1 {
			b.WriteString(p[1:])
		}
	}
	return b.String()
}

func normalizeSeverity(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "low"
	}
	return s
}

func severityToLevel(severity string) string {
	switch severity {
	case "critical", "high":
		return "error"
	case "medium":
		return "warning"
	default:
		return "note"
	}
}

func buildMessageText(c model.LlmComment) string {
	text := strings.TrimSpace(c.Content)
	if text == "" {
		text = "Code review finding."
	}
	if sug := strings.TrimSpace(c.SuggestionCode); sug != "" {
		text += "\n\nSuggested fix:\n" + sug
	}
	return text
}

// cleanArtifactURI normalizes paths into clean forward-slash relative URIs
// without leading "./", "/", or "../" segments for GitHub Code Scanning.
func cleanArtifactURI(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	s = path.Clean(s)
	for {
		switch {
		case strings.HasPrefix(s, "/"):
			s = strings.TrimPrefix(s, "/")
		case strings.HasPrefix(s, "./"):
			s = strings.TrimPrefix(s, "./")
		case strings.HasPrefix(s, "../"):
			s = strings.TrimPrefix(s, "../")
		default:
			if s == "." || s == ".." {
				return ""
			}
			return s
		}
	}
}

// computeFingerprint derives a stable 32-char SHA-256 hex prefix from
// path:startLine:ruleId:content so GitHub Code Scanning deduplicates alerts.
func computeFingerprint(uri string, startLine int, ruleID, content string) string {
	payload := fmt.Sprintf("%s:%d:%s:%s", uri, startLine, ruleID, strings.TrimSpace(content))
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])[:32]
}
