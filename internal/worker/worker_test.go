// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/smolboon/smort-code-review/internal/analyzers"
	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

type scriptLLM struct {
	mu           sync.Mutex
	calls        int
	reviewInputs []string
}

func (s *scriptLLM) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	s.mu.Lock()
	s.calls++
	n := s.calls
	for _, m := range req.Messages {
		if m.Content != nil {
			s.reviewInputs = append(s.reviewInputs, fmt.Sprint(m.Content))
		}
	}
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
		postedBodies    []string
		eyesReactions   int
		completedCheck  bool
		resolvedThreads int
	)

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/smolboon/demo/issues/11":
			_ = json.NewEncoder(w).Encode(githubpub.Issue{
				Number:  11,
				Title:   "Prevent divide by zero in Div",
				Body:    "Acceptance criteria: Div must check b == 0 before dividing.",
				State:   "open",
				HTMLURL: "https://github.com/smolboon/demo/issues/11",
			})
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
			var payload map[string]string
			_ = json.NewDecoder(r.Body).Decode(&payload)
			postedBodies = append(postedBodies, payload["body"])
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
	mockLLM := &scriptLLM{}
	deps := Deps{
		GitHubClient:   ghClient,
		LLMClient:      mockLLM,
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
	mockLLM.mu.Lock()
	joinedInputs := strings.Join(mockLLM.reviewInputs, "\n")
	mockLLM.mu.Unlock()
	if !strings.Contains(joinedInputs, "## Linked Issues & Acceptance Criteria") || !strings.Contains(joinedInputs, "Div must check b == 0") {
		t.Errorf("review agent background missing linked issue context:\n%s", joinedInputs)
	}
	mu.Lock()
	walkthroughBody := ""
	if len(postedBodies) > 0 {
		walkthroughBody = postedBodies[0]
	}
	mu.Unlock()
	if !strings.Contains(walkthroughBody, "### Linked Issues") || !strings.Contains(walkthroughBody, "Prevent divide by zero in Div") || !strings.Contains(walkthroughBody, "Issue Context") {
		t.Errorf("walkthrough missing linked issue section/check:\n%s", walkthroughBody)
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

type describeStubLLM struct {
	mu      sync.Mutex
	reply   string
	err     error
	lastReq llm.ChatRequest
}

func (d *describeStubLLM) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	d.mu.Lock()
	d.lastReq = req
	reply := d.reply
	err := d.err
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &llm.ChatResponse{
		Choices: []llm.Choice{{Message: llm.ResponseMessage{Role: "assistant", Content: &reply}}},
	}, nil
}

func TestExtractAndFetchLinkedIssues(t *testing.T) {
	prBody := strings.Join([]string{
		"Summary of changes.",
		"Fixes #12, #34 and org/other-repo#56.",
		"Also closes: #12 and CLOSES ORG/OTHER-REPO#56 (duplicate!).",
		"Resolved https://github.com/acme/tools/issues/78.",
		"Prefix #999 should be ignored; fixes #0 too.",
		"<!-- Fixes #777 inside HTML comment -->",
		"```markdown",
		"Fixes #888 inside backtick fence",
		"```",
		"~~~",
		"Resolves #999 inside tilde fence",
		"~~~",
		"Fixed #101.",
	}, "\n")

	refs := ExtractLinkedIssues(prBody, "smolboon", "demo")
	want := []LinkedIssueRef{
		{Owner: "smolboon", Repo: "demo", Number: 12},
		{Owner: "smolboon", Repo: "demo", Number: 34},
		{Owner: "org", Repo: "other-repo", Number: 56},
		{Owner: "acme", Repo: "tools", Number: 78},
		{Owner: "smolboon", Repo: "demo", Number: 101},
	}
	if len(refs) != len(want) {
		t.Fatalf("ExtractLinkedIssues = %+v, want %+v", refs, want)
	}
	for i := range want {
		if refs[i] != want[i] {
			t.Errorf("ref[%d] = %+v, want %+v", i, refs[i], want[i])
		}
	}

	if got := ExtractLinkedIssues("No closing keywords, just mentions #12", "o", "r"); len(got) != 0 {
		t.Errorf("expected no refs without closing keyword, got %+v", got)
	}

	longBody := strings.Repeat("a", 1499) + "\u2603" + strings.Repeat("b", 120)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/smolboon/demo/issues/12":
			_ = json.NewEncoder(w).Encode(githubpub.Issue{
				Number:  12,
				Title:   "First issue",
				Body:    longBody,
				State:   "open",
				HTMLURL: "https://github.com/smolboon/demo/issues/12",
			})
		case "/repos/smolboon/demo/issues/34":
			// Simulate transient 404 on #34; FetchLinkedIssues should skip and keep going.
			w.WriteHeader(http.StatusNotFound)
		case "/repos/org/other-repo/issues/56":
			_ = json.NewEncoder(w).Encode(githubpub.Issue{
				Number:  56,
				Title:   "Cross-repo issue",
				Body:    "Short body",
				State:   "open",
				HTMLURL: "https://github.com/org/other-repo/issues/56",
			})
		case "/repos/acme/tools/issues/78":
			_ = json.NewEncoder(w).Encode(githubpub.Issue{
				Number: 78,
				Title:  "Third fetched issue",
				State:  "open",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := githubpub.NewClient("tok")
	client.BaseURL = srv.URL

	// Nil client or empty body returns nil safely.
	if got := FetchLinkedIssues(context.Background(), nil, prBody, "smolboon", "demo", 3); got != nil {
		t.Errorf("expected nil for nil client, got %+v", got)
	}
	if got := FetchLinkedIssues(context.Background(), client, "   ", "smolboon", "demo", 3); got != nil {
		t.Errorf("expected nil for empty prBody, got %+v", got)
	}

	// Cap at 2 fetched issues (skipping 404 on #34, fetching #12 and #56, stopping before #78).
	fetched := FetchLinkedIssues(context.Background(), client, prBody, "smolboon", "demo", 2)
	if len(fetched) != 2 {
		t.Fatalf("FetchLinkedIssues(max=2) len = %d, want 2 (%+v)", len(fetched), fetched)
	}
	if fetched[0].Number != 12 || !strings.HasSuffix(fetched[0].Body, "...[truncated]") || !utf8.ValidString(fetched[0].Body) {
		t.Errorf("expected valid UTF-8 truncated body for #12, got len=%d tail=%q", len(fetched[0].Body), fetched[0].Body[max(0, len(fetched[0].Body)-20):])
	}
	if fetched[1].Owner != "org" || fetched[1].Repo != "other-repo" || fetched[1].Number != 56 {
		t.Errorf("unexpected second issue: %+v", fetched[1])
	}

	// maxIssues <= 0 defaults to DefaultMaxLinkedIssues (3).
	fetchedDefault := FetchLinkedIssues(context.Background(), client, prBody, "smolboon", "demo", 0)
	if len(fetchedDefault) != 3 {
		t.Fatalf("FetchLinkedIssues(max=0) len = %d, want 3", len(fetchedDefault))
	}

	bg := FormatLinkedIssuesBackground(fetched)
	for _, wantStr := range []string{
		"## Linked Issues & Acceptance Criteria",
		"### smolboon/demo#12: First issue (open)",
		"URL: https://github.com/smolboon/demo/issues/12",
		"### org/other-repo#56: Cross-repo issue (open)",
		"Short body",
	} {
		if !strings.Contains(bg, wantStr) {
			t.Errorf("FormatLinkedIssuesBackground missing %q:\n%s", wantStr, bg)
		}
	}
	if FormatLinkedIssuesBackground(nil) != "" {
		t.Error("expected empty background for nil issues")
	}
	if truncateRunes("hello", 0) != "" {
		t.Error("expected empty string when maxChars <= 0")
	}
}

func TestExecuteJobDescribeLLMAndDeterministicFallback(t *testing.T) {
	repoDir, baseSHA, headSHA := initTwoCommitRepo(t)

	var (
		mu             sync.Mutex
		postedComments []string
		reactions      int
	)
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/smolboon/demo/issues/42":
			_ = json.NewEncoder(w).Encode(githubpub.Issue{
				Number:  42,
				Title:   "Guard zero divisor",
				Body:    "Return 0 instead of panicking when b == 0.",
				State:   "open",
				HTMLURL: "https://github.com/smolboon/demo/issues/42",
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/5/files"):
			_ = json.NewEncoder(w).Encode([]githubpub.PullRequestFile{
				{Filename: "internal/math/div.go", Status: "modified", Additions: 10, Deletions: 2, Patch: "@@ -1 +1 @@\n+if b == 0 { return 0 }"},
				{Filename: "internal/math/div_test.go", Status: "added", Additions: 35},
				{Filename: "old.go", PreviousFilename: "legacy.go", Status: "renamed", Additions: 1, Deletions: 1},
				{Filename: "unused.go", Status: "deleted", Deletions: 12},
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/6/files"):
			_ = json.NewEncoder(w).Encode([]githubpub.PullRequestFile{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/reactions"):
			reactions++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/comments"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			postedComments = append(postedComments, body["body"])
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: int64(len(postedComments))})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghSrv.Close()

	ghClient := githubpub.NewClient("tok")
	ghClient.BaseURL = ghSrv.URL
	ctx := context.Background()

	// 1. LLM path with local git repo + linked issue + review comment reaction.
	stub := &describeStubLLM{
		reply: "### Suggested Title\n\n`fix(math): guard division by zero`\n\n### Summary\n\n- Guards division by zero in `Div`.",
	}
	err := Execute(ctx, controlplane.Job{
		ID:          "j-desc-llm",
		Kind:        controlplane.JobDescribe,
		Owner:       "smolboon",
		Repo:        "demo",
		PRNumber:    5,
		BaseRef:     "main",
		HeadRef:     "fix/div",
		BaseSHA:     baseSHA,
		HeadSHA:     headSHA,
		PRTitle:     "wip",
		PRBody:      "Fixes #42",
		Prompt:      "highlight safety guarantees",
		CommentID:   101,
		CommentPath: "app.go",
	}, Deps{
		GitHubClient: ghClient,
		LLMClient:    stub,
		Model:        "gpt-5.4",
		RepoDir:      repoDir,
	})
	if err != nil {
		t.Fatalf("Execute(JobDescribe LLM): %v", err)
	}
	stub.mu.Lock()
	var promptJoined strings.Builder
	for _, m := range stub.lastReq.Messages {
		if m.Content != nil {
			promptJoined.WriteString(fmt.Sprint(m.Content))
			promptJoined.WriteByte('\n')
		}
	}
	stub.mu.Unlock()
	for _, want := range []string{"app.go", "Guard zero divisor", "highlight safety guarantees", "Diff Excerpt"} {
		if !strings.Contains(promptJoined.String(), want) {
			t.Errorf("LLM describe prompt missing %q:\n%s", want, promptJoined.String())
		}
	}

	// 2. Nil LLM path falls back cleanly using ListPullRequestFiles + linked issues.
	err = Execute(ctx, controlplane.Job{
		ID:        "j-desc-nil",
		Kind:      controlplane.JobDescribe,
		Owner:     "smolboon",
		Repo:      "demo",
		PRNumber:  5,
		PRTitle:   "wip",
		PRBody:    "Closes #42",
		CommentID: 102,
	}, Deps{
		GitHubClient: ghClient,
	})
	if err != nil {
		t.Fatalf("Execute(JobDescribe nil LLM): %v", err)
	}

	// 3. Failing LLM path degrades gracefully to deterministic fallback without erroring.
	err = Execute(ctx, controlplane.Job{
		ID:       "j-desc-err",
		Kind:     controlplane.JobDescribe,
		Owner:    "smolboon",
		Repo:     "demo",
		PRNumber: 5,
		PRTitle:  "feat: add resilient divide helper",
		PRBody:   "No issue ref here",
	}, Deps{
		GitHubClient: ghClient,
		LLMClient:    &describeStubLLM{err: errors.New("provider timeout")},
		Model:        "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("Execute(JobDescribe LLM error fallback): %v", err)
	}

	// 4. Empty PR files + empty title fallback.
	err = Execute(ctx, controlplane.Job{
		ID:       "j-desc-empty",
		Kind:     controlplane.JobDescribe,
		Owner:    "smolboon",
		Repo:     "demo",
		PRNumber: 6,
	}, Deps{GitHubClient: ghClient})
	if err != nil {
		t.Fatalf("Execute(JobDescribe empty): %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if reactions != 2 {
		t.Errorf("reactions = %d, want 2", reactions)
	}
	if len(postedComments) != 4 {
		t.Fatalf("postedComments = %d, want 4", len(postedComments))
	}
	if !strings.Contains(postedComments[0], "## 📝 Suggested PR Description") || !strings.Contains(postedComments[0], "fix(math): guard division by zero") {
		t.Errorf("unexpected LLM comment:\n%s", postedComments[0])
	}
	for _, want := range []string{
		"### Suggested Title",
		"`fix: Guard zero divisor (#42)`",
		"### Summary",
		"1 added, 1 modified, 1 renamed, 1 deleted",
		"[#42](https://github.com/smolboon/demo/issues/42) (Guard zero divisor)",
		"### Changes",
		"`legacy.go` → `old.go`",
		"### Checklist",
		"Verified acceptance criteria for linked issue(s)",
	} {
		if !strings.Contains(postedComments[1], want) {
			t.Errorf("fallback comment missing %q:\n%s", want, postedComments[1])
		}
	}
	if !strings.Contains(postedComments[2], "`feat: add resilient divide helper`") {
		t.Errorf("expected preserved descriptive title in error fallback:\n%s", postedComments[2])
	}
	if !strings.Contains(postedComments[3], "No changed files were detected") || !strings.Contains(postedComments[3], "`chore: pull request updates`") {
		t.Errorf("unexpected empty PR fallback:\n%s", postedComments[3])
	}

	// Cover suggestPRTitle single-area and multi-area cases directly.
	if got := suggestPRTitle("", []prrender.FileChange{{Path: "internal/worker/a.go"}}, nil); !strings.Contains(got, "chore(internal/worker)") {
		t.Errorf("single-area title = %q", got)
	}
	if got := suggestPRTitle("tmp", []prrender.FileChange{{Path: "a.go"}, {Path: "pkg/b.go"}}, nil); !strings.Contains(got, "chore: update 2 file(s)") {
		t.Errorf("multi-area title = %q", got)
	}
}
