// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

func TestVerifyGitHubSignatureAndAutoReviewPolicy(t *testing.T) {
	payload := []byte(`{"zen":"keep it smort"}`)
	sig := SignGitHubPayload("top-secret", payload)
	if !VerifyGitHubSignature("top-secret", payload, sig) {
		t.Fatal("expected valid signature to verify")
	}
	if VerifyGitHubSignature("wrong-secret", payload, sig) {
		t.Fatal("wrong secret must fail")
	}
	if VerifyGitHubSignature("", payload, sig) || VerifyGitHubSignature("top-secret", payload, "sha256=bad") {
		t.Fatal("empty secret or malformed header must fail")
	}

	cfg := smortyaml.Default()
	cfg.Reviews.AutoReview.BaseBranches = []string{"main", "release/*"}
	cfg.Reviews.AutoReview.IgnoreTitleKeywords = []string{"WIP", "DO NOT MERGE"}

	pr := WebhookPullRequest{Title: "feat: add auth", Draft: false}
	pr.Base.Ref = "main"
	if ok, reason := ShouldAutoReview(pr, cfg); !ok {
		t.Fatalf("expected auto review allowed, got rejected: %s", reason)
	}
	pr.Draft = true
	if ok, _ := ShouldAutoReview(pr, cfg); ok {
		t.Error("draft PR should be skipped when drafts=false")
	}
	pr.Draft = false
	pr.Base.Ref = "experimental"
	if ok, _ := ShouldAutoReview(pr, cfg); ok {
		t.Error("non-matching base branch should be skipped")
	}
	pr.Base.Ref = "release/v1"
	pr.Title = "[WIP] spike"
	if ok, _ := ShouldAutoReview(pr, cfg); ok {
		t.Error("ignored keyword title should be skipped")
	}
	off := false
	cfg.Reviews.AutoReview.Enabled = &off
	if ok, _ := ShouldAutoReview(pr, cfg); ok {
		t.Error("disabled auto_review should skip")
	}
}

func TestAppJWTAndInstallationTokenExchange(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pkcs1PEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	if _, err := ParseRSAPrivateKeyPEM(pkcs1PEM); err != nil {
		t.Fatalf("ParseRSAPrivateKeyPEM PKCS1: %v", err)
	}
	pkcs8Bytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8PEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8Bytes})
	parsed, err := ParseRSAPrivateKeyPEM(pkcs8PEM)
	if err != nil {
		t.Fatalf("ParseRSAPrivateKeyPEM PKCS8: %v", err)
	}
	if _, err := ParseRSAPrivateKeyPEM([]byte("not a pem")); err == nil {
		t.Error("expected error for invalid PEM")
	}

	jwtStr, err := MintAppJWT("12345", parsed, time.Now())
	if err != nil || strings.Count(jwtStr, ".") != 2 {
		t.Fatalf("MintAppJWT = (%q, %v)", jwtStr, err)
	}

	calls := 0
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      "ghs_cached_token",
			"expires_at": time.Now().Add(45 * time.Minute),
		})
	}))
	defer ghSrv.Close()

	minter := &AppTokenMinter{AppID: "12345", PrivateKey: parsed, BaseURL: ghSrv.URL}
	tok1, err := minter.InstallationToken(context.Background(), 99)
	if err != nil || tok1 != "ghs_cached_token" {
		t.Fatalf("InstallationToken 1 = (%q, %v)", tok1, err)
	}
	// Second call hits in-memory cache.
	tok2, err := minter.InstallationToken(context.Background(), 99)
	if err != nil || tok2 != "ghs_cached_token" || calls != 1 {
		t.Fatalf("InstallationToken cached = (%q, %v, calls=%d)", tok2, err, calls)
	}
}

