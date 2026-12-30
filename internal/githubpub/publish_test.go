// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package githubpub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

func TestLineRangeOverlapIoUAndDeduplicateInline(t *testing.T) {
	if got := LineRangeOverlapIoU(10, 14, 10, 14); got != 1.0 {
		t.Errorf("exact overlap = %v, want 1.0", got)
	}
	if got := LineRangeOverlapIoU(10, 14, 20, 25); got != 0 {
		t.Errorf("disjoint overlap = %v, want 0", got)
	}
	if got := LineRangeOverlapIoU(0, 5, 1, 5); got != 0 {
		t.Errorf("zero start = %v, want 0", got)
	}
	// Lines 10-14 (5 lines) and 11-15 (5 lines): inter=4, union=6 => 0.6667 >= 0.6
	if got := LineRangeOverlapIoU(10, 14, 11, 15); got < 0.6 {
		t.Errorf("expected overlap >= 0.6, got %v", got)
	}

	c1 := model.LlmComment{Path: "a.go", StartLine: 10, EndLine: 14, Severity: "high", Content: "Bug A"}
	c2 := model.LlmComment{Path: "a.go", StartLine: 40, EndLine: 40, Severity: "high", Content: "Bug B"}
	c3 := model.LlmComment{Path: "b.go", StartLine: 5, EndLine: 5, Severity: "medium", Content: "Bug C"}

	existing := []ReviewComment{
		// Overlapping Smort comment on a.go:11-15.
		{ID: 1, Path: "a.go", StartLine: 11, Line: 15, Body: "Prior\n" + prrender.CommentMarkerPrefix + "old -->"},
		// Non-Smort human comment on a.go:40 must not suppress Smort finding.
		{ID: 2, Path: "a.go", Line: 40, Body: "Human note"},
		// Exact ID match on b.go:5.
		{ID: 3, Path: "b.go", Line: 5, Body: prrender.CommentMarkerPrefix + prrender.ComputeCommentID(c3) + " -->"},
	}

	fresh, skipped := DeduplicateInline([]model.LlmComment{c1, c2, c3}, existing, 0.6)
	if skipped != 2 || len(fresh) != 1 || fresh[0].Content != "Bug B" {
		t.Fatalf("got fresh=%+v skipped=%d, want [Bug B] skipped=2", fresh, skipped)
	}
}

