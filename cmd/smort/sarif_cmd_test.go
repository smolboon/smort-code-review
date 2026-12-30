// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/sarif"
)

func TestReviewSarifFlagsParsing(t *testing.T) {
	t.Run("sarif-out with default format", func(t *testing.T) {
		opts, err := parseReviewFlags([]string{"--sarif-out", "reports/smort.sarif"})
		if err != nil {
			t.Fatalf("parseReviewFlags: %v", err)
		}
		if opts.sarifOut != "reports/smort.sarif" {
			t.Errorf("sarifOut = %q, want reports/smort.sarif", opts.sarifOut)
		}
		if opts.outputFormat != "text" {
			t.Errorf("outputFormat = %q, want text", opts.outputFormat)
		}
	})

	t.Run("sarif-out with json and analysis", func(t *testing.T) {
		opts, err := parseReviewFlags([]string{"--format", "json", "--analysis", "--sarif-out", "out.sarif"})
		if err != nil {
			t.Fatalf("parseReviewFlags: %v", err)
		}
		if opts.outputFormat != "json" || !opts.analysis || opts.sarifOut != "out.sarif" {
			t.Errorf("unexpected opts: format=%q analysis=%v sarifOut=%q", opts.outputFormat, opts.analysis, opts.sarifOut)
		}
	})

	t.Run("sarif stdout flag", func(t *testing.T) {
		opts, err := parseReviewFlags([]string{"--sarif"})
		if err != nil {
			t.Fatalf("parseReviewFlags: %v", err)
		}
		if !opts.sarif || opts.outputFormat != "sarif" {
			t.Errorf("sarif=%v outputFormat=%q, want true/sarif", opts.sarif, opts.outputFormat)
		}
	})

	t.Run("sarif flag with format sarif", func(t *testing.T) {
		opts, err := parseReviewFlags([]string{"--sarif", "--format", "sarif"})
		if err != nil {
			t.Fatalf("parseReviewFlags: %v", err)
		}
		if !opts.sarif || opts.outputFormat != "sarif" {
			t.Errorf("unexpected opts: sarif=%v format=%q", opts.sarif, opts.outputFormat)
		}
	})

	errorCases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"sarif with plain", []string{"--sarif", "--plain"}, "--sarif cannot be used together"},
		{"sarif with prompt-only", []string{"--sarif", "--prompt-only"}, "--sarif cannot be used together"},
		{"sarif with format json", []string{"--sarif", "--format", "json"}, "--sarif cannot be combined with --format json"},
		{"sarif with preview", []string{"--sarif", "--preview"}, "--sarif is not supported with --preview"},
		{"sarif-out with preview", []string{"--sarif-out", "a.sarif", "--preview"}, "--sarif-out is not supported with --preview"},
		{"sarif with analysis", []string{"--sarif", "--analysis"}, "--analysis supports only --format text or json"},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseReviewFlags(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("parseReviewFlags(%v) = %v, want error containing %q", tc.args, err, tc.wantErr)
			}
		})
	}
}