func TestDispatchersGitHubActionsFlyCloudRun(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case strings.Contains(r.URL.Path, "/dispatches"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/machines"):
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "mach_42"})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/machines/mach_42"):
			w.WriteHeader(http.StatusOK)
		case strings.Contains(r.URL.Path, ":run"):
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "exec_7"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	job := Job{ID: "job-1", Kind: JobReview, Owner: "smolboon", Repo: "smort-code-review", PRNumber: 5}

	gha := &GitHubActionsDispatcher{BaseURL: srv.URL, Token: "tok"}
	if rec, err := gha.Dispatch(context.Background(), job); err != nil || rec.Driver != "github-actions" {
		t.Fatalf("GHA dispatch = (%+v, %v)", rec, err)
	}
	_ = gha.Cancel(context.Background(), "job-1")

	fly := &FlyMachinesDispatcher{APIBaseURL: srv.URL, APIToken: "ftok", AppName: "smort-workers"}
	rec, err := fly.Dispatch(context.Background(), job)
	if err != nil || rec.ReceiptID != "mach_42" {
		t.Fatalf("Fly dispatch = (%+v, %v)", rec, err)
	}
	if err := fly.Cancel(context.Background(), rec.ReceiptID); err != nil {
		t.Fatalf("Fly cancel: %v", err)
	}

	cr := &CloudRunJobsDispatcher{RunURL: srv.URL + "/jobs/smort-worker:run", AuthToken: "gtok"}
	if rec, err := cr.Dispatch(context.Background(), job); err != nil || rec.ReceiptID != "exec_7" {
		t.Fatalf("CloudRun dispatch = (%+v, %v)", rec, err)
	}
	_ = cr.Cancel(context.Background(), "exec_7")
	if _, err := (&CloudRunJobsDispatcher{}).Dispatch(context.Background(), job); err == nil {
		t.Error("expected missing RunURL error")
	}
}

