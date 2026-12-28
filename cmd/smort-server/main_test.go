// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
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
