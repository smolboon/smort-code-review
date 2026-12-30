// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/llm"
)

func TestBuildServerFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	if _, _, err := buildServerFromEnv(env(map[string]string{})); err == nil {
		t.Fatal("expected error when SMORT_WEBHOOK_SECRET missing")
	}

	srv, addr, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET": "sec",
		"PORT":                 "9090",
		"GITHUB_TOKEN":         "ghp_test",
		"SMORT_WORKER_DRIVER":  "github-actions",
	}))
	if err != nil || addr != ":9090" {
		t.Fatalf("buildServerFromEnv = (%v, %q, %v)", srv, addr, err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200", rec.Code)
	}

	// Fly and Cloud Run validation + RSA PEM parsing.
	if _, _, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET": "sec",
		"SMORT_WORKER_DRIVER":  "fly",
	})); err == nil {
		t.Error("expected fly config error")
	}
	if _, _, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET": "sec",
		"SMORT_WORKER_DRIVER":  "fly",
		"FLY_WORKER_APP":       "smort-w",
		"FLY_API_TOKEN":        "tok",
	})); err != nil {
		t.Errorf("valid fly config failed: %v", err)
	}
	if _, _, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET": "sec",
		"SMORT_WORKER_DRIVER":  "cloudrun",
	})); err == nil {
		t.Error("expected missing CLOUDRUN_JOB_RUN_URL error")
	}
	if _, _, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET": "sec",
		"SMORT_WORKER_DRIVER":  "cloudrun",
		"CLOUDRUN_JOB_RUN_URL": "https://run.googleapis.com/v2/jobs/smort:run",
	})); err != nil {
		t.Errorf("valid cloudrun config failed: %v", err)
	}
	if _, _, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET": "sec",
		"SMORT_WORKER_DRIVER":  "unknown",
	})); err == nil {
		t.Error("expected unsupported driver error")
	}

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
	if _, _, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET":     "sec",
		"SMORT_GITHUB_APP_ID":      "42",
		"SMORT_GITHUB_PRIVATE_KEY": pemStr,
	})); err != nil {
		t.Fatalf("RSA app key config failed: %v", err)
	}
}

func TestEnvAliasesListenAddrAndTokens(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	// SMORT_SERVER_ADDR takes precedence over PORT and SMORT_PORT.
	if got := resolveListenAddr(env(map[string]string{
		"SMORT_SERVER_ADDR": "127.0.0.1:9191",
		"PORT":              "7070",
		"SMORT_PORT":        "6060",
	})); got != "127.0.0.1:9191" {
		t.Fatalf("resolveListenAddr(SMORT_SERVER_ADDR) = %q, want 127.0.0.1:9191", got)
	}
	if got := resolveListenAddr(env(map[string]string{"SMORT_PORT": "8181"})); got != ":8181" {
		t.Fatalf("resolveListenAddr(SMORT_PORT) = %q, want :8181", got)
	}
	if got := resolveListenAddr(env(map[string]string{})); got != ":8080" {
		t.Fatalf("resolveListenAddr(default) = %q, want :8080", got)
	}

	// SMORT_GITHUB_APP_PRIVATE_KEY alias (with literal \n escapes) and file fallback.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
	escapedPEM := strings.ReplaceAll(pemStr, "\n", `\n`)

	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      "ghs_alias_token",
			"expires_at": time.Now().Add(30 * time.Minute),
		})
	}))
	defer ghMock.Close()

	clientFn, err := buildClientFactory(env(map[string]string{
		"SMORT_GITHUB_APP_ID":          "99",
		"SMORT_GITHUB_APP_PRIVATE_KEY": escapedPEM,
		"SMORT_GITHUB_API_URL":         ghMock.URL,
		"SMORT_GITHUB_GRAPHQL_URL":     ghMock.URL + "/graphql",
	}))
	if err != nil || clientFn == nil {
		t.Fatalf("buildClientFactory(SMORT_GITHUB_APP_PRIVATE_KEY) = (nil=%t, err=%v)", clientFn == nil, err)
	}
	ghClient, err := clientFn(context.Background(), 7)
	if err != nil || ghClient.Token != "ghs_alias_token" || ghClient.GraphQLURL != ghMock.URL+"/graphql" {
		t.Fatalf("minted client = (%+v, %v)", ghClient, err)
	}

	// Private key file fallback and error cases.
	keyFile := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(keyFile, []byte(pemStr), 0o600); err != nil {
		t.Fatal(err)
	}
	if fn, err := buildClientFactory(env(map[string]string{
		"SMORT_GITHUB_APP_ID":           "99",
		"SMORT_GITHUB_PRIVATE_KEY_FILE": keyFile,
	})); err != nil || fn == nil {
		t.Fatalf("buildClientFactory(file) = (nil=%t, err=%v)", fn == nil, err)
	}
	if _, err := buildClientFactory(env(map[string]string{
		"SMORT_GITHUB_APP_ID":           "99",
		"SMORT_GITHUB_PRIVATE_KEY_FILE": filepath.Join(t.TempDir(), "missing.pem"),
	})); err == nil {
		t.Error("expected error for missing private key file")
	}
	if _, err := buildClientFactory(env(map[string]string{
		"SMORT_GITHUB_APP_ID":          "99",
		"SMORT_GITHUB_APP_PRIVATE_KEY": "not-a-valid-pem",
	})); err == nil {
		t.Error("expected error for invalid PEM")
	}

	// SMORT_GITHUB_DISPATCH_TOKEN takes precedence over GITHUB_TOKEN.
	var gotAuth string
	dispMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer dispMock.Close()

	disp, err := buildDispatcher(env(map[string]string{
		"SMORT_WORKER_DRIVER":         "github-actions",
		"SMORT_GITHUB_API_URL":        dispMock.URL,
		"SMORT_GITHUB_DISPATCH_TOKEN": "dispatch-tok-priority",
		"GITHUB_TOKEN":                "fallback-tok",
	}), nil, nil)
	if err != nil {
		t.Fatalf("buildDispatcher(github-actions): %v", err)
	}
	if _, err := disp.Dispatch(context.Background(), controlplane.Job{ID: "j1", Owner: "o", Repo: "r", Kind: controlplane.JobReview}); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if gotAuth != "Bearer dispatch-tok-priority" {
		t.Fatalf("dispatch Authorization = %q, want Bearer dispatch-tok-priority", gotAuth)
	}

	// Invalid SMORT_LEARNINGS_PATH surfaces error.
	badLearnings := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badLearnings, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := buildServerFromEnv(env(map[string]string{
		"SMORT_WEBHOOK_SECRET": "sec",
		"SMORT_LEARNINGS_PATH": badLearnings,
	})); err == nil {
		t.Error("expected error for corrupt SMORT_LEARNINGS_PATH")
	}
}

func TestBuildLLMFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	if c, model, prov := buildLLMFromEnv(env(map[string]string{})); c != nil || model != "" || prov != "" {
		t.Fatalf("empty env = (%v, %q, %q), want nil", c, model, prov)
	}

	cOpenAI, m1, p1 := buildLLMFromEnv(env(map[string]string{
		"SMORT_LLM_URL":        "https://api.openai.com/v1",
		"SMORT_LLM_AUTH_TOKEN": "sk-test",
		"SMORT_LLM_MODEL":      "gpt-5",
	}))
	if _, ok := cOpenAI.(*llm.OpenAIClient); !ok || m1 != "gpt-5" || p1 != llm.ProtocolOpenAIChatCompletions {
		t.Fatalf("OpenAI client = (%T, %q, %q)", cOpenAI, m1, p1)
	}

	cAnthropic, m2, p2 := buildLLMFromEnv(env(map[string]string{
		"SMORT_LLM_URL":           "https://api.anthropic.com",
		"SMORT_LLM_AUTH_TOKEN":    "sk-ant",
		"SMORT_LLM_MODEL":         "claude-sonnet-4-6",
		"SMORT_LLM_USE_ANTHROPIC": "true",
	}))
	if _, ok := cAnthropic.(*llm.AnthropicClient); !ok || m2 != "claude-sonnet-4-6" || p2 != llm.ProtocolAnthropic {
		t.Fatalf("Anthropic client = (%T, %q, %q)", cAnthropic, m2, p2)
	}

	cAlias, m3, p3 := buildLLMFromEnv(env(map[string]string{
		"SMORT_LLM_URL":       "https://api.anthropic.com",
		"SMORT_LLM_TOKEN":     "sk-ant-2",
		"SMORT_LLM_MODEL":     "claude-opus-4-6",
		"SMORT_USE_ANTHROPIC": "1",
		"SMORT_LLM_PROVIDER":  "anthropic-custom",
	}))
	if _, ok := cAlias.(*llm.AnthropicClient); !ok || m3 != "claude-opus-4-6" || p3 != "anthropic-custom" {
		t.Fatalf("Anthropic alias client = (%T, %q, %q)", cAlias, m3, p3)
	}
}