func TestPublishReviewFullLifecycleWithBatchFallbackStickyUpdateAndChecks(t *testing.T) {
	var (
		mu              sync.Mutex
		updatedComment  string
		resolvedThreads []string
		checkRunCreated CheckRunRequest
		reviewCalls     int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/smolboon/demo/pulls/7/comments"):
			_ = json.NewEncoder(w).Encode([]ReviewComment{
				{ID: 10, Path: "dup.go", Line: 5, Body: "Existing\n" + prrender.CommentMarkerPrefix + "smort-old -->"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/smolboon/demo/pulls/7/reviews":
			reviewCalls++
			var req CreateReviewRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			// Simulate GitHub HTTP 422 whenever bad.go is present in the batch.
			for _, cm := range req.Comments {
				if cm.Path == "bad.go" {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_ = json.NewEncoder(w).Encode(map[string]string{"message": "Line could not be resolved"})
					return
				}
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 99})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/smolboon/demo/issues/7/comments"):
			_ = json.NewEncoder(w).Encode([]IssueComment{
				{ID: 55, Body: prrender.SummaryMarker + "\nOld walkthrough", HTMLURL: "https://github.com/smolboon/demo/pull/7#issuecomment-55"},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/smolboon/demo/issues/comments/55":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			updatedComment = body["body"]
			_ = json.NewEncoder(w).Encode(IssueComment{ID: 55, Body: updatedComment, HTMLURL: "https://github.com/smolboon/demo/pull/7#issuecomment-55"})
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
											"id":         "TH_outdated_smort",
											"isResolved": false,
											"isOutdated": true,
											"comments": map[string]any{
												"nodes": []map[string]any{
													{"body": "Old bug\n" + prrender.CommentMarkerPrefix + "abc -->", "author": map[string]any{"__typename": "Bot", "login": "smort[bot]"}},
												},
											},
										},
										{
											"id":         "TH_human",
											"isResolved": false,
											"isOutdated": true,
											"comments": map[string]any{
												"nodes": []map[string]any{
													{"body": "Human feedback", "author": map[string]any{"__typename": "User", "login": "alice"}},
												},
											},
										},
									},
								},
							},
						},
					},
				})
				return
			}
			if strings.Contains(body.Query, "resolveReviewThread") {
				resolvedThreads = append(resolvedThreads, body.Variables["threadId"].(string))
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
				return
			}
		case r.Method == http.MethodPost && r.URL.Path == "/repos/smolboon/demo/check-runs":
			_ = json.NewDecoder(r.Body).Decode(&checkRunCreated)
			_ = json.NewEncoder(w).Encode(CheckRunResponse{ID: 777, HTMLURL: "https://github.com/smolboon/demo/runs/777"})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient("test-token")
	client.BaseURL = srv.URL
	client.GraphQLURL = srv.URL + "/graphql"

	stats, err := PublishReview(context.Background(), client, PublishRequest{
		Owner:    "smolboon",
		Repo:     "demo",
		PRNumber: 7,
		HeadSHA:  "1234567890abcdef1234567890abcdef12345678",
		PR: prrender.PRMetadata{
			Title:      "feat: add PR publishing pipeline",
			Body:       "Implements walkthrough, checks, and inline publishing. Fixes #12.",
			BaseBranch: "main",
			Files: []prrender.FileChange{
				{Path: "good.go", Status: "modified", Insertions: 20, Deletions: 5},
				{Path: "bad.go", Status: "modified", Insertions: 10, Deletions: 2},
			},
		},
		Comments: []model.LlmComment{
			{Path: "dup.go", StartLine: 5, EndLine: 5, Severity: "high", Category: "bug", Content: "Duplicate bug"},
			{Path: "good.go", StartLine: 10, EndLine: 12, Severity: "high", Category: "bug", Content: "Nil deref", SuggestionCode: "if x != nil { x.Run() }"},
			{Path: "bad.go", StartLine: 999, EndLine: 999, Severity: "medium", Category: "bug", Content: "Out of hunk"},
			{Path: "good.go", StartLine: 4, Severity: "low", Category: "style", Content: "Nitpick naming"},
			{Path: "good.go", StartLine: 0, Severity: "medium", Category: "maintainability", Content: "No line info"},
		},
		Config:          smortyaml.Default(),
		PublishCheckRun: true,
	})
	if err != nil {
		t.Fatalf("PublishReview: %v", err)
	}

	if stats.InlinePosted != 1 {
		t.Errorf("InlinePosted = %d, want 1", stats.InlinePosted)
	}
	if stats.SkippedDupes != 1 {
		t.Errorf("SkippedDupes = %d, want 1", stats.SkippedDupes)
	}
	if stats.NitpicksRouted != 1 {
		t.Errorf("NitpicksRouted = %d, want 1", stats.NitpicksRouted)
	}
	if stats.OutsideDiff != 2 {
		t.Errorf("OutsideDiff = %d, want 2 (1 line-less + 1 HTTP-422 fallback)", stats.OutsideDiff)
	}
	if stats.ResolvedThreads != 1 || len(resolvedThreads) != 1 || resolvedThreads[0] != "TH_outdated_smort" {
		t.Errorf("resolvedThreads = %v (count=%d), want [TH_outdated_smort]", resolvedThreads, stats.ResolvedThreads)
	}
	if stats.CheckRunID != 777 || checkRunCreated.Conclusion != "success" {
		t.Errorf("checkRun = (%d, %q), want (777, success)", stats.CheckRunID, checkRunCreated.Conclusion)
	}
	if reviewCalls != 3 {
		t.Errorf("reviewCalls = %d, want 3 (1 failed batch + 2 individual retries)", reviewCalls)
	}
	if !strings.Contains(updatedComment, "Out of hunk") || !strings.Contains(updatedComment, "Nitpick naming") {
		t.Errorf("sticky walkthrough missing fallback/nitpick comments:\n%s", updatedComment)
	}
}

