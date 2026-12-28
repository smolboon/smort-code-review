// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/smolboon/smort-code-review/internal/analyzers"
	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

type scriptLLM struct {
	mu    sync.Mutex
	calls int
}

func (s *scriptLLM) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()

	// Detect chat vs review tool-use requests by presence of tool definitions.
	if len(req.Tools) == 0 {
		reply := "Safe because caller holds mu.\n\n```smort-learning\n{\"scope\":\"repo\",\"path_glob\":\"app.go\",\"rule\":\"Callers always hold mu before calling Add.\"}\n```"
		return &llm.ChatResponse{Choices: []llm.Choice{{Message: llm.ResponseMessage{Role: "assistant", Content: &reply}}}}, nil
	}
	// Approve all comments if invoked by review filter.
	for _, td := range req.Tools {
		if td.Function.Name == "approve_all_comments" {
			return &llm.ChatResponse{
				Choices: []llm.Choice{{Message: llm.ResponseMessage{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:       "call-approve",
						Type:     "function",
						Function: llm.FunctionCall{Name: "approve_all_comments", Arguments: `{}`},
					}},
				}}},
			}, nil
		}
	}
	// Round 1: submit one code_comment, Round 2+: call task_done.
	if n == 1 {
		args := `{"comments":[{"path":"app.go","severity":"high","category":"bug","content":"Division by zero when b is 0.","existing_code":"\treturn a / b","suggestion_code":"\tif b == 0 {\n\t\treturn 0\n\t}\n\treturn a / b"}]}`
		return &llm.ChatResponse{
			Choices: []llm.Choice{{Message: llm.ResponseMessage{
				Role: "assistant",
				ToolCalls: []llm.ToolCall{{
					ID:       "call-comment",
					Type:     "function",
					Function: llm.FunctionCall{Name: "code_comment", Arguments: args},
				}},
			}}},
		}, nil
	}
	return &llm.ChatResponse{
		Choices: []llm.Choice{{Message: llm.ResponseMessage{
			Role: "assistant",
			ToolCalls: []llm.ToolCall{{
				ID:       "call-done",
				Type:     "function",
				Function: llm.FunctionCall{Name: "task_done", Arguments: `{}`},
			}},
		}}},
	}, nil
}

