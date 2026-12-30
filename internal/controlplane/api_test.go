// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smolboon/smort-code-review/internal/botcmd"
	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

func TestMetricsEndpointAndCounters(t *testing.T) {
	const secret = "metrics-secret"

	var nilMetrics *Metrics
	if nilMetrics.UptimeSeconds() != 0 {
		t.Fatalf("nil Metrics.UptimeSeconds() = %v, want 0", nilMetrics.UptimeSeconds())
	}
	if (&Metrics{}).UptimeSeconds() != 0 {
		t.Fatalf("zero Metrics.UptimeSeconds() = %v, want 0", (&Metrics{}).UptimeSeconds())
	}

	var failNext atomic.Bool
	ld := &LocalDispatcher{
		MaxConcurrency: 2,
		Handler: func(_ context.Context, job Job) error {
			if job.Prompt == "fail-exec" {
				return errors.New("boom")
			}
			return nil
		},
		OnDispatch: func(_ context.Context, _ Job) error {
			if failNext.Load() {
				return errors.New("dispatch unavailable")
			}
			return nil
		},
	}

	srv := NewServer(ServerConfig{
		WebhookSecret: secret,
		ServerToken:   "tok-123",
		Dispatcher:    ld,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	sendWebhook := func(event, delivery string, raw []byte, sign bool) int {
		t.Helper()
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
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// 1. Rejected (invalid signature)
	if code := sendWebhook("ping", "m-0", []byte(`{}`), false); code != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook status = %d, want 401", code)
	}
	// 2. Rejected (bad JSON pull_request)
	if code := sendWebhook("pull_request", "m-bad-pr", []byte(`{bad`), true); code != http.StatusBadRequest {
		t.Fatalf("bad PR JSON status = %d, want 400", code)
	}
	// 3. Rejected (bad JSON issue_comment)
	if code := sendWebhook("issue_comment", "m-bad-ic", []byte(`{bad`), true); code != http.StatusBadRequest {
		t.Fatalf("bad IC JSON status = %d, want 400", code)
	}
	// 4. Rejected (bad JSON review_comment)
	if code := sendWebhook("pull_request_review_comment", "m-bad-rc", []byte(`{bad`), true); code != http.StatusBadRequest {
		t.Fatalf("bad RC JSON status = %d, want 400", code)
	}

	// 5. Valid PR webhook -> dispatched + completed
	prBody, _ := json.Marshal(map[string]any{
		"action":     "opened",
		"repository": map[string]any{"name": "repo", "owner": map[string]any{"login": "org"}},
		"pull_request": map[string]any{
			"number": 1,
			"title":  "feat: test",
			"head":   map[string]any{"sha": "aaa", "ref": "feat"},
			"base":   map[string]any{"sha": "bbb", "ref": "main"},
		},
	})
	if code := sendWebhook("pull_request", "m-pr-1", prBody, true); code != http.StatusAccepted {
		t.Fatalf("valid PR status = %d, want 202", code)
	}
	// 6. Duplicate delivery ID
	if code := sendWebhook("pull_request", "m-pr-1", prBody, true); code != http.StatusOK {
		t.Fatalf("duplicate delivery status = %d, want 200", code)
	}

	// 7. Job forwarded with execution failure
	failJobReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", strings.NewReader(`{"owner":"org","repo":"repo","pr_number":2,"kind":"chat","prompt":"fail-exec"}`))
	failJobReq.Header.Set("Authorization", "Bearer tok-123")
	failJobReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(failJobReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("fail-exec job dispatch status = %d, want 202", resp.StatusCode)
	}

	// 8. Dispatch-level failure
	failNext.Store(true)
	dispFailReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", strings.NewReader(`{"owner":"org","repo":"repo","pr_number":3,"kind":"chat"}`))
	dispFailReq.Header.Set("Authorization", "Bearer tok-123")
	resp, err = http.DefaultClient.Do(dispFailReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("dispatch error status = %d, want 502", resp.StatusCode)
	}

	ld.Wait()

	mResp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200", mResp.StatusCode)
	}
	if ct := mResp.Header.Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want Prometheus exposition type", ct)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(mResp.Body)
	body := buf.String()

	expectedLines := []string{
		"smort_webhooks_total 6",
		"smort_webhooks_rejected_total 4",
		"smort_deliveries_deduplicated_total 1",
		"smort_jobs_dispatched_total 2",
		"smort_jobs_failed_total 2",
		"smort_jobs_completed_total 1",
		"# TYPE smort_server_uptime_seconds gauge",
		"smort_server_uptime_seconds ",
	}
	for _, want := range expectedLines {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics output missing %q:\n%s", want, body)
		}
	}
	if srv.Metrics().JobsCompletedTotal.Load() != 1 {
		t.Errorf("Metrics().JobsCompletedTotal = %d, want 1", srv.Metrics().JobsCompletedTotal.Load())
	}
}

