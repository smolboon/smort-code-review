// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigInitAndValidateLifecycle(t *testing.T) {
	repo := t.TempDir()

	// Validate fails cleanly before init.
	if err := runConfigValidate("", repo); err == nil || !strings.Contains(err.Error(), "no .smort.yaml") {
		t.Fatalf("expected missing config error, got %v", err)
	}

	// Init creates .smort.yaml.
	if err := runConfigInit(repo, false); err != nil {
		t.Fatalf("runConfigInit: %v", err)
	}
	cfgPath := filepath.Join(repo, ".smort.yaml")
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected %s to exist: %v", cfgPath, err)
	}

	// Second init without --force fails.
	if err := runConfigInit(repo, false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected already exists error, got %v", err)
	}

	// Init with --force succeeds.
	if err := runConfigInit(repo, true); err != nil {
		t.Fatalf("runConfigInit --force: %v", err)
	}

	// Validate by repo dir and by explicit path both pass.
	if err := runConfigValidate("", repo); err != nil {
		t.Fatalf("runConfigValidate(repo): %v", err)
	}
	if err := runConfigValidate(cfgPath, ""); err != nil {
		t.Fatalf("runConfigValidate(explicit): %v", err)
	}

	// Invalid file fails validation.
	badPath := filepath.Join(repo, "bad.yaml")
	if err := os.WriteFile(badPath, []byte("reviews:\n  profile: invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runConfigValidate(badPath, ""); err == nil || !strings.Contains(err.Error(), "reviews.profile") {
		t.Fatalf("expected validation failure, got %v", err)
	}
}

func TestValidateReviewOptionsProfile(t *testing.T) {
	opts := reviewOptions{outputFormat: "text", audience: "human", profile: "CHILL"}
	if err := validateReviewOptions(&opts); err != nil {
		t.Fatalf("validateReviewOptions chill: %v", err)
	}
	if opts.profile != "chill" {
		t.Errorf("normalized profile = %q, want chill", opts.profile)
	}

	bad := reviewOptions{outputFormat: "text", audience: "human", profile: "turbo"}
	if err := validateReviewOptions(&bad); err == nil || !strings.Contains(err.Error(), "invalid --profile") {
		t.Fatalf("expected invalid --profile error, got %v", err)
	}
}
