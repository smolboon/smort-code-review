// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package smortyaml loads, validates, and merges repository .smort.yaml configuration files.
package smortyaml

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/smolboon/smort-code-review/internal/pathutil"
	"go.yaml.in/yaml/v4"
)

const (
	// PrimaryFilename is the preferred repository configuration filename.
	PrimaryFilename = ".smort.yaml"
	// FallbackFilename is the alternate repository configuration filename.
	FallbackFilename = ".smort.yml"
	// SchemaURL is the canonical JSON Schema URL served by Vercel.
	SchemaURL = "https://smort-code-review.vercel.app/schema/smort.v2.json"

	// ProfileChill prioritizes high-signal correctness, security, and crash bugs.
	ProfileChill = "chill"
	// ProfileAssertive performs thorough reviews including edge cases and maintainability nitpicks.
	ProfileAssertive = "assertive"

	// LearningsScopeAuto uses local repo learnings and inherits org-wide learnings when linked.
	LearningsScopeAuto = "auto"
	// LearningsScopeLocal restricts learnings to the current repository.
	LearningsScopeLocal = "local"
	// LearningsScopeGlobal shares learnings across the organization.
	LearningsScopeGlobal = "global"

	maxConfigBytes = 512 * 1024
)

// Config represents a repository or organization .smort.yaml file.
type Config struct {
	Language         string              `yaml:"language,omitempty" json:"language,omitempty"`
	ToneInstructions string              `yaml:"tone_instructions,omitempty" json:"tone_instructions,omitempty"`
	Reviews          ReviewsConfig       `yaml:"reviews,omitempty" json:"reviews,omitempty"`
	Chat             ChatConfig          `yaml:"chat,omitempty" json:"chat,omitempty"`
	KnowledgeBase    KnowledgeBaseConfig `yaml:"knowledge_base,omitempty" json:"knowledge_base,omitempty"`
}

// ReviewsConfig controls diff selection, review depth, PR presentation, and analyzers.
type ReviewsConfig struct {
	Profile             string                 `yaml:"profile,omitempty" json:"profile,omitempty"`
	HighLevelSummary    *bool                  `yaml:"high_level_summary,omitempty" json:"high_level_summary,omitempty"`
	SequenceDiagrams    *bool                  `yaml:"sequence_diagrams,omitempty" json:"sequence_diagrams,omitempty"`
	CollapseWalkthrough *bool                  `yaml:"collapse_walkthrough,omitempty" json:"collapse_walkthrough,omitempty"`
	ReviewStatus        *bool                  `yaml:"review_status,omitempty" json:"review_status,omitempty"`
	CommitStatus        *bool                  `yaml:"commit_status,omitempty" json:"commit_status,omitempty"`
	AutoResolveOutdated *bool                  `yaml:"auto_resolve_outdated,omitempty" json:"auto_resolve_outdated,omitempty"`
	AIAgentPrompts      *bool                  `yaml:"ai_agent_prompts,omitempty" json:"ai_agent_prompts,omitempty"`
	AISlopDetection     *bool                  `yaml:"ai_slop_detection,omitempty" json:"ai_slop_detection,omitempty"`
	Effort              string                 `yaml:"effort,omitempty" json:"effort,omitempty"`
	MaxTokensBudget     int                    `yaml:"max_tokens_budget,omitempty" json:"max_tokens_budget,omitempty"`
	AutoReview          AutoReviewConfig       `yaml:"auto_review,omitempty" json:"auto_review,omitempty"`
	PathFilters         []string               `yaml:"path_filters,omitempty" json:"path_filters,omitempty"`
	PathInstructions    []PathInstruction      `yaml:"path_instructions,omitempty" json:"path_instructions,omitempty"`
	PreMergeChecks      PreMergeChecksConfig   `yaml:"pre_merge_checks,omitempty" json:"pre_merge_checks,omitempty"`
	FinishingTouches    FinishingTouchesConfig `yaml:"finishing_touches,omitempty" json:"finishing_touches,omitempty"`
	Tools               ToolsConfig            `yaml:"tools,omitempty" json:"tools,omitempty"`
}

// AutoReviewConfig configures automatic PR review triggers.
type AutoReviewConfig struct {
	Enabled             *bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Drafts              *bool    `yaml:"drafts,omitempty" json:"drafts,omitempty"`
	Incremental         *bool    `yaml:"incremental,omitempty" json:"incremental,omitempty"`
	BaseBranches        []string `yaml:"base_branches,omitempty" json:"base_branches,omitempty"`
	IgnoreTitleKeywords []string `yaml:"ignore_title_keywords,omitempty" json:"ignore_title_keywords,omitempty"`
}