func TestWebhookServerLifecycleSupersedePauseChatAndCheckboxes(t *testing.T) {
	const secret = "webhook-secret-xyz"
	var (
		mu             sync.Mutex
		dispatchedJobs []Job
		cancelledIDs   []string
		postedComments []string
		checkRuns      int
	)

	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/check-runs"):
			checkRuns++
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: int64(100 + checkRuns)})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/9/comments"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			postedComments = append(postedComments, body["body"])
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: int64(len(postedComments))})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer ghMock.Close()

	srv := NewServer(ServerConfig{
		WebhookSecret: secret,
		PublicURL:     "https://smort-code-review.vercel.app",
		Dispatcher: &LocalDispatcher{
			OnDispatch: func(_ context.Context, job Job) error {
				mu.Lock()
				dispatchedJobs = append(dispatchedJobs, job)
				mu.Unlock()
				return nil
			},
			OnCancel: func(_ context.Context, receiptID string) error {
				mu.Lock()
				cancelledIDs = append(cancelledIDs, receiptID)
				mu.Unlock()
				return nil
			},
		},
		ClientForInstallation: func(_ context.Context, _ int64) (*githubpub.Client, error) {
			c := githubpub.NewClient("tok")
			c.BaseURL = ghMock.URL
			return c, nil
		},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	sendWebhook := func(event, delivery string, payload any, sign bool) *http.Response {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/webhooks/github", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-GitHub-Delivery", delivery)
		if sign {
			req.Header.Set("X-Hub-Signature-256", SignGitHubPayload(secret, raw))
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Health check works.
	hResp, err := http.Get(ts.URL + "/healthz")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = (%v, %v)", hResp, err)
	}
	hResp.Body.Close()

	// Unsigned request rejected with 401.
	if resp := sendWebhook("ping", "d-0", map[string]string{}, false); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned status = %d, want 401", resp.StatusCode)
	}

	// Ping returns 200.
	if resp := sendWebhook("ping", "d-ping", map[string]string{"zen": "ok"}, true); resp.StatusCode != http.StatusOK {
		t.Fatalf("ping status = %d, want 200", resp.StatusCode)
	}

	// PR opened dispatches review + creates Check Run.
	prEvent := map[string]any{
		"action":       "opened",
		"installation": map[string]any{"id": 1},
		"repository":   map[string]any{"name": "smort-code-review", "owner": map[string]any{"login": "smolboon"}},
		"pull_request": map[string]any{
			"number": 9,
			"title":  "feat: add server",
			"draft":  false,
			"head":   map[string]any{"sha": "aaa111", "ref": "feat"},
			"base":   map[string]any{"sha": "bbb222", "ref": "main"},
		},
	}
	if resp := sendWebhook("pull_request", "d-pr-1", prEvent, true); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("pr opened status = %d, want 202", resp.StatusCode)
	}

	// Duplicate delivery ID is ignored idempotently.
	if resp := sendWebhook("pull_request", "d-pr-1", prEvent, true); resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate delivery status = %d, want 200", resp.StatusCode)
	}

	// PR synchronize supersedes & cancels prior active job.
	prEvent["action"] = "synchronize"
	prEvent["pull_request"].(map[string]any)["head"] = map[string]any{"sha": "ccc333", "ref": "feat"}
	if resp := sendWebhook("pull_request", "d-pr-2", prEvent, true); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("pr sync status = %d, want 202", resp.StatusCode)
	}
	if len(cancelledIDs) != 1 {
		t.Fatalf("expected 1 superseded job cancelled, got %v", cancelledIDs)
	}

	// @smort pause pauses subsequent synchronize events; @smort help replies immediately; @smort resume unpauses.
	commentPayload := func(body string) map[string]any {
		return map[string]any{
			"action":       "created",
			"installation": map[string]any{"id": 1},
			"repository":   map[string]any{"name": "smort-code-review", "owner": map[string]any{"login": "smolboon"}},
			"issue":        map[string]any{"number": 9, "title": "feat: add server", "pull_request": map[string]any{"url": "https://api.github.com/repos/smolboon/smort-code-review/pulls/9"}},
			"comment":      map[string]any{"id": 50, "body": body, "user": map[string]any{"login": "alice", "type": "User"}},
		}
	}
	sendWebhook("issue_comment", "d-c-help", commentPayload("@smort help"), true)
	sendWebhook("issue_comment", "d-c-cfg", commentPayload("@smort configuration"), true)
	sendWebhook("issue_comment", "d-c-pause", commentPayload("@smort pause"), true)
	if resp := sendWebhook("pull_request", "d-pr-3", prEvent, true); resp.StatusCode != http.StatusOK {
		t.Fatalf("paused PR status = %d, want 200", resp.StatusCode)
	}
	sendWebhook("issue_comment", "d-c-resume", commentPayload("@smort resume"), true)

	// Finishing Touches checkbox edit dispatches docstring generation.
	editEv := map[string]any{
		"action":       "edited",
		"installation": map[string]any{"id": 1},
		"repository":   map[string]any{"name": "smort-code-review", "owner": map[string]any{"login": "smolboon"}},
		"issue":        map[string]any{"number": 9, "title": "feat: add server", "pull_request": map[string]any{"url": "u"}},
		"comment":      map[string]any{"id": 51, "body": prrender.SummaryMarker + "\n- [x] Generate docstrings", "user": map[string]any{"login": "smort[bot]", "type": "Bot"}},
		"changes":      map[string]any{"body": map[string]any{"from": prrender.SummaryMarker + "\n- [ ] Generate docstrings"}},
		"sender":       map[string]any{"login": "alice", "type": "User"},
	}
	if resp := sendWebhook("issue_comment", "d-edit-1", editEv, true); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("checkbox edit status = %d, want 202", resp.StatusCode)
	}

	// Inline review comment reply dispatches chat job.
	rcEv := map[string]any{
		"action":       "created",
		"installation": map[string]any{"id": 1},
		"repository":   map[string]any{"name": "smort-code-review", "owner": map[string]any{"login": "smolboon"}},
		"pull_request": map[string]any{"number": 9, "title": "feat", "head": map[string]any{"sha": "ccc333"}, "base": map[string]any{"ref": "main"}},
		"comment":      map[string]any{"id": 77, "path": "main.go", "diff_hunk": "@@ -1 +1 @@", "body": "@smort why flag this?", "user": map[string]any{"login": "alice", "type": "User"}},
	}
	if resp := sendWebhook("pull_request_review_comment", "d-rc-1", rcEv, true); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("review comment chat status = %d, want 202", resp.StatusCode)
	}

	// Closing PR cancels active job.
	prEvent["action"] = "closed"
	if resp := sendWebhook("pull_request", "d-pr-close", prEvent, true); resp.StatusCode != http.StatusOK {
		t.Fatalf("pr closed status = %d, want 200", resp.StatusCode)
	}

	if checkRuns != 2 {
		t.Errorf("checkRuns = %d, want 2", checkRuns)
	}
	if len(dispatchedJobs) != 4 {
		t.Fatalf("dispatchedJobs = %d, want 4 (2 reviews + 1 docstrings + 1 chat): %+v", len(dispatchedJobs), dispatchedJobs)
	}
	if len(postedComments) != 4 {
		t.Errorf("instant comments = %d, want 4 (help, config, pause, resume)", len(postedComments))
	}
}
