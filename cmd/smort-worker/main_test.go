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

	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

type fakeLLM struct{ reply string }

func (f fakeLLM) CompletionsWithCtx(_ context.Context, _ llm.ChatRequest) (*llm.ChatResponse, error) {
	reply := f.reply
	return &llm.ChatResponse{Choices: []llm.Choice{{Message: llm.ResponseMessage{Role: "assistant", Content: &reply}}}}, nil
}

func TestLoadJobSources(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.json")
	raw := `{"id":"j1","kind":"chat","owner":"smolboon","repo":"demo","pr_number":3,"prompt":"hello"}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	j1, err := loadJob(path, "", nil)
	if err != nil || j1.ID != "j1" {
		t.Fatalf("loadJob file = (%+v, %v)", j1, err)
	}
	j2, err := loadJob("", raw, nil)
	if err != nil || j2.PRNumber != 3 {
		t.Fatalf("loadJob env = (%+v, %v)", j2, err)
	}
	if _, err := loadJob("", `{"id":"bad"}`, nil); err == nil {
		t.Error("expected missing owner/repo/pr error")
	}
}

func TestExecuteWorkerJobs(t *testing.T) {
	var comments []string
	var resolved []string
	var updatedCheck bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/3/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.ReviewComment{})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/issues/3/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.IssueComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/3/comments"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			comments = append(comments, body["body"])
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: int64(len(comments)), HTMLURL: "https://github.com/o/r/pull/3#c"})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/check-runs"):
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: 7})
		case r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/check-runs/99"):
			updatedCheck = true
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: 99})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var body struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if strings.Contains(body.Query, "reviewThreads") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"repository": map[string]any{
							"pullRequest": map[string]any{
								"reviewThreads": map[string]any{
									"nodes": []map[string]any{
										{
											"id": "TH_1", "isResolved": false, "isOutdated": false,
											"comments": map[string]any{"nodes": []map[string]any{{"body": prrender.CommentMarkerPrefix + "x -->"}}},
										},
									},
								},
							},
						},
					},
				})
				return
			}
			resolved = append(resolved, body.Variables["threadId"].(string))
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	gh := githubpub.NewClient("tok")
	gh.BaseURL = srv.URL
	gh.GraphQLURL = srv.URL + "/graphql"
	deps := workerDeps{GitHubClient: gh, LLMClient: fakeLLM{reply: "Here is the answer."}, Model: "gpt-5.4"}

	base := controlplane.Job{ID: "j", Owner: "smolboon", Repo: "demo", PRNumber: 3, HeadSHA: "abc123", PRTitle: "feat: test worker", CheckRunID: 99}

	for _, j := range []controlplane.Job{
		func() controlplane.Job { c := base; c.Kind = controlplane.JobResolve; return c }(),
		func() controlplane.Job {
			c := base
			c.Kind = controlplane.JobRemember
			c.Prompt = "Prefer t.TempDir()"
			return c
		}(),
		func() controlplane.Job { c := base; c.Kind = controlplane.JobChat; c.Prompt = "Why?"; return c }(),
		func() controlplane.Job {
			c := base
			c.Kind = controlplane.JobGenerateDocstrings
			c.DiffHunk = "+func F(){}"
			return c
		}(),
		func() controlplane.Job {
			c := base
			c.Kind = controlplane.JobGenerateUnitTests
			c.DiffHunk = "+func F(){}"
			return c
		}(),
		func() controlplane.Job { c := base; c.Kind = controlplane.JobReview; return c }(),
	} {
		if err := executeJob(context.Background(), j, deps); err != nil {
			t.Fatalf("executeJob(%s): %v", j.Kind, err)
		}
	}

	if len(resolved) != 1 || resolved[0] != "TH_1" {
		t.Errorf("resolved = %v, want [TH_1]", resolved)
	}
	if !updatedCheck {
		t.Error("expected CheckRun 99 updated to completed")
	}
	if len(comments) < 5 {
		t.Errorf("expected >= 5 posted comments, got %d", len(comments))
	}
	if err := executeJob(context.Background(), controlplane.Job{Kind: "bogus"}, deps); err == nil {
		t.Error("expected unsupported job kind error")
	}
}