// PathInstruction attaches custom review instructions to files matching Path.
type PathInstruction struct {
	Path            string `yaml:"path" json:"path"`
	Instructions    string `yaml:"instructions" json:"instructions"`
	MergeSystemRule *bool  `yaml:"merge_system_rule,omitempty" json:"merge_system_rule,omitempty"`
}

// EffectiveMergeSystemRule reports whether this path instruction merges with
// built-in language rules. Defaults to true when omitted so repo rules augment
// rather than accidentally erase Smort's built-in checks.
func (p PathInstruction) EffectiveMergeSystemRule() bool {
	if p.MergeSystemRule == nil {
		return true
	}
	return *p.MergeSystemRule
}

// PreMergeChecksConfig controls structured pre-merge GitHub Check Runs.
type PreMergeChecksConfig struct {
	TitleCheck       *bool         `yaml:"title_check,omitempty" json:"title_check,omitempty"`
	DescriptionCheck *bool         `yaml:"description_check,omitempty" json:"description_check,omitempty"`
	IssueAssessment  *bool         `yaml:"issue_assessment,omitempty" json:"issue_assessment,omitempty"`
	CustomChecks     []CustomCheck `yaml:"custom_checks,omitempty" json:"custom_checks,omitempty"`
}

// CustomCheck defines an org/repo custom pre-merge check rule.
type CustomCheck struct {
	Name         string `yaml:"name" json:"name"`
	Instructions string `yaml:"instructions" json:"instructions"`
	Mode         string `yaml:"mode,omitempty" json:"mode,omitempty"` // "warning" (default) | "error"
}

// FinishingTouchesConfig configures opt-in docstring and unit-test generation.
type FinishingTouchesConfig struct {
	Docstrings ToggleConfig `yaml:"docstrings,omitempty" json:"docstrings,omitempty"`
	UnitTests  ToggleConfig `yaml:"unit_tests,omitempty" json:"unit_tests,omitempty"`
}

