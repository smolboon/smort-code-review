// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package knowledge

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreCRUDPersistenceAndHybridRetrieval(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "learnings.json")
	st, err := Open(storePath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	l1, err := st.Add(Learning{
		Scope:    ScopeRepo,
		Repo:     "smolboon/smort-code-review",
		PathGlob: "internal/llm/**/*.go",
		Rule:     "Run go generate ./internal/llm after changing provider presets.",
		Source:   "remember_cmd",
	})
	if err != nil {
		t.Fatalf("Add l1: %v", err)
	}
	// Duplicate insert updates in place rather than duplicating.
	l1Dup, err := st.Add(Learning{
		Scope:    ScopeRepo,
		Repo:     "smolboon/smort-code-review",
		PathGlob: "internal/llm/**/*.go",
		Rule:     "Run go generate ./internal/llm after changing provider presets.",
		Source:   "pr_reply",
	})
	if err != nil || l1Dup.ID != l1.ID {
		t.Fatalf("duplicate Add = (%+v, %v), want same ID %s", l1Dup, err, l1.ID)
	}

	_, err = st.Add(Learning{
		Scope: ScopeOrg,
		Rule:  "Always validate HTTP inputs before database calls.",
	})
	if err != nil {
		t.Fatalf("Add org learning: %v", err)
	}
	_, err = st.Add(Learning{
		Scope: ScopeRepo,
		Repo:  "smolboon/other-repo",
		Rule:  "Other repo rule should not leak.",
	})
	if err != nil {
		t.Fatalf("Add other repo: %v", err)
	}

	// Reload from disk to verify atomic persistence.
	reloaded, err := Open(storePath)
	if err != nil {
		t.Fatalf("Reload Open: %v", err)
	}
	if len(reloaded.List(ListFilter{})) != 3 {
		t.Fatalf("reloaded count = %d, want 3", len(reloaded.List(ListFilter{})))
	}
	if len(reloaded.List(ListFilter{Query: "provider"})) != 1 {
		t.Fatal("expected query filter to match 1 learning")
	}

	// Retrieve for internal/llm/providers.go should rank path-matched repo rule first and exclude other-repo.
	got := reloaded.Retrieve(RetrieveQuery{
		Repo:         "smolboon/smort-code-review",
		ChangedPaths: []string{"internal/llm/providers.go"},
		ContextText:  "updating provider presets",
	})
	if len(got) != 2 {
		t.Fatalf("Retrieve len = %d, want 2: %+v", len(got), got)
	}
	if got[0].Learning.ID != l1.ID {
		t.Errorf("expected path-matched repo rule ranked first, got %+v", got[0].Learning)
	}

	prompt := FormatPromptContext(got)
	if !strings.Contains(prompt, "<team_learnings>") || !strings.Contains(prompt, l1.ID) || strings.Contains(prompt, "Other repo") {
		t.Errorf("unexpected prompt:\n%s", prompt)
	}

	// Delete removes entry and persists.
	deleted, err := reloaded.Delete(l1.ID)
	if err != nil || !deleted {
		t.Fatalf("Delete = (%v, %v), want (true, nil)", deleted, err)
	}
	if deletedAgain, _ := reloaded.Delete(l1.ID); deletedAgain {
		t.Error("second Delete should return false")
	}

	// Validation errors.
	if _, err := reloaded.Add(Learning{Rule: "   "}); err == nil {
		t.Error("expected empty rule error")
	}
	if _, err := reloaded.Add(Learning{Rule: "ok", PathGlob: "[bad"}); err == nil {
		t.Error("expected invalid glob error")
	}
}