func TestJobsAPIAuthValidationAndDispatch(t *testing.T) {
	// Fail-closed when ServerToken is unset.
	unauthSrv := NewServer(ServerConfig{WebhookSecret: "sec"})
	rec := httptest.NewRecorder()
	unauthSrv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/jobs", strings.NewReader(`{"owner":"o","repo":"r","kind":"review"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured token status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "server job API token not configured") {
		t.Fatalf("unexpected 503 body: %s", rec.Body.String())
	}

	var (
		mu         sync.Mutex
		dispatched []Job
		cancelled  []string
	)
	srv := NewServer(ServerConfig{
		WebhookSecret: "sec",
		ServerToken:   "secret-bearer-token",
		Dispatcher: &LocalDispatcher{
			OnDispatch: func(_ context.Context, job Job) error {
				mu.Lock()
				dispatched = append(dispatched, job)
				mu.Unlock()
				return nil
			},
			OnCancel: func(_ context.Context, receiptID string) error {
				mu.Lock()
				cancelled = append(cancelled, receiptID)
				mu.Unlock()
				return nil
			},
		},
	})
	h := srv.Handler()

	doPost := func(auth, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/jobs", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// Auth failure cases.
	for _, tc := range []struct {
		name string
		auth string
	}{
		{"missing header", ""},
		{"wrong scheme", "Basic dXNlcjpwYXNz"},
		{"wrong token", "Bearer wrong-token"},
		{"empty bearer", "Bearer "},
	} {
		if w := doPost(tc.auth, `{"owner":"o","repo":"r","kind":"review"}`); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", tc.name, w.Code)
		}
	}

	// Malformed JSON & missing required fields.
	if w := doPost("Bearer secret-bearer-token", "{bad"); w.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON status = %d, want 400", w.Code)
	}
	if w := doPost("Bearer secret-bearer-token", `{"owner":"o","repo":"r"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("missing kind status = %d, want 400", w.Code)
	}
	if w := doPost("Bearer secret-bearer-token", `{"owner":"","repo":"r","kind":"review"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("missing owner status = %d, want 400", w.Code)
	}

	// Oversized payload rejected with 413.
	huge := strings.Repeat("a", maxWebhookBodyBytes+10)
	if w := doPost("Bearer secret-bearer-token", huge); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", w.Code)
	}

	// Valid review job without ID auto-generates UUID and sets active job.
	w1 := doPost("Bearer secret-bearer-token", `{"owner":"smolboon","repo":"smort","pr_number":7,"kind":"review","head_sha":"sha1"}`)
	if w1.Code != http.StatusAccepted {
		t.Fatalf("review job 1 status = %d, want 202: %s", w1.Code, w1.Body.String())
	}
	var resp1 map[string]any
	if err := json.Unmarshal(w1.Body.Bytes(), &resp1); err != nil {
		t.Fatal(err)
	}
	firstID, _ := resp1["id"].(string)
	if firstID == "" || resp1["job_id"] != firstID {
		t.Fatalf("expected auto-assigned matching id & job_id, got %+v", resp1)
	}

	// Second review job on same PR supersedes first job.
	w2 := doPost("Bearer secret-bearer-token", `{"id":"job-2","owner":"smolboon","repo":"smort","pr_number":7,"kind":"full_review","head_sha":"sha2"}`)
	if w2.Code != http.StatusAccepted {
		t.Fatalf("review job 2 status = %d, want 202", w2.Code)
	}
	if len(cancelled) != 1 || cancelled[0] != firstID {
		t.Fatalf("cancelled = %v, want [%s]", cancelled, firstID)
	}

	// Non-review job does not supersede active review job.
	w3 := doPost("Bearer secret-bearer-token", `{"id":"job-3","owner":"smolboon","repo":"smort","pr_number":7,"kind":"describe"}`)
	if w3.Code != http.StatusAccepted {
		t.Fatalf("describe job status = %d, want 202", w3.Code)
	}
	if len(cancelled) != 1 {
		t.Fatalf("non-review job should not supersede active job; cancelled = %v", cancelled)
	}
	if len(dispatched) != 3 || dispatched[2].Kind != JobDescribe {
		t.Fatalf("dispatched = %+v", dispatched)
	}
}

