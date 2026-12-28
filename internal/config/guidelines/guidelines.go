// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package guidelines discovers and loads repository coding guideline files
// (AGENTS.md, CLAUDE.md, .cursorrules, .cursor/rules/*, copilot-instructions.md,
// and user-configured file_patterns) with repo confinement and prompt budgeting.
package guidelines

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/smolboon/smort-code-review/internal/gitcmd"
	"github.com/smolboon/smort-code-review/internal/pathutil"
	"go.yaml.in/yaml/v4"
)

const (
	defaultMaxFileBytes  = 32 * 1024
	defaultMaxTotalBytes = 64 * 1024
	gitReadTimeout       = 10 * time.Second
)

// DefaultAutoDetectPatterns lists well-known repository coding guideline files
// discovered automatically when code_guidelines.auto_detect is true.
var DefaultAutoDetectPatterns = []string{
	"AGENTS.md",
	"CLAUDE.md",
	".cursorrules",
	".cursor/rules/**/*.mdc",
	".cursor/rules/**/*.md",
	".github/copilot-instructions.md",
	".github/instructions/**/*.instructions.md",
}

// Options controls guideline discovery, confinement, and byte ceilings.
type Options struct {
	Enabled       bool
	AutoDetect    bool
	FilePatterns  []string
	Ref           string         // optional git ref; empty reads the working tree
	Runner        *gitcmd.Runner // optional git subprocess limiter when Ref != ""
	MaxFileBytes  int
	MaxTotalBytes int
}

// Document is a single loaded coding guideline file.
type Document struct {
	Path        string   // repo-relative POSIX path
	Content     string   // body with frontmatter stripped
	Globs       []string // optional path scope (from .mdc/.instructions.md frontmatter); empty = repo-wide
	AlwaysApply bool     // true when document applies to all files regardless of Globs
	Truncated   bool
}

// AppliesTo reports whether this guideline applies to the given repo-relative path.
func (d Document) AppliesTo(targetPath string) bool {
	if d.AlwaysApply || len(d.Globs) == 0 {
		return true
	}
	normalized := strings.ToLower(filepath.ToSlash(targetPath))
	for _, g := range d.Globs {
		if matched, _ := doublestar.Match(strings.ToLower(g), normalized); matched {
			return true
		}
	}
	return false
}

// Set holds all loaded repository coding guideline documents in deterministic order.
type Set struct {
	Documents []Document
}

// ForPaths returns the subset of guideline documents relevant to at least one
// path in targetPaths. When targetPaths is empty, all repo-wide documents are returned.
func (s *Set) ForPaths(targetPaths []string) []Document {
	if s == nil || len(s.Documents) == 0 {
		return nil
	}
	var out []Document
	for _, doc := range s.Documents {
		if len(targetPaths) == 0 {
			if doc.AlwaysApply || len(doc.Globs) == 0 {
				out = append(out, doc)
			}
			continue
		}
		for _, p := range targetPaths {
			if doc.AppliesTo(p) {
				out = append(out, doc)
				break
			}
		}
	}
	return out
}

// FormatForPaths formats all applicable guidelines for targetPaths into a
// deterministic Markdown/XML block ready for review prompt injection.
func (s *Set) FormatForPaths(targetPaths []string) string {
	docs := s.ForPaths(targetPaths)
	if len(docs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<repository_guidelines>\n")
	for i, doc := range docs {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString("<guideline path=\"")
		sb.WriteString(doc.Path)
		sb.WriteString("\">\n")
		sb.WriteString(doc.Content)
		if doc.Truncated {
			sb.WriteString("\n...[truncated]")
		}
		sb.WriteString("\n</guideline>")
	}
	sb.WriteString("\n</repository_guidelines>")
	return sb.String()
}

// Discover loads coding guideline files from repoDir according to opts.
// Invalid/unreadable individual files are skipped silently so guidelines never
// block a review; confinement violations are always skipped.
func Discover(repoDir string, opts Options) (*Set, error) {
	if !opts.Enabled || repoDir == "" {
		return &Set{}, nil
	}

	patterns := make([]string, 0, len(DefaultAutoDetectPatterns)+len(opts.FilePatterns))
	if opts.AutoDetect {
		patterns = append(patterns, DefaultAutoDetectPatterns...)
	}
	for _, pat := range opts.FilePatterns {
		if trimmed := strings.TrimSpace(pat); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}
	if len(patterns) == 0 {
		return &Set{}, nil
	}

	maxFile := opts.MaxFileBytes
	if maxFile <= 0 {
		maxFile = defaultMaxFileBytes
	}
	maxTotal := opts.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = defaultMaxTotalBytes
	}

	var (
		paths []string
		err   error
	)
	if opts.Ref != "" {
		paths, err = listGitTreePaths(repoDir, opts.Ref, opts.Runner, patterns)
	} else {
		paths, err = listWorkspacePaths(repoDir, patterns)
	}
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return &Set{}, nil
	}

	confineRoot := ""
	if opts.Ref == "" {
		confineRoot, err = pathutil.CanonicalPath(repoDir)
		if err != nil {
			return nil, fmt.Errorf("resolve repo dir %s: %w", repoDir, err)
		}
	}

	set := &Set{}
	remaining := maxTotal
	for _, relPath := range paths {
		if remaining <= 0 {
			break
		}
		fileLimit := min(maxFile, remaining)
		raw, truncated, ok := readGuidelineFile(repoDir, confineRoot, opts.Ref, opts.Runner, relPath, fileLimit)
		if !ok {
			continue
		}
		doc := parseDocument(relPath, raw, truncated)
		if doc.Content == "" {
			continue
		}
		remaining -= len(doc.Content)
		set.Documents = append(set.Documents, doc)
	}
	return set, nil
}