func initTwoCommitRepo(t *testing.T) (repoDir, baseSHA, headSHA string) {
	t.Helper()
	repoDir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package app\n\nfunc Div(a, b int) int {\n\treturn a\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.go")
	run("commit", "-m", "base")
	baseSHA = run("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package app\n\nfunc Div(a, b int) int {\n\treturn a / b\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".smort.yaml"), []byte("reviews:\n  profile: chill\n  effort: low\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.go", ".smort.yaml")
	run("commit", "-m", "head")
	headSHA = run("rev-parse", "HEAD")
	return repoDir, baseSHA, headSHA
}

func TestPrepareRepoAndEndToEndReviewChatAndFinishingTouches(t *testing.T) {
	t.Setenv("SMORT_HOME", t.TempDir())
	srcRepo, baseSHA, headSHA := initTwoCommitRepo(t)

	// Verify PrepareRepo clones from local git repo and checks out headSHA cleanly.
	checkedOut, cleanup, err := PrepareRepo(context.Background(), CheckoutOptions{
		CloneURL: srcRepo,
		BaseSHA:  baseSHA,
		HeadSHA:  headSHA,
		PRNumber: 11,
	})
	if err != nil {
		t.Fatalf("PrepareRepo: %v", err)
	}
	defer cleanup()

	changes, err := CollectGitFileChanges(context.Background(), checkedOut, baseSHA, headSHA)
	if err != nil || len(changes) != 2 {
		t.Fatalf("CollectGitFileChanges = (%+v, %v), want 2 files", changes, err)
	}

	var (
		mu              sync.Mutex
		postedReviews   int
		inlineReplies   int
		issueComments   int
		eyesReactions   int
		completedCheck  bool
		resolvedThreads int
	)

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/11/files"):
			_ = json.NewEncoder(w).Encode([]githubpub.PullRequestFile{
				{Filename: "app.go", Status: "modified", Additions: 1, Deletions: 1, Patch: "@@ -4 +4 @@\n-return a\n+return a / b"},
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/11/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.ReviewComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/pulls/11/reviews"):
			postedReviews++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/pulls/11/comments/50/replies"):
			inlineReplies++
			_ = json.NewEncoder(w).Encode(githubpub.ReviewComment{ID: 51})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/reactions"):
			eyesReactions++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/issues/11/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.IssueComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/11/comments"):
			issueComments++
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: int64(issueComments), HTMLURL: "https://github.com/smolboon/demo/pull/11#c"})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/check-runs"):
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: 88})
		case r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/check-runs/77"):
			completedCheck = true
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: 77})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var body struct{ Query string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if strings.Contains(body.Query, "reviewThreads") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
						"reviewThreads": map[string]any{"nodes": []map[string]any{{
							"id": "TH_1", "isResolved": false, "isOutdated": false,
							"comments": map[string]any{"nodes": []map[string]any{{"body": prrender.CommentMarkerPrefix + "id -->"}}},
						}}},
					}}},
				})
				return
			}
			resolvedThreads++
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer ghSrv.Close()

	ghClient := githubpub.NewClient("tok")
	ghClient.BaseURL = ghSrv.URL
	ghClient.GraphQLURL = ghSrv.URL + "/graphql"
	learnStore, err := knowledge.Open(filepath.Join(t.TempDir(), "learnings.json"))
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{
		GitHubClient:   ghClient,
		LLMClient:      &scriptLLM{},
		Model:          "gpt-5.4",
		Learnings:      learnStore,
		AnalyzerRunner: &analyzers.Runner{LookPath: func(string) (string, error) { return "", os.ErrNotExist }},
		RepoDir:        checkedOut,
	}

	// 1. Full PR Review executes agent.New on baseSHA..headSHA and publishes findings + walkthrough + Check Run.
	if err := Execute(context.Background(), controlplane.Job{
		ID:         "job-rev",
		Kind:       controlplane.JobReview,
		Owner:      "smolboon",
		Repo:       "demo",
		PRNumber:   11,
		BaseRef:    "main",
		BaseSHA:    baseSHA,
		HeadSHA:    headSHA,
		PRTitle:    "fix: divide values safely",
		PRBody:     "Updates Div implementation. Fixes #11.",
		CheckRunID: 77,
	}, deps); err != nil {
		t.Fatalf("Execute review: %v", err)
	}
	if postedReviews != 1 || !completedCheck {
		t.Fatalf("review publishing = (reviews=%d, completedCheck=%v), want (1, true)", postedReviews, completedCheck)
	}

	// 2. Threaded @smort chat replies directly inside inline thread + reacts with eyes + persists extracted learning.
	if err := Execute(context.Background(), controlplane.Job{
		ID:          "job-chat",
		Kind:        controlplane.JobChat,
		Owner:       "smolboon",
		Repo:        "demo",
		PRNumber:    11,
		CommentID:   50,
		CommentPath: "app.go",
		DiffHunk:    "+return a / b",
		Prompt:      "Callers always hold mu.",
	}, deps); err != nil {
		t.Fatalf("Execute chat: %v", err)
	}
	if inlineReplies != 1 || eyesReactions != 1 {
		t.Fatalf("chat reply = (inlineReplies=%d, eyes=%d), want (1, 1)", inlineReplies, eyesReactions)
	}
	if len(learnStore.List(knowledge.ListFilter{})) != 1 {
		t.Fatalf("expected extracted learning persisted, got %d", len(learnStore.List(knowledge.ListFilter{})))
	}

	// 3. Finishing touches + remember + resolve all run cleanly.
	for _, j := range []controlplane.Job{
		{ID: "j-doc", Kind: controlplane.JobGenerateDocstrings, Owner: "smolboon", Repo: "demo", PRNumber: 11, PRTitle: "fix: div"},
		{ID: "j-tst", Kind: controlplane.JobGenerateUnitTests, Owner: "smolboon", Repo: "demo", PRNumber: 11, PRTitle: "fix: div"},
		{ID: "j-rem", Kind: controlplane.JobRemember, Owner: "smolboon", Repo: "demo", PRNumber: 11, Prompt: "Avoid naked panics"},
		{ID: "j-res", Kind: controlplane.JobResolve, Owner: "smolboon", Repo: "demo", PRNumber: 11},
	} {
		if err := Execute(context.Background(), j, deps); err != nil {
			t.Fatalf("Execute(%s): %v", j.Kind, err)
		}
	}
	if resolvedThreads != 1 {
		t.Errorf("resolvedThreads = %d, want 1", resolvedThreads)
	}
	if len(learnStore.List(knowledge.ListFilter{})) != 2 {
		t.Errorf("learnings count = %d, want 2", len(learnStore.List(knowledge.ListFilter{})))
	}
}