func TestValidateYAMLAPI(t *testing.T) {
	srv := NewServer(ServerConfig{WebhookSecret: "sec"})
	h := srv.Handler()

	post := func(ct, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/validate", strings.NewReader(body))
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// Valid JSON body.
	w := post("application/json", `{"yaml":"language: de-DE\nreviews:\n  profile: chill\n  effort: low\n  tools:\n    gitleaks:\n      enabled: false\n"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("valid JSON status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var res struct {
		Valid   bool     `json:"valid"`
		Errors  []string `json:"errors"`
		Summary struct {
			Language     string   `json:"language"`
			Profile      string   `json:"profile"`
			Effort       string   `json:"effort"`
			EnabledTools []string `json:"enabled_tools"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.Valid || res.Errors == nil || len(res.Errors) != 0 {
		t.Fatalf("unexpected valid response: %+v", res)
	}
	if res.Summary.Language != "de-DE" || res.Summary.Profile != "chill" || res.Summary.Effort != "low" {
		t.Fatalf("unexpected summary: %+v", res.Summary)
	}
	for _, tool := range res.Summary.EnabledTools {
		if tool == "gitleaks" {
			t.Errorf("gitleaks was disabled but appeared in enabled_tools: %v", res.Summary.EnabledTools)
		}
	}

	// Valid raw text/yaml body using default summary fields.
	wRaw := post("text/yaml", "reviews:\n  profile: assertive\n")
	if wRaw.Code != http.StatusOK {
		t.Fatalf("valid raw YAML status = %d, want 200", wRaw.Code)
	}
	if err := json.Unmarshal(wRaw.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.Valid || res.Summary.Language != "en-US" || res.Summary.Profile != "assertive" || res.Summary.Effort != "medium" {
		t.Fatalf("unexpected raw summary: %+v", res)
	}

	// Strict unknown field rejected with HTTP 200 valid:false.
	wUnknown := post("text/plain", "unknown_field: true\n")
	if wUnknown.Code != http.StatusOK {
		t.Fatalf("unknown field status = %d, want 200", wUnknown.Code)
	}
	if err := json.Unmarshal(wUnknown.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Valid || len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "unknown_field") {
		t.Fatalf("expected strict unknown field error, got %+v", res)
	}

	// Semantic validation error (invalid profile).
	wBadProfile := post("text/yaml", "reviews:\n  profile: turbo\n")
	if wBadProfile.Code != http.StatusOK {
		t.Fatalf("invalid profile status = %d, want 200", wBadProfile.Code)
	}
	if err := json.Unmarshal(wBadProfile.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Valid || len(res.Errors) != 1 {
		t.Fatalf("expected validation error, got %+v", res)
	}

	// 400 error cases: empty body, bad JSON, missing yaml key, empty yaml string.
	if w := post("text/yaml", "   "); w.Code != http.StatusBadRequest {
		t.Errorf("empty body status = %d, want 400", w.Code)
	}
	if w := post("application/json", "{bad"); w.Code != http.StatusBadRequest {
		t.Errorf("bad JSON status = %d, want 400", w.Code)
	}
	if w := post("application/json", `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("missing yaml key status = %d, want 400", w.Code)
	}
	if w := post("application/json", `{"yaml":"  "}`); w.Code != http.StatusBadRequest {
		t.Errorf("empty yaml value status = %d, want 400", w.Code)
	}

	// 413 when > 64 KiB.
	if w := post("text/yaml", strings.Repeat("a", maxValidateBodyBytes+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized YAML status = %d, want 413", w.Code)
	}
}

func TestLearningsAPI(t *testing.T) {
	// 503 when ServerToken missing.
	noTok := NewServer(ServerConfig{WebhookSecret: "sec"})
	w := httptest.NewRecorder()
	noTok.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/learnings", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing token status = %d, want 503", w.Code)
	}

	// 503 when Learnings store nil.
	noStore := NewServer(ServerConfig{WebhookSecret: "sec", ServerToken: "tok"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/learnings", nil)
	req.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	noStore.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status = %d, want 503", w.Code)
	}

	// Full CRUD with persistent file store.
	storePath := filepath.Join(t.TempDir(), "learnings.json")
	store, err := knowledge.Open(storePath)
	if err != nil {
		t.Fatalf("knowledge.Open: %v", err)
	}
	srv := NewServer(ServerConfig{
		WebhookSecret: "sec",
		ServerToken:   "lrn-secret",
		Learnings:     store,
	})
	h := srv.Handler()

	doReq := func(method, path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// 401 on wrong token for all three endpoints.
	if r := doReq(http.MethodGet, "/api/v1/learnings", "bad", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("GET bad token = %d, want 401", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/v1/learnings", "bad", `{"rule":"x"}`); r.Code != http.StatusUnauthorized {
		t.Fatalf("POST bad token = %d, want 401", r.Code)
	}
	if r := doReq(http.MethodDelete, "/api/v1/learnings/lrn_123", "bad", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("DELETE bad token = %d, want 401", r.Code)
	}

	// Empty list returns [] not null.
	rList := doReq(http.MethodGet, "/api/v1/learnings", "lrn-secret", "")
	if rList.Code != http.StatusOK || !strings.Contains(rList.Body.String(), `"learnings":[]`) {
		t.Fatalf("empty list = (%d, %s)", rList.Code, rList.Body.String())
	}

	// Invalid POST payloads.
	if r := doReq(http.MethodPost, "/api/v1/learnings", "lrn-secret", "{bad"); r.Code != http.StatusBadRequest {
		t.Errorf("bad JSON = %d, want 400", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/v1/learnings", "lrn-secret", `{"rule":"   "}`); r.Code != http.StatusBadRequest {
		t.Errorf("empty rule = %d, want 400", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/v1/learnings", "lrn-secret", `{"rule":"ok","path_glob":"[unclosed"}`); r.Code != http.StatusBadRequest {
		t.Errorf("invalid glob = %d, want 400", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/v1/learnings", "lrn-secret", strings.Repeat("x", maxLearningBodyBytes+1)); r.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized learning = %d, want 413", r.Code)
	}

	// Create two learnings.
	rCreate1 := doReq(http.MethodPost, "/api/v1/learnings", "lrn-secret", `{"scope":"repo","repo":"smolboon/smort","path_glob":"internal/**","rule":"Always propagate context","source":"dashboard"}`)
	if rCreate1.Code != http.StatusCreated {
		t.Fatalf("create 1 = (%d, %s)", rCreate1.Code, rCreate1.Body.String())
	}
	var created1 knowledge.Learning
	if err := json.Unmarshal(rCreate1.Body.Bytes(), &created1); err != nil {
		t.Fatal(err)
	}
	if created1.ID == "" || created1.Source != "dashboard" || created1.Scope != knowledge.ScopeRepo {
		t.Fatalf("unexpected created1: %+v", created1)
	}

	rCreate2 := doReq(http.MethodPost, "/api/v1/learnings", "lrn-secret", `{"scope":"org","repo":"smolboon","rule":"Prefer structured JSON logs"}`)
	if rCreate2.Code != http.StatusCreated {
		t.Fatalf("create 2 = (%d, %s)", rCreate2.Code, rCreate2.Body.String())
	}
	var created2 knowledge.Learning
	if err := json.Unmarshal(rCreate2.Body.Bytes(), &created2); err != nil {
		t.Fatal(err)
	}
	if created2.Source != "api" || created2.Scope != knowledge.ScopeOrg {
		t.Fatalf("unexpected created2: %+v", created2)
	}

	// Filtered list.
	rFiltered := doReq(http.MethodGet, "/api/v1/learnings?repo=smolboon/smort&scope=repo&q=context", "lrn-secret", "")
	if rFiltered.Code != http.StatusOK {
		t.Fatalf("filtered list = %d", rFiltered.Code)
	}
	var listResp struct {
		Learnings []knowledge.Learning `json:"learnings"`
	}
	if err := json.Unmarshal(rFiltered.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Learnings) != 1 || listResp.Learnings[0].ID != created1.ID {
		t.Fatalf("filtered learnings = %+v, want only %s", listResp.Learnings, created1.ID)
	}

	// Delete existing learning -> 200, then second delete -> 404.
	rDel := doReq(http.MethodDelete, "/api/v1/learnings/"+created1.ID, "lrn-secret", "")
	if rDel.Code != http.StatusOK || !strings.Contains(rDel.Body.String(), `"deleted":true`) {
		t.Fatalf("delete = (%d, %s)", rDel.Code, rDel.Body.String())
	}
	rDelAgain := doReq(http.MethodDelete, "/api/v1/learnings/"+created1.ID, "lrn-secret", "")
	if rDelAgain.Code != http.StatusNotFound {
		t.Fatalf("delete missing = %d, want 404", rDelAgain.Code)
	}
}

func TestCommandToJobKindMapping(t *testing.T) {
	cases := []struct {
		cmd  botcmd.Kind
		want JobKind
	}{
		{botcmd.CmdReview, JobReview},
		{botcmd.CmdFullReview, JobFullReview},
		{botcmd.CmdSummary, JobSummary},
		{botcmd.CmdDescribe, JobDescribe},
		{botcmd.CmdResolve, JobResolve},
		{botcmd.CmdGenerateDiagram, JobGenerateDiagram},
		{botcmd.CmdGenerateDocstrings, JobGenerateDocstrings},
		{botcmd.CmdGenerateUnitTests, JobGenerateUnitTests},
		{botcmd.CmdRemember, JobRemember},
		{botcmd.CmdChat, JobChat},
	}
	for _, tc := range cases {
		if got := commandToJobKind(tc.cmd); got != tc.want {
			t.Errorf("commandToJobKind(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

func TestLocalDispatcherAsyncBoundedConcurrencyAndCancellation(t *testing.T) {
	t.Run("bounded concurrency and completion", func(t *testing.T) {
		var (
			active      atomic.Int32
			maxObserved atomic.Int32
			completed   atomic.Int32
		)
		d := &LocalDispatcher{
			MaxConcurrency: 2,
			Handler: func(_ context.Context, _ Job) error {
				cur := active.Add(1)
				for {
					prev := maxObserved.Load()
					if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
				active.Add(-1)
				return nil
			},
			OnComplete: func(_ Job, err error) {
				if err == nil {
					completed.Add(1)
				}
			},
		}

		for i := range 6 {
			rec, err := d.Dispatch(context.Background(), Job{Owner: "o", Repo: "r", PRNumber: i + 1, Kind: JobReview})
			if err != nil || rec.ReceiptID == "" {
				t.Fatalf("Dispatch %d = (%+v, %v)", i, rec, err)
			}
		}
		d.Wait()
		if completed.Load() != 6 {
			t.Fatalf("completed = %d, want 6", completed.Load())
		}
		if maxObserved.Load() > 2 {
			t.Fatalf("maxObserved concurrency = %d, want <= 2", maxObserved.Load())
		}
		if d.Running() != 0 {
			t.Fatalf("Running() after Wait = %d, want 0", d.Running())
		}
	})

	t.Run("cancel running job and queued job", func(t *testing.T) {
		started1 := make(chan struct{})
		var (
			mu          sync.Mutex
			results     = make(map[string]error)
			job2Entered atomic.Bool
		)
		d := &LocalDispatcher{
			MaxConcurrency: 1,
			Handler: func(ctx context.Context, job Job) error {
				if job.ID == "job-1" {
					close(started1)
					<-ctx.Done()
					return ctx.Err()
				}
				job2Entered.Store(true)
				return nil
			},
			OnComplete: func(job Job, err error) {
				mu.Lock()
				results[job.ID] = err
				mu.Unlock()
			},
		}

		if _, err := d.Dispatch(context.Background(), Job{ID: "job-1", Owner: "o", Repo: "r", Kind: JobReview}); err != nil {
			t.Fatal(err)
		}
		<-started1
		if d.Running() != 1 {
			t.Fatalf("Running() while job-1 active = %d, want 1", d.Running())
		}

		// Queue job-2 while slot 1 is occupied, then cancel job-2 before it can run.
		if _, err := d.Dispatch(context.Background(), Job{ID: "job-2", Owner: "o", Repo: "r", Kind: JobReview}); err != nil {
			t.Fatal(err)
		}
		if err := d.Cancel(context.Background(), "job-2"); err != nil {
			t.Fatalf("Cancel job-2: %v", err)
		}
		if err := d.Cancel(context.Background(), "job-1"); err != nil {
			t.Fatalf("Cancel job-1: %v", err)
		}
		d.Wait()

		if job2Entered.Load() {
			t.Fatal("queued job-2 should not have entered Handler after cancellation")
		}
		if !errors.Is(results["job-1"], context.Canceled) {
			t.Errorf("job-1 result = %v, want context.Canceled", results["job-1"])
		}
		if !errors.Is(results["job-2"], context.Canceled) {
			t.Errorf("job-2 result = %v, want context.Canceled", results["job-2"])
		}
	})

	t.Run("panic recovery and pre-cancelled dispatch context", func(t *testing.T) {
		var (
			mu   sync.Mutex
			errs []error
		)
		d := &LocalDispatcher{
			Handler: func(_ context.Context, job Job) error {
				if job.ID == "panic-job" {
					panic("unexpected nil deref")
				}
				return nil
			},
			OnComplete: func(_ Job, err error) {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			},
		}

		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := d.Dispatch(cancelledCtx, Job{ID: "aborted"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Dispatch with cancelled ctx = %v, want context.Canceled", err)
		}

		if _, err := d.Dispatch(context.Background(), Job{ID: "panic-job"}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Dispatch(context.Background(), Job{ID: "ok-job"}); err != nil {
			t.Fatal(err)
		}
		d.Wait()

		if len(errs) != 2 {
			t.Fatalf("expected 2 completions, got %v", errs)
		}
		sawPanic := false
		sawOK := false
		for _, e := range errs {
			if e == nil {
				sawOK = true
			} else if strings.Contains(e.Error(), "panic") {
				sawPanic = true
			}
		}
		if !sawPanic || !sawOK {
			t.Fatalf("expected one panic error and one nil error, got %v", errs)
		}
	})

	t.Run("async job survives HTTP request context cancellation", func(t *testing.T) {
		done := make(chan error, 1)
		ld := &LocalDispatcher{
			Handler: func(ctx context.Context, _ Job) error {
				time.Sleep(30 * time.Millisecond)
				done <- ctx.Err()
				return ctx.Err()
			},
		}
		srv := NewServer(ServerConfig{
			WebhookSecret: "sec",
			ServerToken:   "tok",
			Dispatcher:    ld,
		})
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", strings.NewReader(`{"owner":"o","repo":"r","pr_number":1,"kind":"chat"}`))
		req.Header.Set("Authorization", "Bearer tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want 202", resp.StatusCode)
		}
		ld.Wait()
		if jobCtxErr := <-done; jobCtxErr != nil {
			t.Fatalf("background job ctx was cancelled after HTTP 202 return: %v", jobCtxErr)
		}
	})
}

func TestWebhookEdgeCasesAndConfigCallback(t *testing.T) {
	const secret = "edge-secret"
	var failDispatch atomic.Bool

	srv := NewServer(ServerConfig{
		WebhookSecret: secret,
		Dispatcher: &LocalDispatcher{
			OnDispatch: func(_ context.Context, _ Job) error {
				if failDispatch.Load() {
					return errors.New("dispatch down")
				}
				return nil
			},
		},
		ClientForInstallation: func(_ context.Context, _ int64) (*githubpub.Client, error) {
			return nil, errors.New("install token failed")
		},
		ConfigForRepo: func(_ context.Context, _, _ string) *smortyaml.Config {
			cfg := smortyaml.Default()
			off := false
			cfg.Reviews.AutoReview.Enabled = &off
			return cfg
		},
	})
	h := srv.Handler()

	send := func(event, delivery string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github", bytes.NewReader(body))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-GitHub-Delivery", delivery)
		req.Header.Set("X-Hub-Signature-256", SignGitHubPayload(secret, body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// Oversized webhook body (> 5 MiB) rejected with 413.
	if w := send("ping", "big", bytes.Repeat([]byte("x"), maxWebhookBodyBytes+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized webhook = %d, want 413", w.Code)
	}

	// Installation and unknown events.
	if w := send("installation", "inst-1", []byte(`{}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "acknowledged") {
		t.Fatalf("installation = (%d, %s)", w.Code, w.Body.String())
	}
	if w := send("star", "", []byte(`{}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ignored") {
		t.Fatalf("unknown event = (%d, %s)", w.Code, w.Body.String())
	}

	// PR ignored action and skipped by ConfigForRepo auto_review.enabled=false.
	if w := send("pull_request", "pr-lbl", []byte(`{"action":"labeled","repository":{"name":"r","owner":{"login":"o"}},"pull_request":{"number":1}}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ignored_action") {
		t.Fatalf("labeled PR = (%d, %s)", w.Code, w.Body.String())
	}
	if w := send("pull_request", "pr-skip", []byte(`{"action":"opened","repository":{"name":"r","owner":{"login":"o"}},"pull_request":{"number":1,"title":"feat"}}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "skipped") {
		t.Fatalf("skipped PR = (%d, %s)", w.Code, w.Body.String())
	}

	// Non-PR issue comment, bot comment, and no-mention comment.
	if w := send("issue_comment", "ic-nonpr", []byte(`{"action":"created","issue":{"number":1}}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ignored_non_pr") {
		t.Fatalf("non-pr comment = (%d, %s)", w.Code, w.Body.String())
	}
	if w := send("issue_comment", "ic-bot", []byte(`{"action":"created","issue":{"number":1,"pull_request":{"url":"u"}},"comment":{"user":{"login":"bot","type":"Bot"},"body":"@smort review"}}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ignored") {
		t.Fatalf("bot issue comment = (%d, %s)", w.Code, w.Body.String())
	}
	if w := send("issue_comment", "ic-nomention", []byte(`{"action":"created","issue":{"number":1,"pull_request":{"url":"u"}},"comment":{"user":{"login":"alice","type":"User"},"body":"looks good"}}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "no_mention") {
		t.Fatalf("no mention issue comment = (%d, %s)", w.Code, w.Body.String())
	}
	// @smort configuration exercises ghClient error fallback cleanly.
	if w := send("issue_comment", "ic-cfg", []byte(`{"action":"created","installation":{"id":5},"repository":{"name":"r","owner":{"login":"o"}},"issue":{"number":1,"pull_request":{"url":"u"}},"comment":{"user":{"login":"alice","type":"User"},"body":"@smort configuration"}}`)); w.Code != http.StatusOK {
		t.Fatalf("config cmd with failing ghClient = %d, want 200", w.Code)
	}

	// Checkbox edit with no newly toggled trigger and with failing dispatcher.
	noTrigBody, _ := json.Marshal(map[string]any{
		"action":     "edited",
		"repository": map[string]any{"name": "r", "owner": map[string]any{"login": "o"}},
		"issue":      map[string]any{"number": 1, "pull_request": map[string]any{"url": "u"}},
		"comment":    map[string]any{"id": 2, "body": prrender.SummaryMarker + "\n- [ ] Generate docstrings"},
		"changes":    map[string]any{"body": map[string]any{"from": prrender.SummaryMarker + "\n- [ ] Generate docstrings"}},
	})
	if w := send("issue_comment", "ic-notrig", noTrigBody); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "no_checkbox_trigger") {
		t.Fatalf("no trigger checkbox = (%d, %s)", w.Code, w.Body.String())
	}
	failDispatch.Store(true)
	trigBody, _ := json.Marshal(map[string]any{
		"action":     "edited",
		"repository": map[string]any{"name": "r", "owner": map[string]any{"login": "o"}},
		"issue":      map[string]any{"number": 1, "pull_request": map[string]any{"url": "u"}},
		"comment":    map[string]any{"id": 2, "body": prrender.SummaryMarker + "\n- [x] Generate docstrings"},
		"changes":    map[string]any{"body": map[string]any{"from": prrender.SummaryMarker + "\n- [ ] Generate docstrings"}},
	})
	if w := send("issue_comment", "ic-trigfail", trigBody); w.Code != http.StatusBadGateway {
		t.Fatalf("failing checkbox dispatch = %d, want 502", w.Code)
	}

	// Review comment bot & no-mention.
	if w := send("pull_request_review_comment", "rc-bot", []byte(`{"action":"created","comment":{"user":{"login":"smort[bot]","type":"Bot"},"body":"@smort hi"}}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ignored") {
		t.Fatalf("bot review comment = (%d, %s)", w.Code, w.Body.String())
	}
	if w := send("pull_request_review_comment", "rc-nomention", []byte(`{"action":"created","comment":{"user":{"login":"alice","type":"User"},"body":"nit: rename"}}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "no_mention") {
		t.Fatalf("no mention review comment = (%d, %s)", w.Code, w.Body.String())
	}
}