func TestEmitSARIFCommentsAndWriteSARIFFile(t *testing.T) {
	comments := []model.LlmComment{
		{
			Path:           "./internal/auth/verify.go",
			StartLine:      18,
			EndLine:        22,
			Severity:       "high",
			Category:       "security",
			Content:        "Signature check skipped on empty header.",
			SuggestionCode: "if sig == \"\" { return ErrInvalidSig }",
		},
	}

	var buf bytes.Buffer
	if err := emitSARIFComments(comments, "2.0.0", &buf); err != nil {
		t.Fatalf("emitSARIFComments: %v", err)
	}
	var log sarif.Log
	if err := json.Unmarshal(buf.Bytes(), &log); err != nil {
		t.Fatalf("invalid SARIF stdout JSON: %v", err)
	}
	if log.Schema != sarif.SchemaURI || log.Version != sarif.Version || len(log.Runs) != 1 {
		t.Fatalf("unexpected SARIF envelope: %+v", log)
	}
	if len(log.Runs[0].Results) != 1 || log.Runs[0].Results[0].RuleID != "smort/security" {
		t.Fatalf("unexpected SARIF results: %+v", log.Runs[0].Results)
	}

	// Write to nested non-existent directory.
	dir := t.TempDir()
	sarifPath := filepath.Join(dir, "nested", "reports", "review.sarif")
	stderr := captureStderr(t, func() {
		if err := writeSARIFFile(sarifPath, comments, "2.0.0"); err != nil {
			t.Fatalf("writeSARIFFile: %v", err)
		}
	})
	if !strings.Contains(stderr, sarifPath) {
		t.Errorf("expected stderr notice with path %q, got %q", sarifPath, stderr)
	}
	fileBytes, err := os.ReadFile(sarifPath)
	if err != nil {
		t.Fatalf("read written sarif file: %v", err)
	}
	if !bytes.Equal(fileBytes, buf.Bytes()) {
		t.Errorf("file SARIF content differs from stdout SARIF emission")
	}

	// Reject directory target.
	if err := writeSARIFFile(dir, comments, "2.0.0"); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("writeSARIFFile(dir) = %v, want directory error", err)
	}
}

func TestReviewE2E_SarifOutAndSarifStdout(t *testing.T) {
	repo, _ := initRepoWithCommit(t, "base")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n\nfunc Run() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	retryTestGit(t, repo, "add", "app.go")
	retryTestGit(t, repo, "commit", "-qm", "add app")

	server := newFakeLLM()
	startFakeLLM(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		server.ServeHTTP(w, r)
	}))

	// 1. --format json alongside --sarif-out writes both JSON stdout and valid SARIF file.
	sarifPath := filepath.Join(t.TempDir(), "ci", "findings.sarif")
	stdout, stderr, err := runReviewCapturingBoth(t, repo, "json", "--effort", "low", "--no-filter", "--sarif-out", sarifPath)
	if err != nil {
		t.Fatalf("review --format json --sarif-out failed: %v\n%s", err, stderr)
	}
	var jsonRes jsonOutput
	if err := json.Unmarshal([]byte(stdout), &jsonRes); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, stdout)
	}
	rawSarif, err := os.ReadFile(sarifPath)
	if err != nil {
		t.Fatalf("read --sarif-out file: %v", err)
	}
	var fileLog sarif.Log
	if err := json.Unmarshal(rawSarif, &fileLog); err != nil {
		t.Fatalf("--sarif-out content is not valid SARIF JSON: %v\n%s", err, rawSarif)
	}
	if fileLog.Version != sarif.Version || fileLog.Schema != sarif.SchemaURI || len(fileLog.Runs) != 1 {
		t.Fatalf("unexpected SARIF log from --sarif-out: %+v", fileLog)
	}

	// 2. --sarif emits SARIF 2.1.0 directly to stdout.
	var sarifStdout string
	var sarifErr error
	sarifStderr := captureStderr(t, func() {
		sarifStdout = captureStdout(t, func() {
			sarifErr = runReview([]string{"--repo", repo, "--from", "HEAD~1", "--to", "HEAD", "--effort", "low", "--no-filter", "--sarif"})
		})
	})
	if sarifErr != nil {
		t.Fatalf("review --sarif failed: %v\n%s", sarifErr, sarifStderr)
	}
	var stdoutLog sarif.Log
	if err := json.Unmarshal([]byte(sarifStdout), &stdoutLog); err != nil {
		t.Fatalf("--sarif stdout is not valid SARIF JSON: %v\n%s", err, sarifStdout)
	}
	if name := stdoutLog.Runs[0].Tool.Driver.Name; name != sarif.DefaultToolName {
		t.Errorf("driver.name = %q, want %q", name, sarif.DefaultToolName)
	}

	// 3. --sarif-out pointing to a directory fails fast before running LLM.
	dirTarget := t.TempDir()
	if err := runReview([]string{"--repo", repo, "--from", "HEAD~1", "--to", "HEAD", "--sarif-out", dirTarget}); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("expected directory error for --sarif-out, got %v", err)
	}
}