func matchAnyPattern(relSlash string, patterns []string) bool {
	lower := strings.ToLower(relSlash)
	for _, pat := range patterns {
		if matched, _ := doublestar.Match(strings.ToLower(filepath.ToSlash(pat)), lower); matched {
			return true
		}
	}
	return false
}

func listWorkspacePaths(repoDir string, patterns []string) ([]string, error) {
	skipDirs := map[string]bool{
		".git":         true,
		"node_modules": true,
		"vendor":       true,
		"dist":         true,
		"_site":        true,
		".vercel":      true,
	}
	var matched []string
	err := filepath.WalkDir(repoDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path != repoDir && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(repoDir, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if matchAnyPattern(relSlash, patterns) {
			matched = append(matched, relSlash)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(matched)
	return slices.Compact(matched), nil
}

func listGitTreePaths(repoDir, ref string, runner *gitcmd.Runner, patterns []string) ([]string, error) {
	out, err := runGit(repoDir, runner, "-c", "core.quotepath=false", "ls-tree", "-r", "--name-only", ref)
	if err != nil {
		return nil, fmt.Errorf("list guideline paths at %s: %w", ref, err)
	}
	var matched []string
	for line := range strings.SplitSeq(string(out), "\n") {
		p := strings.TrimSpace(line)
		if p == "" {
			continue
		}
		if matchAnyPattern(p, patterns) {
			matched = append(matched, p)
		}
	}
	slices.Sort(matched)
	return slices.Compact(matched), nil
}

func readGuidelineFile(repoDir, confineRoot, ref string, runner *gitcmd.Runner, relSlash string, limit int) (string, bool, bool) {
	if ref != "" {
		out, err := runGit(repoDir, runner, "-c", "core.quotepath=false", "show", "--end-of-options", ref+":"+relSlash)
		if err != nil {
			return "", false, false
		}
		return clampUTF8(out, limit)
	}

	abs := filepath.Join(repoDir, filepath.FromSlash(relSlash))
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || !pathutil.WithinBase(confineRoot, resolved) {
		return "", false, false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", false, false
	}
	rel, err := filepath.Rel(confineRoot, resolved)
	if err != nil {
		return "", false, false
	}
	f, err := os.OpenInRoot(confineRoot, rel)
	if err != nil {
		return "", false, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", false, false
	}
	return clampUTF8(data, limit)
}

func clampUTF8(data []byte, limit int) (string, bool, bool) {
	if len(data) == 0 {
		return "", false, false
	}
	truncated := false
	if len(data) > limit {
		data = data[:limit]
		truncated = true
	}
	return strings.TrimSpace(string(data)), truncated, true
}

func runGit(repoDir string, runner *gitcmd.Runner, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitReadTimeout)
	defer cancel()
	if runner != nil {
		return runner.Output(ctx, repoDir, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repoDir
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

type frontmatter struct {
	Globs       any   `yaml:"globs"`
	ApplyTo     any   `yaml:"applyTo"`
	AlwaysApply *bool `yaml:"alwaysApply"`
}

func parseDocument(relPath, raw string, truncated bool) Document {
	doc := Document{
		Path:      relPath,
		Content:   strings.TrimSpace(raw),
		Truncated: truncated,
	}

	// Parse YAML frontmatter on .mdc and .instructions.md files so path-scoped
	// rules only inject into file groups that match their declared globs.
	lower := strings.ToLower(relPath)
	if !strings.HasSuffix(lower, ".mdc") && !strings.HasSuffix(lower, ".instructions.md") {
		doc.AlwaysApply = true
		return doc
	}

	fmText, body, hasFM := splitFrontmatter(raw)
	if !hasFM {
		doc.AlwaysApply = true
		return doc
	}
	doc.Content = strings.TrimSpace(body)

	var fm frontmatter
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		doc.AlwaysApply = true
		return doc
	}

	doc.Globs = append(doc.Globs, extractGlobs(fm.Globs)...)
	doc.Globs = append(doc.Globs, extractGlobs(fm.ApplyTo)...)
	if fm.AlwaysApply != nil {
		doc.AlwaysApply = *fm.AlwaysApply
	} else if len(doc.Globs) == 0 {
		doc.AlwaysApply = true
	}
	return doc
}

func splitFrontmatter(raw string) (string, string, bool) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", raw, false
	}
	rest := normalized[len("---\n"):]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			return rest[:len(rest)-len("\n---")], "", true
		}
		return "", raw, false
	}
	return rest[:idx], rest[idx+len("\n---\n"):], true
}

func extractGlobs(v any) []string {
	switch t := v.(type) {
	case string:
		var out []string
		for part := range strings.SplitSeq(t, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
		return out
	case []any:
		var out []string
		for _, item := range t {
			if s, ok := item.(string); ok {
				if p := strings.TrimSpace(s); p != "" {
					out = append(out, p)
				}
			}
		}
		return out
	default:
		return nil
	}
}
