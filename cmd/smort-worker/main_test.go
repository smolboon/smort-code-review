// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	j3, err := loadJob("", "", strings.NewReader(raw))
	if err != nil || j3.Owner != "smolboon" {
		t.Fatalf("loadJob stdin = (%+v, %v)", j3, err)
	}
	if _, err := loadJob("", `{"id":"bad"}`, nil); err == nil {
		t.Error("expected missing owner/repo/pr error")
	}
	if _, err := loadJob("", "", nil); err == nil {
		t.Error("expected missing source error")
	}
	if _, err := loadJob("", "not-json", nil); err == nil {
		t.Error("expected invalid json error")
	}
}