func TestPublishReviewCreatesFreshSummaryAndHandlesNilClient(t *testing.T) {
	if _, err := PublishReview(context.Background(), nil, PublishRequest{}); err == nil {
		t.Fatal("expected error for nil client")
	}

	createdSummary := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/1/comments"):
			_ = json.NewEncoder(w).Encode([]ReviewComment{})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/issues/1/comments"):
			_ = json.NewEncoder(w).Encode([]IssueComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/1/comments"):
			createdSummary = true
			_ = json.NewEncoder(w).Encode(IssueComment{ID: 1, HTMLURL: "https://github.com/o/r/pull/1#issuecomment-1"})
		case r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/check-runs/42"):
			_ = json.NewEncoder(w).Encode(CheckRunResponse{ID: 42, HTMLURL: "https://github.com/o/r/runs/42"})
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := NewClient("tok")
	client.BaseURL = srv.URL
	client.GraphQLURL = srv.URL + "/graphql"
	cfg := smortyaml.Default()
	off := false
	cfg.Reviews.AutoResolveOutdated = &off

	stats, err := PublishReview(context.Background(), client, PublishRequest{
		Owner:    "o",
		Repo:     "r",
		PRNumber: 1,
		Config:   cfg,
	})
	if err != nil {
		t.Fatalf("PublishReview: %v", err)
	}
	if !createdSummary || stats.SummaryURL == "" {
		t.Fatalf("expected new summary comment, got %+v", stats)
	}
	if cr, err := client.UpdateCheckRun(context.Background(), "o", "r", 42, CheckRunRequest{Status: "completed", Conclusion: "success"}); err != nil || cr.ID != 42 {
		t.Fatalf("UpdateCheckRun = (%+v, %v)", cr, err)
	}
}

func TestClientPRFilesRepliesAndReactions(t *testing.T) {
	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/5/files"):
			_ = json.NewEncoder(w).Encode([]PullRequestFile{{Filename: "main.go", Status: "modified", Additions: 3, Deletions: 1, Patch: "@@ -1 +1 @@"}})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/pulls/5/comments/10/replies"):
			_ = json.NewEncoder(w).Encode(ReviewComment{ID: 11, Body: "replied"})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/reactions"):
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient("tok")
	client.BaseURL = srv.URL

	files, err := client.ListPullRequestFiles(context.Background(), "o", "r", 5)
	if err != nil || len(files) != 1 || files[0].Filename != "main.go" {
		t.Fatalf("ListPullRequestFiles = (%+v, %v)", files, err)
	}
	reply, err := client.ReplyToReviewComment(context.Background(), "o", "r", 5, 10, "replied")
	if err != nil || reply.ID != 11 {
		t.Fatalf("ReplyToReviewComment = (%+v, %v)", reply, err)
	}
	if err := client.AddIssueCommentReaction(context.Background(), "o", "r", 20, "eyes"); err != nil {
		t.Fatalf("AddIssueCommentReaction: %v", err)
	}
	if err := client.AddReviewCommentReaction(context.Background(), "o", "r", 10, "eyes"); err != nil {
		t.Fatalf("AddReviewCommentReaction: %v", err)
	}
	if len(seenPaths) != 4 {
		t.Fatalf("expected 4 API requests, got %v", seenPaths)
	}
}

func TestClientGetIssueAndUpdatePullRequestBody(t *testing.T) {
	var (
		mu             sync.Mutex
		patchPayloads  []map[string]string
		requestCounter int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requestCounter++
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/smolboon/demo/issues/42":
			_ = json.NewEncoder(w).Encode(Issue{
				Number:  42,
				Title:   "Guard nil config on startup",
				Body:    "Acceptance criteria: return error instead of panicking.",
				State:   "open",
				HTMLURL: "https://github.com/smolboon/demo/issues/42",
				Labels:  []IssueLabel{{Name: "bug"}, {Name: "priority:high"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/smolboon/demo/issues/404":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Not Found"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/smolboon/demo/issues/99":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/smolboon/demo/pulls/9":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			patchPayloads = append(patchPayloads, body)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 9})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/smolboon/demo/pulls/422":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Validation Failed"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient("tok")
	client.BaseURL = srv.URL
	ctx := context.Background()

	iss, err := client.GetIssue(ctx, "smolboon", "demo", 42)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if iss.Number != 42 || iss.Title != "Guard nil config on startup" || iss.State != "open" ||
		iss.HTMLURL != "https://github.com/smolboon/demo/issues/42" || len(iss.Labels) != 2 || iss.Labels[0].Name != "bug" {
		t.Fatalf("unexpected issue: %+v", iss)
	}

	if _, err := client.GetIssue(ctx, "smolboon", "demo", 404); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("expected 404 APIError, got %v", err)
	}
	if _, err := client.GetIssue(ctx, "smolboon", "demo", 99); err == nil {
		t.Fatal("expected error for empty issue response")
	}
	if _, err := client.GetIssue(ctx, "", "demo", 1); err == nil {
		t.Fatal("expected error for empty owner")
	}
	if _, err := client.GetIssue(ctx, "smolboon", "demo", 0); err == nil {
		t.Fatal("expected error for non-positive issue number")
	}

	// UpdatePullRequestBody with both title and body.
	if err := client.UpdatePullRequestBody(ctx, "smolboon", "demo", 9, "fix: guard nil config", "Detailed PR body"); err != nil {
		t.Fatalf("UpdatePullRequestBody(both): %v", err)
	}
	// Title only: body key must be omitted.
	if err := client.UpdatePullRequestBody(ctx, "smolboon", "demo", 9, "fix: title only", "   "); err != nil {
		t.Fatalf("UpdatePullRequestBody(title): %v", err)
	}
	// Body only: title key must be omitted.
	if err := client.UpdatePullRequestBody(ctx, "smolboon", "demo", 9, "", "body only"); err != nil {
		t.Fatalf("UpdatePullRequestBody(body): %v", err)
	}
	// Both empty: must be a no-op with zero HTTP requests.
	mu.Lock()
	beforeNoop := requestCounter
	mu.Unlock()
	if err := client.UpdatePullRequestBody(ctx, "smolboon", "demo", 9, " ", "\t"); err != nil {
		t.Fatalf("UpdatePullRequestBody(empty): %v", err)
	}
	mu.Lock()
	afterNoop := requestCounter
	mu.Unlock()
	if afterNoop != beforeNoop {
		t.Fatalf("expected no-op for empty title and body, got %d extra request(s)", afterNoop-beforeNoop)
	}
	if err := client.UpdatePullRequestBody(ctx, "", "demo", 9, "t", "b"); err == nil {
		t.Fatal("expected error for empty owner")
	}
	if err := client.UpdatePullRequestBody(ctx, "smolboon", "demo", 422, "t", "b"); !IsUnprocessable(err) {
		t.Fatalf("expected IsUnprocessable error, got %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(patchPayloads) != 3 {
		t.Fatalf("expected 3 PATCH requests, got %d (%+v)", len(patchPayloads), patchPayloads)
	}
	if patchPayloads[0]["title"] != "fix: guard nil config" || patchPayloads[0]["body"] != "Detailed PR body" {
		t.Errorf("patch[0] = %+v", patchPayloads[0])
	}
	if _, hasBody := patchPayloads[1]["body"]; hasBody || patchPayloads[1]["title"] != "fix: title only" {
		t.Errorf("patch[1] should only contain title: %+v", patchPayloads[1])
	}
	if _, hasTitle := patchPayloads[2]["title"]; hasTitle || patchPayloads[2]["body"] != "body only" {
		t.Errorf("patch[2] should only contain body: %+v", patchPayloads[2])
	}
}

func TestPublishReviewIncludesLinkedIssuesAndGraphQLErrors(t *testing.T) {
	var (
		mu              sync.Mutex
		postedSummary   string
		checkRunSummary string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/3/comments"):
			_ = json.NewEncoder(w).Encode([]ReviewComment{})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/issues/3/comments"):
			_ = json.NewEncoder(w).Encode([]IssueComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/3/comments"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			postedSummary = body["body"]
			_ = json.NewEncoder(w).Encode(IssueComment{ID: 3, HTMLURL: "https://github.com/o/r/pull/3#issuecomment-3"})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errors": []map[string]string{{"message": "forbidden"}},
			})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/check-runs"):
			var cr CheckRunRequest
			_ = json.NewDecoder(r.Body).Decode(&cr)
			if cr.Output != nil {
				checkRunSummary = cr.Output.Summary
			}
			_ = json.NewEncoder(w).Encode(CheckRunResponse{ID: 99, HTMLURL: "https://github.com/o/r/runs/99"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &Client{BaseURL: srv.URL, GraphQLURL: srv.URL + "/graphql"}
	// Verify default helpers on zero Client as well.
	zeroClient := &Client{}
	if zeroClient.baseURL() != defaultBaseURL || zeroClient.graphqlURL() != defaultGraphQLURL || zeroClient.httpClient() == nil {
		t.Fatal("zero Client defaults not initialized")
	}

	_, err := PublishReview(context.Background(), client, PublishRequest{
		Owner:    "o",
		Repo:     "r",
		PRNumber: 3,
		HeadSHA:  "abc1234567",
		PR: prrender.PRMetadata{
			Title: "fix: resolve startup crash",
			Body:  "Fixes #42 with nil guard.",
			Files: []prrender.FileChange{{Path: "main.go", Status: "modified", Insertions: 8, Deletions: 2}},
			LinkedIssues: []prrender.LinkedIssue{
				{Owner: "o", Repo: "r", Number: 42, Title: "Startup panic on nil config", State: "open", URL: "https://github.com/o/r/issues/42"},
			},
		},
		PublishCheckRun: true,
	})
	if err != nil {
		t.Fatalf("PublishReview: %v", err)
	}
	if !strings.Contains(postedSummary, "### Linked Issues") || !strings.Contains(postedSummary, "Startup panic on nil config") {
		t.Errorf("summary missing Linked Issues:\n%s", postedSummary)
	}
	if !strings.Contains(checkRunSummary, "Issue Context") || !strings.Contains(checkRunSummary, "#42") {
		t.Errorf("check run missing Issue Context:\n%s", checkRunSummary)
	}

	if _, err := client.ListReviewThreads(context.Background(), "o", "r", 3); err == nil || !strings.Contains(err.Error(), "graphql") {
		t.Fatalf("expected graphql error from ListReviewThreads, got %v", err)
	}
	if err := client.ResolveReviewThread(context.Background(), "TH_1"); err == nil || !strings.Contains(err.Error(), "resolveReviewThread") {
		t.Fatalf("expected graphql error from ResolveReviewThread, got %v", err)
	}
}