// ToggleConfig holds an optional enabled flag for a tool or feature.
type ToggleConfig struct {
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

// AstGrepConfig configures ast-grep structural analysis.
type AstGrepConfig struct {
	Enabled    *bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Essentials *bool    `yaml:"essentials,omitempty" json:"essentials,omitempty"`
	RuleDirs   []string `yaml:"rule_dirs,omitempty" json:"rule_dirs,omitempty"`
}

// ToolsConfig configures deterministic static analyzers fused into review prompts.
type ToolsConfig struct {
	AstGrep      AstGrepConfig `yaml:"ast_grep,omitempty" json:"ast_grep,omitempty"`
	Gitleaks     ToggleConfig  `yaml:"gitleaks,omitempty" json:"gitleaks,omitempty"`
	Semgrep      ToggleConfig  `yaml:"semgrep,omitempty" json:"semgrep,omitempty"`
	GolangciLint ToggleConfig  `yaml:"golangci_lint,omitempty" json:"golangci_lint,omitempty"`
	Ruff         ToggleConfig  `yaml:"ruff,omitempty" json:"ruff,omitempty"`
	ESLint       ToggleConfig  `yaml:"eslint,omitempty" json:"eslint,omitempty"`
	Biome        ToggleConfig  `yaml:"biome,omitempty" json:"biome,omitempty"`
	Shellcheck   ToggleConfig  `yaml:"shellcheck,omitempty" json:"shellcheck,omitempty"`
	Actionlint   ToggleConfig  `yaml:"actionlint,omitempty" json:"actionlint,omitempty"`
	Hadolint     ToggleConfig  `yaml:"hadolint,omitempty" json:"hadolint,omitempty"`
}

// ChatConfig controls interactive @smort PR conversation behavior.
type ChatConfig struct {
	AutoReply *bool `yaml:"auto_reply,omitempty" json:"auto_reply,omitempty"`
}

// KnowledgeBaseConfig configures team learnings and automatic repo guideline discovery.
type KnowledgeBaseConfig struct {
	OptOut         *bool                `yaml:"opt_out,omitempty" json:"opt_out,omitempty"`
	Learnings      LearningsConfig      `yaml:"learnings,omitempty" json:"learnings,omitempty"`
	CodeGuidelines CodeGuidelinesConfig `yaml:"code_guidelines,omitempty" json:"code_guidelines,omitempty"`
}

// LearningsConfig controls persistence scope for extracted review learnings.
type LearningsConfig struct {
	Scope string `yaml:"scope,omitempty" json:"scope,omitempty"`
}

// CodeGuidelinesConfig controls automatic ingestion of repo AI/coding guideline docs.
type CodeGuidelinesConfig struct {
	Enabled      *bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	AutoDetect   *bool    `yaml:"auto_detect,omitempty" json:"auto_detect,omitempty"`
	FilePatterns []string `yaml:"file_patterns,omitempty" json:"file_patterns,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func boolVal(p *bool, fallback bool) bool {
	if p == nil {
		return fallback
	}
	return *p
}

// Default returns a Config populated with Smort's default settings.
func Default() *Config {
	return &Config{
		Language: "en-US",
		Reviews: ReviewsConfig{
			Profile:             ProfileAssertive,
			HighLevelSummary:    boolPtr(true),
			SequenceDiagrams:    boolPtr(true),
			CollapseWalkthrough: boolPtr(false),
			ReviewStatus:        boolPtr(true),
			CommitStatus:        boolPtr(true),
			AutoResolveOutdated: boolPtr(true),
			AIAgentPrompts:      boolPtr(true),
			AISlopDetection:     boolPtr(true),
			AutoReview: AutoReviewConfig{
				Enabled:     boolPtr(true),
				Drafts:      boolPtr(false),
				Incremental: boolPtr(true),
			},
			PreMergeChecks: PreMergeChecksConfig{
				TitleCheck:       boolPtr(true),
				DescriptionCheck: boolPtr(true),
				IssueAssessment:  boolPtr(true),
			},
			FinishingTouches: FinishingTouchesConfig{
				Docstrings: ToggleConfig{Enabled: boolPtr(true)},
				UnitTests:  ToggleConfig{Enabled: boolPtr(true)},
			},
			Tools: ToolsConfig{
				AstGrep:      AstGrepConfig{Enabled: boolPtr(true), Essentials: boolPtr(true)},
				Gitleaks:     ToggleConfig{Enabled: boolPtr(true)},
				Semgrep:      ToggleConfig{Enabled: boolPtr(true)},
				GolangciLint: ToggleConfig{Enabled: boolPtr(true)},
				Ruff:         ToggleConfig{Enabled: boolPtr(true)},
				ESLint:       ToggleConfig{Enabled: boolPtr(true)},
				Biome:        ToggleConfig{Enabled: boolPtr(true)},
				Shellcheck:   ToggleConfig{Enabled: boolPtr(true)},
				Actionlint:   ToggleConfig{Enabled: boolPtr(true)},
				Hadolint:     ToggleConfig{Enabled: boolPtr(true)},
			},
		},
		Chat: ChatConfig{
			AutoReply: boolPtr(true),
		},
		KnowledgeBase: KnowledgeBaseConfig{
			OptOut:    boolPtr(false),
			Learnings: LearningsConfig{Scope: LearningsScopeAuto},
			CodeGuidelines: CodeGuidelinesConfig{
				Enabled:    boolPtr(true),
				AutoDetect: boolPtr(true),
			},
		},
	}
}

// EffectiveProfile returns the normalized review profile, defaulting to assertive.
func (c *Config) EffectiveProfile() string {
	if c == nil || strings.TrimSpace(c.Reviews.Profile) == "" {
		return ProfileAssertive
	}
	return strings.ToLower(strings.TrimSpace(c.Reviews.Profile))
}

// EffectiveAISlopDetection reports whether AI-slop review heuristics are enabled.
func (c *Config) EffectiveAISlopDetection() bool {
	if c == nil {
		return true
	}
	return boolVal(c.Reviews.AISlopDetection, true)
}

// EffectiveCodeGuidelinesEnabled reports whether automatic coding guideline ingestion is enabled.
func (c *Config) EffectiveCodeGuidelinesEnabled() bool {
	if c == nil {
		return true
	}
	return boolVal(c.KnowledgeBase.CodeGuidelines.Enabled, true)
}

// EffectiveCodeGuidelinesAutoDetect reports whether built-in guideline paths are scanned.
func (c *Config) EffectiveCodeGuidelinesAutoDetect() bool {
	if c == nil {
		return true
	}
	return boolVal(c.KnowledgeBase.CodeGuidelines.AutoDetect, true)
}

// ToolEnabled reports whether the named static analyzer is enabled in config (defaults to true).
func (t ToolsConfig) ToolEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ast-grep", "ast_grep":
		return boolVal(t.AstGrep.Enabled, true)
	case "gitleaks":
		return boolVal(t.Gitleaks.Enabled, true)
	case "semgrep":
		return boolVal(t.Semgrep.Enabled, true)
	case "golangci-lint", "golangci_lint":
		return boolVal(t.GolangciLint.Enabled, true)
	case "ruff":
		return boolVal(t.Ruff.Enabled, true)
	case "eslint":
		return boolVal(t.ESLint.Enabled, true)
	case "biome":
		return boolVal(t.Biome.Enabled, true)
	case "shellcheck":
		return boolVal(t.Shellcheck.Enabled, true)
	case "actionlint":
		return boolVal(t.Actionlint.Enabled, true)
	case "hadolint":
		return boolVal(t.Hadolint.Enabled, true)
	default:
		return false
	}
}

// Parse decodes a strict YAML document into Config and validates every field.
// Empty or comment-only documents yield an empty Config (which uses defaults via accessors).
func Parse(data []byte) (*Config, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return &Config{}, nil
	}
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return &Config{}, nil
		}
		return nil, fmt.Errorf("parse .smort.yaml: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate checks every configured field for structural and semantic validity.
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var errs []string

	if p := strings.ToLower(strings.TrimSpace(c.Reviews.Profile)); p != "" {
		if p != ProfileChill && p != ProfileAssertive {
			errs = append(errs, fmt.Sprintf("reviews.profile %q must be %q or %q", c.Reviews.Profile, ProfileChill, ProfileAssertive))
		}
	}
	if e := strings.ToLower(strings.TrimSpace(c.Reviews.Effort)); e != "" {
		if e != "low" && e != "medium" && e != "high" {
			errs = append(errs, fmt.Sprintf("reviews.effort %q must be one of low, medium, high", c.Reviews.Effort))
		}
	}
	if c.Reviews.MaxTokensBudget < 0 {
		errs = append(errs, fmt.Sprintf("reviews.max_tokens_budget (%d) must be >= 0", c.Reviews.MaxTokensBudget))
	}

	for i, raw := range c.Reviews.PathFilters {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed == "!" {
			errs = append(errs, fmt.Sprintf("reviews.path_filters[%d] must be a non-empty glob pattern", i))
			continue
		}
		pat := strings.TrimPrefix(trimmed, "!")
		if !doublestar.ValidatePattern(pat) {
			errs = append(errs, fmt.Sprintf("reviews.path_filters[%d] %q is not a valid glob pattern", i, raw))
		}
	}

	for i, pi := range c.Reviews.PathInstructions {
		path := strings.TrimSpace(pi.Path)
		if path == "" {
			errs = append(errs, fmt.Sprintf("reviews.path_instructions[%d].path must not be empty", i))
		} else if !doublestar.ValidatePattern(path) {
			errs = append(errs, fmt.Sprintf("reviews.path_instructions[%d].path %q is not a valid glob pattern", i, pi.Path))
		}
		if strings.TrimSpace(pi.Instructions) == "" {
			errs = append(errs, fmt.Sprintf("reviews.path_instructions[%d].instructions must not be empty", i))
		}
	}

	for i, cc := range c.Reviews.PreMergeChecks.CustomChecks {
		if strings.TrimSpace(cc.Name) == "" {
			errs = append(errs, fmt.Sprintf("reviews.pre_merge_checks.custom_checks[%d].name must not be empty", i))
		}
		if strings.TrimSpace(cc.Instructions) == "" {
			errs = append(errs, fmt.Sprintf("reviews.pre_merge_checks.custom_checks[%d].instructions must not be empty", i))
		}
		if m := strings.ToLower(strings.TrimSpace(cc.Mode)); m != "" && m != "warning" && m != "error" {
			errs = append(errs, fmt.Sprintf("reviews.pre_merge_checks.custom_checks[%d].mode %q must be \"warning\" or \"error\"", i, cc.Mode))
		}
	}

	for i, dir := range c.Reviews.Tools.AstGrep.RuleDirs {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" {
			errs = append(errs, fmt.Sprintf("reviews.tools.ast_grep.rule_dirs[%d] must not be empty", i))
			continue
		}
		if !filepath.IsLocal(trimmed) {
			errs = append(errs, fmt.Sprintf("reviews.tools.ast_grep.rule_dirs[%d] %q must be a repo-relative path without '..' traversal", i, dir))
		}
	}

	if scope := strings.ToLower(strings.TrimSpace(c.KnowledgeBase.Learnings.Scope)); scope != "" {
		if scope != LearningsScopeAuto && scope != LearningsScopeLocal && scope != LearningsScopeGlobal {
			errs = append(errs, fmt.Sprintf("knowledge_base.learnings.scope %q must be one of auto, local, global", c.KnowledgeBase.Learnings.Scope))
		}
	}

	for i, pat := range c.KnowledgeBase.CodeGuidelines.FilePatterns {
		trimmed := strings.TrimSpace(pat)
		if trimmed == "" {
			errs = append(errs, fmt.Sprintf("knowledge_base.code_guidelines.file_patterns[%d] must not be empty", i))
			continue
		}
		if !doublestar.ValidatePattern(trimmed) {
			errs = append(errs, fmt.Sprintf("knowledge_base.code_guidelines.file_patterns[%d] %q is not a valid glob pattern", i, pat))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("invalid .smort.yaml:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

// SplitPathFilters partitions gitignore-style path_filters into positive include
// globs and negated exclude globs (with leading '!' removed).
func SplitPathFilters(filters []string) (include []string, exclude []string) {
	for _, raw := range filters {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed == "!" {
			continue
		}
		if pat, neg := strings.CutPrefix(trimmed, "!"); neg {
			exclude = append(exclude, pat)
		} else {
			include = append(include, trimmed)
		}
	}
	return include, exclude
}

// Discover finds .smort.yaml (preferred) or .smort.yml at repoDir.
// Returns ("", false, nil) when neither exists.
func Discover(repoDir string) (string, bool, error) {
	if repoDir == "" {
		return "", false, nil
	}
	for _, name := range []string{PrimaryFilename, FallbackFilename} {
		candidate := filepath.Join(repoDir, name)
		if _, err := os.Lstat(candidate); err == nil {
			return candidate, true, nil
		} else if !os.IsNotExist(err) {
			return "", false, fmt.Errorf("stat %s: %w", candidate, err)
		}
	}
	return "", false, nil
}

// LoadRepo discovers and parses .smort.yaml / .smort.yml inside repoDir with
// symlink confinement and a 512 KiB size cap. Returns (nil, "", nil) when no
// config file exists in repoDir.
func LoadRepo(repoDir string, strict bool) (*Config, string, error) {
	if repoDir == "" {
		return nil, "", nil
	}
	confineRoot, err := pathutil.CanonicalPath(repoDir)
	if err != nil {
		return nil, "", fmt.Errorf("resolve repo dir %s: %w", repoDir, err)
	}
	path, found, err := Discover(repoDir)
	if err != nil || !found {
		return nil, "", err
	}

	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		if os.IsNotExist(err) && !strict {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("resolve %s: %w", path, err)
	}
	if !pathutil.WithinBase(confineRoot, resolved) {
		if strict {
			return nil, "", fmt.Errorf("config file escapes repo dir: %s", path)
		}
		fmt.Fprintf(os.Stderr, "[smort] WARNING: config file escapes repo dir: %s\n", path)
		return nil, "", nil
	}

	data, err := readConfinedRegularFile(resolved, confineRoot, maxConfigBytes)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}

// LoadFile reads and validates an explicit config file path (used by `smort config validate <file>`).
func LoadFile(path string) (*Config, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxConfigBytes {
		return nil, fmt.Errorf("%s exceeds max size (%d bytes)", path, maxConfigBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return Parse(data)
}

func readConfinedRegularFile(resolved, root string, limit int64) ([]byte, error) {
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file")
	}
	if limit > 0 && info.Size() > limit {
		return nil, fmt.Errorf("file too large (%d bytes, max %d)", info.Size(), limit)
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenInRoot(root, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file too large (max %d bytes)", limit)
	}
	return data, nil
}

// Merge overlays non-zero fields of override onto a deep copy of base.
// Typically used to layer Org policy → Repo .smort.yaml.
func Merge(base, override *Config) *Config {
	out := cloneConfig(base)
	if override == nil {
		return out
	}
	if override.Language != "" {
		out.Language = override.Language
	}
	if override.ToneInstructions != "" {
		out.ToneInstructions = override.ToneInstructions
	}

	r := &out.Reviews
	or := &override.Reviews
	if or.Profile != "" {
		r.Profile = or.Profile
	}
	r.HighLevelSummary = mergeBool(r.HighLevelSummary, or.HighLevelSummary)
	r.SequenceDiagrams = mergeBool(r.SequenceDiagrams, or.SequenceDiagrams)
	r.CollapseWalkthrough = mergeBool(r.CollapseWalkthrough, or.CollapseWalkthrough)
	r.ReviewStatus = mergeBool(r.ReviewStatus, or.ReviewStatus)
	r.CommitStatus = mergeBool(r.CommitStatus, or.CommitStatus)
	r.AutoResolveOutdated = mergeBool(r.AutoResolveOutdated, or.AutoResolveOutdated)
	r.AIAgentPrompts = mergeBool(r.AIAgentPrompts, or.AIAgentPrompts)
	r.AISlopDetection = mergeBool(r.AISlopDetection, or.AISlopDetection)
	if or.Effort != "" {
		r.Effort = or.Effort
	}
	if or.MaxTokensBudget > 0 {
		r.MaxTokensBudget = or.MaxTokensBudget
	}

	r.AutoReview.Enabled = mergeBool(r.AutoReview.Enabled, or.AutoReview.Enabled)
	r.AutoReview.Drafts = mergeBool(r.AutoReview.Drafts, or.AutoReview.Drafts)
	r.AutoReview.Incremental = mergeBool(r.AutoReview.Incremental, or.AutoReview.Incremental)
	if len(or.AutoReview.BaseBranches) > 0 {
		r.AutoReview.BaseBranches = append([]string(nil), or.AutoReview.BaseBranches...)
	}
	if len(or.AutoReview.IgnoreTitleKeywords) > 0 {
		r.AutoReview.IgnoreTitleKeywords = append([]string(nil), or.AutoReview.IgnoreTitleKeywords...)
	}

	if len(or.PathFilters) > 0 {
		r.PathFilters = append(r.PathFilters, or.PathFilters...)
	}
	if len(or.PathInstructions) > 0 {
		// Override instructions precede base instructions because first match wins.
		merged := make([]PathInstruction, 0, len(or.PathInstructions)+len(r.PathInstructions))
		for _, pi := range or.PathInstructions {
			merged = append(merged, clonePathInstruction(pi))
		}
		merged = append(merged, r.PathInstructions...)
		r.PathInstructions = merged
	}

	r.PreMergeChecks.TitleCheck = mergeBool(r.PreMergeChecks.TitleCheck, or.PreMergeChecks.TitleCheck)
	r.PreMergeChecks.DescriptionCheck = mergeBool(r.PreMergeChecks.DescriptionCheck, or.PreMergeChecks.DescriptionCheck)
	r.PreMergeChecks.IssueAssessment = mergeBool(r.PreMergeChecks.IssueAssessment, or.PreMergeChecks.IssueAssessment)
	if len(or.PreMergeChecks.CustomChecks) > 0 {
		r.PreMergeChecks.CustomChecks = append(r.PreMergeChecks.CustomChecks, or.PreMergeChecks.CustomChecks...)
	}

	r.FinishingTouches.Docstrings.Enabled = mergeBool(r.FinishingTouches.Docstrings.Enabled, or.FinishingTouches.Docstrings.Enabled)
	r.FinishingTouches.UnitTests.Enabled = mergeBool(r.FinishingTouches.UnitTests.Enabled, or.FinishingTouches.UnitTests.Enabled)

	r.Tools.AstGrep.Enabled = mergeBool(r.Tools.AstGrep.Enabled, or.Tools.AstGrep.Enabled)
	r.Tools.AstGrep.Essentials = mergeBool(r.Tools.AstGrep.Essentials, or.Tools.AstGrep.Essentials)
	if len(or.Tools.AstGrep.RuleDirs) > 0 {
		r.Tools.AstGrep.RuleDirs = append([]string(nil), or.Tools.AstGrep.RuleDirs...)
	}
	r.Tools.Gitleaks.Enabled = mergeBool(r.Tools.Gitleaks.Enabled, or.Tools.Gitleaks.Enabled)
	r.Tools.Semgrep.Enabled = mergeBool(r.Tools.Semgrep.Enabled, or.Tools.Semgrep.Enabled)
	r.Tools.GolangciLint.Enabled = mergeBool(r.Tools.GolangciLint.Enabled, or.Tools.GolangciLint.Enabled)
	r.Tools.Ruff.Enabled = mergeBool(r.Tools.Ruff.Enabled, or.Tools.Ruff.Enabled)
	r.Tools.ESLint.Enabled = mergeBool(r.Tools.ESLint.Enabled, or.Tools.ESLint.Enabled)
	r.Tools.Biome.Enabled = mergeBool(r.Tools.Biome.Enabled, or.Tools.Biome.Enabled)
	r.Tools.Shellcheck.Enabled = mergeBool(r.Tools.Shellcheck.Enabled, or.Tools.Shellcheck.Enabled)
	r.Tools.Actionlint.Enabled = mergeBool(r.Tools.Actionlint.Enabled, or.Tools.Actionlint.Enabled)
	r.Tools.Hadolint.Enabled = mergeBool(r.Tools.Hadolint.Enabled, or.Tools.Hadolint.Enabled)

	out.Chat.AutoReply = mergeBool(out.Chat.AutoReply, override.Chat.AutoReply)
	out.KnowledgeBase.OptOut = mergeBool(out.KnowledgeBase.OptOut, override.KnowledgeBase.OptOut)
	if override.KnowledgeBase.Learnings.Scope != "" {
		out.KnowledgeBase.Learnings.Scope = override.KnowledgeBase.Learnings.Scope
	}
	out.KnowledgeBase.CodeGuidelines.Enabled = mergeBool(out.KnowledgeBase.CodeGuidelines.Enabled, override.KnowledgeBase.CodeGuidelines.Enabled)
	out.KnowledgeBase.CodeGuidelines.AutoDetect = mergeBool(out.KnowledgeBase.CodeGuidelines.AutoDetect, override.KnowledgeBase.CodeGuidelines.AutoDetect)
	if len(override.KnowledgeBase.CodeGuidelines.FilePatterns) > 0 {
		out.KnowledgeBase.CodeGuidelines.FilePatterns = append(out.KnowledgeBase.CodeGuidelines.FilePatterns, override.KnowledgeBase.CodeGuidelines.FilePatterns...)
	}

	return out
}

func mergeBool(base, override *bool) *bool {
	if override != nil {
		return boolPtr(*override)
	}
	if base != nil {
		return boolPtr(*base)
	}
	return nil
}

func clonePathInstruction(pi PathInstruction) PathInstruction {
	cp := pi
	if pi.MergeSystemRule != nil {
		cp.MergeSystemRule = boolPtr(*pi.MergeSystemRule)
	}
	return cp
}

func cloneConfig(src *Config) *Config {
	if src == nil {
		return &Config{}
	}
	cp := *src
	cp.Reviews.HighLevelSummary = mergeBool(src.Reviews.HighLevelSummary, nil)
	cp.Reviews.SequenceDiagrams = mergeBool(src.Reviews.SequenceDiagrams, nil)
	cp.Reviews.CollapseWalkthrough = mergeBool(src.Reviews.CollapseWalkthrough, nil)
	cp.Reviews.ReviewStatus = mergeBool(src.Reviews.ReviewStatus, nil)
	cp.Reviews.CommitStatus = mergeBool(src.Reviews.CommitStatus, nil)
	cp.Reviews.AutoResolveOutdated = mergeBool(src.Reviews.AutoResolveOutdated, nil)
	cp.Reviews.AIAgentPrompts = mergeBool(src.Reviews.AIAgentPrompts, nil)
	cp.Reviews.AISlopDetection = mergeBool(src.Reviews.AISlopDetection, nil)
	cp.Reviews.AutoReview.Enabled = mergeBool(src.Reviews.AutoReview.Enabled, nil)
	cp.Reviews.AutoReview.Drafts = mergeBool(src.Reviews.AutoReview.Drafts, nil)
	cp.Reviews.AutoReview.Incremental = mergeBool(src.Reviews.AutoReview.Incremental, nil)
	cp.Reviews.AutoReview.BaseBranches = append([]string(nil), src.Reviews.AutoReview.BaseBranches...)
	cp.Reviews.AutoReview.IgnoreTitleKeywords = append([]string(nil), src.Reviews.AutoReview.IgnoreTitleKeywords...)
	cp.Reviews.PathFilters = append([]string(nil), src.Reviews.PathFilters...)
	if len(src.Reviews.PathInstructions) > 0 {
		cp.Reviews.PathInstructions = make([]PathInstruction, len(src.Reviews.PathInstructions))
		for i, pi := range src.Reviews.PathInstructions {
			cp.Reviews.PathInstructions[i] = clonePathInstruction(pi)
		}
	}
	cp.Reviews.PreMergeChecks.TitleCheck = mergeBool(src.Reviews.PreMergeChecks.TitleCheck, nil)
	cp.Reviews.PreMergeChecks.DescriptionCheck = mergeBool(src.Reviews.PreMergeChecks.DescriptionCheck, nil)
	cp.Reviews.PreMergeChecks.IssueAssessment = mergeBool(src.Reviews.PreMergeChecks.IssueAssessment, nil)
	cp.Reviews.PreMergeChecks.CustomChecks = append([]CustomCheck(nil), src.Reviews.PreMergeChecks.CustomChecks...)
	cp.Reviews.FinishingTouches.Docstrings.Enabled = mergeBool(src.Reviews.FinishingTouches.Docstrings.Enabled, nil)
	cp.Reviews.FinishingTouches.UnitTests.Enabled = mergeBool(src.Reviews.FinishingTouches.UnitTests.Enabled, nil)
	cp.Reviews.Tools.AstGrep.Enabled = mergeBool(src.Reviews.Tools.AstGrep.Enabled, nil)
	cp.Reviews.Tools.AstGrep.Essentials = mergeBool(src.Reviews.Tools.AstGrep.Essentials, nil)
	cp.Reviews.Tools.AstGrep.RuleDirs = append([]string(nil), src.Reviews.Tools.AstGrep.RuleDirs...)
	cp.Reviews.Tools.Gitleaks.Enabled = mergeBool(src.Reviews.Tools.Gitleaks.Enabled, nil)
	cp.Reviews.Tools.Semgrep.Enabled = mergeBool(src.Reviews.Tools.Semgrep.Enabled, nil)
	cp.Reviews.Tools.GolangciLint.Enabled = mergeBool(src.Reviews.Tools.GolangciLint.Enabled, nil)
	cp.Reviews.Tools.Ruff.Enabled = mergeBool(src.Reviews.Tools.Ruff.Enabled, nil)
	cp.Reviews.Tools.ESLint.Enabled = mergeBool(src.Reviews.Tools.ESLint.Enabled, nil)
	cp.Reviews.Tools.Biome.Enabled = mergeBool(src.Reviews.Tools.Biome.Enabled, nil)
	cp.Reviews.Tools.Shellcheck.Enabled = mergeBool(src.Reviews.Tools.Shellcheck.Enabled, nil)
	cp.Reviews.Tools.Actionlint.Enabled = mergeBool(src.Reviews.Tools.Actionlint.Enabled, nil)
	cp.Reviews.Tools.Hadolint.Enabled = mergeBool(src.Reviews.Tools.Hadolint.Enabled, nil)
	cp.Chat.AutoReply = mergeBool(src.Chat.AutoReply, nil)
	cp.KnowledgeBase.OptOut = mergeBool(src.KnowledgeBase.OptOut, nil)
	cp.KnowledgeBase.CodeGuidelines.Enabled = mergeBool(src.KnowledgeBase.CodeGuidelines.Enabled, nil)
	cp.KnowledgeBase.CodeGuidelines.AutoDetect = mergeBool(src.KnowledgeBase.CodeGuidelines.AutoDetect, nil)
	cp.KnowledgeBase.CodeGuidelines.FilePatterns = append([]string(nil), src.KnowledgeBase.CodeGuidelines.FilePatterns...)
	return &cp
}

// StarterYAML returns a commented starter .smort.yaml ready for `smort config init`.
func StarterYAML() string {
	return `# yaml-language-server: $schema=` + SchemaURL + `
language: en-US
tone_instructions: "Be direct, concrete, and concise. Prioritize correctness and security."

reviews:
  # Review strictness: "chill" (high-signal defects only) or "assertive" (thorough + nitpicks)
  profile: assertive
  high_level_summary: true
  sequence_diagrams: true
  collapse_walkthrough: false
  review_status: true
  commit_status: true
  auto_resolve_outdated: true
  ai_agent_prompts: true
  ai_slop_detection: true
  effort: medium
  max_tokens_budget: 0

  auto_review:
    enabled: true
    drafts: false
    incremental: true
    base_branches: ["main"]
    ignore_title_keywords: ["WIP", "DO NOT MERGE"]

  path_filters:
    - "!**/vendor/**"
    - "!**/*.generated.*"
    - "!dist/**"

  # path_instructions:
  #   - path: "src/api/**"
  #     instructions: |
  #       Verify request authentication, input validation, and structured error responses.
  #     merge_system_rule: true

  pre_merge_checks:
    title_check: true
    description_check: true
    issue_assessment: true

  finishing_touches:
    docstrings:
      enabled: true
    unit_tests:
      enabled: true

  tools:
    ast_grep:
      enabled: true
      essentials: true
    gitleaks:
      enabled: true
    semgrep:
      enabled: true
    golangci_lint:
      enabled: true
    ruff:
      enabled: true
    eslint:
      enabled: true
    biome:
      enabled: true
    shellcheck:
      enabled: true
    actionlint:
      enabled: true
    hadolint:
      enabled: true

chat:
  auto_reply: true

knowledge_base:
  opt_out: false
  learnings:
    scope: auto
  code_guidelines:
    enabled: true
    auto_detect: true
    file_patterns: []
`
}