func TestWiredLocalWorkerAndRESTEndpoints(t *testing.T) {
	var (
		mu       sync.Mutex
		comments []string
	)
	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/42/comments") {
			var payload map[string]string
			_ = json.NewDecoder(r.Body).Decode(&payload)
			mu.Lock()
			comments = append(comments, payload["body"])
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: 1})
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ghMock.Close()

	learningsFile := filepath.Join(t.TempDir(), "learnings.json")
	envMap := map[string]string{
		"SMORT_WEBHOOK_SECRET":    "wh-sec",
		"SMORT_SERVER_ADDR":       ":9099",
		"SMORT_SERVER_TOKEN":      "srv-secret",
		"SMORT_WORKER_DRIVER":     "local",
		"SMORT_LOCAL_CONCURRENCY": "2",
		"GITHUB_TOKEN":            "ghp_local_test",
		"SMORT_GITHUB_API_URL":    ghMock.URL,
		"SMORT_LEARNINGS_PATH":    learningsFile,
	}
	srv, addr, err := buildServerFromEnv(func(k string) string { return envMap[k] })
	if err != nil {
		t.Fatalf("buildServerFromEnv: %v", err)
	}
	if addr != ":9099" {
		t.Fatalf("addr = %q, want :9099", addr)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Dispatch a JobRemember via POST /api/jobs to verify wired LocalDispatcher -> worker.Execute.
	jobBody := `{"owner":"smolboon","repo":"smort-code-review","pr_number":42,"kind":"remember","prompt":"Always validate bearer tokens in constant time"}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", strings.NewReader(jobBody))
	req.Header.Set("Authorization", "Bearer srv-secret")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/jobs = %d, want 202", resp.StatusCode)
	}

	// Wait for background worker execution to complete by observing /metrics.
	deadline := time.Now().Add(3 * time.Second)
	completed := false
	for time.Now().Before(deadline) {
		mResp, err := http.Get(ts.URL + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(mResp.Body)
		mResp.Body.Close()
		if strings.Contains(b.String(), "smort_jobs_completed_total 1") {
			completed = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !completed {
		t.Fatal("timed out waiting for wired local worker job to complete")
	}

	mu.Lock()
	gotComments := append([]string(nil), comments...)
	mu.Unlock()
	if len(gotComments) != 1 || !strings.Contains(gotComments[0], "Always validate bearer tokens in constant time") {
		t.Fatalf("GitHub comments = %v", gotComments)
	}

	// Verify learning persisted and exposed via GET /api/v1/learnings.
	lReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/learnings?repo=smolboon/smort-code-review", nil)
	lReq.Header.Set("Authorization", "Bearer srv-secret")
	lResp, err := http.DefaultClient.Do(lReq)
	if err != nil {
		t.Fatal(err)
	}
	defer lResp.Body.Close()
	if lResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/learnings = %d, want 200", lResp.StatusCode)
	}
	var lBody struct {
		Learnings []struct {
			Rule string `json:"rule"`
		} `json:"learnings"`
	}
	if err := json.NewDecoder(lResp.Body).Decode(&lBody); err != nil {
		t.Fatal(err)
	}
	if len(lBody.Learnings) != 1 || lBody.Learnings[0].Rule != "Always validate bearer tokens in constant time" {
		t.Fatalf("persisted learnings = %+v", lBody.Learnings)
	}

	// Unsupported job kind records failure in metrics cleanly via wired local worker.
	badJobReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", strings.NewReader(`{"owner":"smolboon","repo":"smort-code-review","pr_number":42,"kind":"unsupported_kind"}`))
	badJobReq.Header.Set("Authorization", "Bearer srv-secret")
	badJobResp, err := http.DefaultClient.Do(badJobReq)
	if err != nil {
		t.Fatal(err)
	}
	badJobResp.Body.Close()
	if badJobResp.StatusCode != http.StatusAccepted {
		t.Fatalf("unsupported job dispatch = %d, want 202", badJobResp.StatusCode)
	}

	failed := false
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mResp, err := http.Get(ts.URL + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(mResp.Body)
		mResp.Body.Close()
		if strings.Contains(b.String(), "smort_jobs_failed_total 1") {
			failed = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !failed {
		t.Fatal("timed out waiting for failed job metric increment")
	}

	// Client factory error propagation inside buildServerFromEnv and local worker.
	if _, _, err := buildServerFromEnv(func(k string) string {
		return map[string]string{
			"SMORT_WEBHOOK_SECRET":         "wh-sec",
			"SMORT_GITHUB_APP_ID":          "9",
			"SMORT_GITHUB_APP_PRIVATE_KEY": "bad-pem",
		}[k]
	}); err == nil {
		t.Error("expected buildServerFromEnv to propagate invalid PEM error")
	}
}
