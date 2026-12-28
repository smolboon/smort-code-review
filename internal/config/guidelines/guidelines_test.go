// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package guidelines

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/gitcmd"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func TestDiscoverAutoDetectAndCursorFrontmatter(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, repo, "AGENTS.md", "# Agent Rules\nAlways write tests.")
	writeFile(t, repo, "CLAUDE.md", "# Claude\nKeep diffs focused.")
	writeFile(t, repo, ".cursor/rules/go.mdc", "---\nglobs:\n  - \"**/*.go\"\nalwaysApply: false\n---\nPrefer table-driven tests.")
	writeFile(t, repo, ".github/instructions/api.instructions.md", "---\napplyTo: \"api/**/*.ts, src/api/**/*.ts\"\n---\nValidate all inputs.")
	writeFile(t, repo, "node_modules/AGENTS.md", "ignored dependency")

	set, err := Discover(repo, Options{Enabled: true, AutoDetect: true})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(set.Documents) != 4 {
		t.Fatalf("got %d docs, want 4: %+v", len(set.Documents), set.Documents)
	}

	// Go file gets AGENTS.md, CLAUDE.md, and go.mdc (not api.instructions.md).
	goFormatted := set.FormatForPaths([]string{"internal/foo.go"})
	if !strings.Contains(goFormatted, "Always write tests.") || !strings.Contains(goFormatted, "Prefer table-driven tests.") {
		t.Errorf("go prompt missing expected guidelines:\n%s", goFormatted)
	}
	if strings.Contains(goFormatted, "Validate all inputs.") {
		t.Errorf("go prompt should not include TS API instruction:\n%s", goFormatted)
	}

	// TS API file gets AGENTS.md, CLAUDE.md, and api.instructions.md (not go.mdc).
	tsFormatted := set.FormatForPaths([]string{"src/api/users.ts"})
	if !strings.Contains(tsFormatted, "Validate all inputs.") {
		t.Errorf("ts prompt missing api.instructions.md:\n%s", tsFormatted)
	}
	if strings.Contains(tsFormatted, "Prefer table-driven tests.") {
		t.Errorf("ts prompt should not include go.mdc:\n%s", tsFormatted)
	}

	// Empty paths returns repo-wide guidelines only.
	wide := set.ForPaths(nil)
	if len(wide) != 2 {
		t.Errorf("repo-wide count = %d, want 2", len(wide))
	}
}

func TestDiscoverDisabledCustomPatternsTruncationAndSymlinkEscape(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, repo, "docs/STYLE.md", strings.Repeat("a", 200))
	writeFile(t, repo, ".cursor/rules/plain.mdc", "No frontmatter here.")
	writeFile(t, repo, ".cursor/rules/badfm.mdc", "---\n: [invalid\n---\nFallback body.")
	writeFile(t, repo, ".cursor/rules/always.mdc", "---\nalwaysApply: true\nglobs: \"*.py\"\n---\nAlways on.")

	// Disabled yields empty set.
	if set, err := Discover(repo, Options{Enabled: false, AutoDetect: true}); err != nil || len(set.Documents) != 0 {
		t.Fatalf("disabled Discover = (%v, %v)", set, err)
	}
	// Empty patterns yields empty set.
	if set, err := Discover(repo, Options{Enabled: true, AutoDetect: false}); err != nil || len(set.Documents) != 0 {
		t.Fatalf("empty patterns Discover = (%v, %v)", set, err)
	}

	// Symlink escaping repo is silently skipped.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outsideFile, filepath.Join(repo, "AGENTS.md"))

	set, err := Discover(repo, Options{
		Enabled:       true,
		AutoDetect:    true,
		FilePatterns:  []string{"docs/STYLE.md"},
		MaxFileBytes:  40,
		MaxTotalBytes: 120,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	formatted := set.FormatForPaths([]string{"any.go"})
	if strings.Contains(formatted, "secret") {
		t.Fatal("symlink outside repo leaked into guidelines")
	}
	if !strings.Contains(formatted, "...[truncated]") {
		t.Errorf("expected truncation marker in:\n%s", formatted)
	}
}

func TestDiscoverFromGitRef(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	writeFile(t, repo, "AGENTS.md", "Committed rule v1")
	run("add", "AGENTS.md")
	run("commit", "-m", "init")

	// Overwrite working tree — reading at HEAD must still return v1.
	writeFile(t, repo, "AGENTS.md", "Uncommitted rule v2")

	set, err := Discover(repo, Options{
		Enabled:    true,
		AutoDetect: true,
		Ref:        "HEAD",
		Runner:     gitcmd.New(2),
	})
	if err != nil {
		t.Fatalf("Discover at HEAD: %v", err)
	}
	got := set.FormatForPaths([]string{"main.go"})
	if !strings.Contains(got, "Committed rule v1") || strings.Contains(got, "v2") {
		t.Fatalf("expected committed v1 at HEAD, got:\n%s", got)
	}

	// Also exercise nil Runner fallback at HEAD.
	setNoRunner, err := Discover(repo, Options{Enabled: true, AutoDetect: true, Ref: "HEAD"})
	if err != nil || len(setNoRunner.Documents) != 1 {
		t.Fatalf("Discover at HEAD without runner: %v, docs=%d", err, len(setNoRunner.Documents))
	}

	// Nil Set formatting is empty.
	var nilSet *Set
	if nilSet.FormatForPaths([]string{"a.go"}) != "" {
		t.Error("expected empty string for nil Set")
	}
}
