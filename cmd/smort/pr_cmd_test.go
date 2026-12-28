// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

func TestPRWalkthroughAndPublishCommands(t *testing.T) {
	dir := t.TempDir()
	resultPath := filepath.Join(dir, "review.json")
	rawJSON := `{
  "comments": [
    {"path": "cmd/app/main.go", "start_line": 12, "end_line": 14, "severity": "high", "category": "bug", "content": "Unchecked nil pointer.", "suggestion_code": "if x != nil { x.Run() }"},
    {"path": "internal/util/fmt.go", "start_line": 5, "end_line": 5, "severity": "low", "category": "style", "content": "Rename variable."}
  ],
  "analysis": "Adds nil guard and updates formatter.",
  "manifest": {
    "input": {"resolved_head": "abcdef1234567890abcdef1234567890abcdef12"},
    "coverage": {
      "selected": [
        {"path": "cmd/app/main.go"},
        {"path": "internal/util/fmt.go"}
      ]
    }
  }
}`
	if err := os.WriteFile(resultPath, []byte(rawJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Render walkthrough to file.
	outFile := filepath.Join(dir, "walkthrough.md")
	if err := runPRWalkthrough(prPublishOptions{
		repoDir:    dir,
		resultPath: resultPath,
		title:      "feat: guard nil pointer in app main",
		body:       "Adds nil check before calling Run(). Fixes #99.",
		outputPath: outFile,
	}); err != nil {
		t.Fatalf("runPRWalkthrough: %v", err)
	}
	mdBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdBytes)
	for _, want := range []string{
		prrender.SummaryMarker,
		"Adds nil guard and updates formatter.",
		"```mermaid",
		"🧹 Nitpick comments (1)",
		"Pre-Merge Checks",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("walkthrough missing %q:\n%s", want, md)
		}
	}

	// Publish against mock GitHub server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/42/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.ReviewComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/pulls/42/reviews"):
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/issues/42/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.IssueComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/42/comments"):
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: 2, HTMLURL: "https://github.com/smolboon/repo/pull/42#issuecomment-2"})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/check-runs"):
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: 3, HTMLURL: "https://github.com/smolboon/repo/runs/3"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := runPRPublish(context.Background(), prPublishOptions{
		repoDir:         dir,
		repoSlug:        "smolboon/repo",
		prNumber:        42,
		resultPath:      resultPath,
		title:           "feat: guard nil pointer in app main",
		body:            "Adds nil check before calling Run(). Fixes #99.",
		token:           "test-token",
		apiBaseURL:      srv.URL,
		graphqlURL:      srv.URL + "/graphql",
		publishCheckRun: true,
	}); err != nil {
		t.Fatalf("runPRPublish: %v", err)
	}

	// Input validation errors.
	if err := runPRPublish(context.Background(), prPublishOptions{repoSlug: "invalid"}); err == nil {
		t.Error("expected invalid repo-slug error")
	}
	if err := runPRPublish(context.Background(), prPublishOptions{repoSlug: "a/b", prNumber: 0}); err == nil {
		t.Error("expected invalid pr number error")
	}
	t.Setenv("GITHUB_TOKEN", "")
	if err := runPRPublish(context.Background(), prPublishOptions{repoSlug: "a/b", prNumber: 1}); err == nil {
		t.Error("expected missing token error")
	}
	if _, err := loadReviewResultJSON(""); err == nil {
		t.Error("expected missing --result error")
	}
}