func TestWorkerEdgeCasesAndEphemeralClone(t *testing.T) {
	ctx := context.Background()
	if _, _, err := PrepareRepo(ctx, CheckoutOptions{HeadSHA: "abc"}); err == nil {
		t.Fatal("expected error for missing CloneURL")
	}
	if _, _, err := PrepareRepo(ctx, CheckoutOptions{CloneURL: "/nonexistent"}); err == nil {
		t.Fatal("expected error for missing HeadSHA")
	}
	if _, _, err := PrepareRepo(ctx, CheckoutOptions{CloneURL: "/definitely-not-a-repo", HeadSHA: "deadbeef", Token: "secret-tok"}); err == nil {
		t.Fatal("expected error for invalid remote")
	} else if strings.Contains(err.Error(), "secret-tok") {
		t.Fatalf("token leaked into error message: %v", err)
	}

	if changes, err := CollectGitFileChanges(ctx, "", "", ""); err != nil || len(changes) != 0 {
		t.Fatalf("empty CollectGitFileChanges = (%v, %v)", changes, err)
	}

	if err := Execute(ctx, controlplane.Job{Kind: controlplane.JobReview}, Deps{}); err == nil {
		t.Fatal("expected error for nil GitHubClient")
	}

	var (
		mu             sync.Mutex
		issueComments  int
		issueReactions int
		failedCheck    bool
	)
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/22/files"):
			_ = json.NewEncoder(w).Encode([]githubpub.PullRequestFile{})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/issues/22/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.IssueComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/22/comments"):
			issueComments++
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: int64(issueComments)})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/comments/99/reactions"):
			issueReactions++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
		case r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/check-runs/88"):
			var req githubpub.CheckRunRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Conclusion == "failure" {
				failedCheck = true
			}
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: 88})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer ghSrv.Close()

	ghClient := githubpub.NewClient("tok")
	ghClient.BaseURL = ghSrv.URL
	deps := Deps{
		GitHubClient: ghClient,
		LLMClient:    &scriptLLM{},
		Model:        "gpt-5.4",
	}

	if err := Execute(ctx, controlplane.Job{Kind: "unknown"}, deps); err == nil {
		t.Fatal("expected error for unsupported job kind")
	}
	// Empty remember prompt posts usage comment.
	if err := Execute(ctx, controlplane.Job{Kind: controlplane.JobRemember, Owner: "o", Repo: "r", PRNumber: 22}, deps); err != nil {
		t.Fatalf("empty remember: %v", err)
	}
	// Top-level PR comment chat triggers issue reaction + issue comment reply.
	if err := Execute(ctx, controlplane.Job{Kind: controlplane.JobChat, Owner: "o", Repo: "r", PRNumber: 22, CommentID: 99, Prompt: "explain"}, deps); err != nil {
		t.Fatalf("top-level chat: %v", err)
	}
	// Finishing touches with empty files posts notice, and with DiffHunk fallback runs LLM.
	if err := Execute(ctx, controlplane.Job{Kind: controlplane.JobGenerateDocstrings, Owner: "o", Repo: "r", PRNumber: 22}, deps); err != nil {
		t.Fatalf("empty finishing touch: %v", err)
	}
	if err := Execute(ctx, controlplane.Job{Kind: controlplane.JobGenerateUnitTests, Owner: "o", Repo: "r", PRNumber: 22, DiffHunk: "+func Foo() {}"}, deps); err != nil {
		t.Fatalf("diff hunk finishing touch: %v", err)
	}
	// Ephemeral checkout via CloneURL failure triggers failCheckRun.
	badCloneDeps := deps
	badCloneDeps.CloneURL = "/does-not-exist-repo"
	if err := Execute(ctx, controlplane.Job{
		ID: "job-bad-clone", Kind: controlplane.JobSummary, Owner: "o", Repo: "r", PRNumber: 22, HeadSHA: "abc", CheckRunID: 88,
	}, badCloneDeps); err == nil {
		t.Fatal("expected clone error")
	}
	if !failedCheck || issueReactions != 1 || issueComments < 4 {
		t.Fatalf("edge checks failed: failedCheck=%v issueReactions=%d issueComments=%d", failedCheck, issueReactions, issueComments)
	}
}
