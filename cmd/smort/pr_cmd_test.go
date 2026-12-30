// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

func TestPRWalkthroughAndPublishCommands(t *testing.T) {
	dir := t.TempDir()
	resultPath := filepath.Join(dir, "review.json")
	rawJSON := `{
  "comments": [
    {"path": "cmd/app/main.go", "start_line": 12, "end_line": 14, "severity": "high", "category": "bug", "content": "Unchecked nil pointer.", "suggestion_code": "if x != nil { x.Run() }"},
    {"path": "internal/util/fmt.go", "start_line": 5, "end_line": 5, "severity": "low", "category": "style", "content": "Rename variable."}
  ],
  "analysis": "Adds nil guard and updates formatter.",
  "manifest": {
    "input": {"resolved_head": "abcdef1234567890abcdef1234567890abcdef12"},
    "coverage": {
      "selected": [
        {"path": "cmd/app/main.go"},
        {"path": "internal/util/fmt.go"}
      ]
    }
  }
}`
	if err := os.WriteFile(resultPath, []byte(rawJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Render walkthrough to file.
	outFile := filepath.Join(dir, "walkthrough.md")
	if err := runPRWalkthrough(prPublishOptions{
		repoDir:    dir,
		resultPath: resultPath,
		title:      "feat: guard nil pointer in app main",
		body:       "Adds nil check before calling Run(). Fixes #99.",
		outputPath: outFile,
	}); err != nil {
		t.Fatalf("runPRWalkthrough: %v", err)
	}
	mdBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdBytes)
	for _, want := range []string{
		prrender.SummaryMarker,
		"Adds nil guard and updates formatter.",
		"```mermaid",
		"🧹 Nitpick comments (1)",
		"Pre-Merge Checks",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("walkthrough missing %q:\n%s", want, md)
		}
	}

	// Publish against mock GitHub server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls/42/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.ReviewComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/pulls/42/reviews"):
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/issues/42/comments"):
			_ = json.NewEncoder(w).Encode([]githubpub.IssueComment{})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/issues/42/comments"):
			_ = json.NewEncoder(w).Encode(githubpub.IssueComment{ID: 2, HTMLURL: "https://github.com/smolboon/repo/pull/42#issuecomment-2"})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/check-runs"):
			_ = json.NewEncoder(w).Encode(githubpub.CheckRunResponse{ID: 3, HTMLURL: "https://github.com/smolboon/repo/runs/3"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := runPRPublish(context.Background(), prPublishOptions{
		repoDir:         dir,
		repoSlug:        "smolboon/repo",
		prNumber:        42,
		resultPath:      resultPath,
		title:           "feat: guard nil pointer in app main",
		body:            "Adds nil check before calling Run(). Fixes #99.",
		token:           "test-token",
		apiBaseURL:      srv.URL,
		graphqlURL:      srv.URL + "/graphql",
		publishCheckRun: true,
	}); err != nil {
		t.Fatalf("runPRPublish: %v", err)
	}

	// Input validation errors.
	if err := runPRPublish(context.Background(), prPublishOptions{repoSlug: "invalid"}); err == nil {
		t.Error("expected invalid repo-slug error")
	}
	if err := runPRPublish(context.Background(), prPublishOptions{repoSlug: "a/b", prNumber: 0}); err == nil {
		t.Error("expected invalid pr number error")
	}
	t.Setenv("GITHUB_TOKEN", "")
	if err := runPRPublish(context.Background(), prPublishOptions{repoSlug: "a/b", prNumber: 1}); err == nil {
		t.Error("expected missing token error")
	}
	if _, err := loadReviewResultJSON(""); err == nil {
		t.Error("expected missing --result error")
	}
}

func TestPRDescribeCommand(t *testing.T) {
	repo := initTestGitRepo(t)
	gitCommitFile(t, repo, "README.md", "# Demo\n", "chore: initial commit")
	baseSHAOut, err := runGitCmdStdout(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse base: %v", err)
	}
	baseSHA := strings.TrimSpace(string(baseSHAOut))

	// Create a feature branch off the initial commit so merge-base auto-detection
	// and explicit --from/--to both get exercised.
	gitIn(t, repo, "checkout", "-qb", "feature/sarif-pipeline")

	if err := os.MkdirAll(filepath.Join(repo, "internal", "sarif"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "cmd", "smort"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitCommitFile(t, repo, "internal/sarif/emitter.go", "package sarif\n\nfunc Emit() string { return \"ok\" }\n",
		"feat(sarif): add SARIF 2.1.0 emitter\n\nImplements Code Scanning output.\nFixes #42")
	gitCommitFile(t, repo, "cmd/smort/review_test.go", "package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
		"test(cli): cover SARIF flag emission\n\nCloses #99\nFixes #42")

	// 1. JSON output with explicit --from/--to.
	var jsonBuf bytes.Buffer
	if err := runPRDescribe(prDescribeOptions{
		repoDir:    repo,
		fromRef:    baseSHA,
		toRef:      "HEAD",
		jsonOutput: true,
	}, &jsonBuf); err != nil {
		t.Fatalf("runPRDescribe json: %v", err)
	}
	var desc PRDescription
	if err := json.Unmarshal(jsonBuf.Bytes(), &desc); err != nil {
		t.Fatalf("unmarshal PRDescription: %v\n%s", err, jsonBuf.String())
	}
	if desc.ChangeType != "feat" {
		t.Errorf("change_type = %q, want feat", desc.ChangeType)
	}
	if desc.Title != "feat(sarif): add SARIF 2.1.0 emitter" {
		t.Errorf("title = %q, want feat(sarif): add SARIF 2.1.0 emitter", desc.Title)
	}
	if len(desc.LinkedIssues) != 2 || desc.LinkedIssues[0] != "Fixes #42" || desc.LinkedIssues[1] != "Closes #99" {
		t.Errorf("linked_issues = %v, want [Fixes #42 Closes #99]", desc.LinkedIssues)
	}
	if len(desc.Files) != 2 {
		t.Fatalf("files len = %d, want 2: %+v", len(desc.Files), desc.Files)
	}
	if len(desc.Checklist) == 0 {
		t.Error("expected non-empty checklist")
	}
	for _, want := range []string{
		"## Summary",
		"### Directory Hotspots",
		"`internal/sarif`",
		"## Key Changes",
		"| `internal/sarif/emitter.go` | added |",
		"## Linked Issues",
		"- Fixes #42",
		"- Closes #99",
		"## Testing / Review Checklist",
		"- [ ] ",
	} {
		if !strings.Contains(desc.Markdown, want) {
			t.Errorf("markdown missing %q:\n%s", want, desc.Markdown)
		}
	}

	// 2. Markdown written to --out file with --title override and auto-detected base ref.
	outFile := filepath.Join(t.TempDir(), "nested", "pr-body.md")
	if err := runPRDescribe(prDescribeOptions{
		repoDir: repo,
		title:   "fix: override PR title Resolves #7",
		outPath: outFile,
	}, nil); err != nil {
		t.Fatalf("runPRDescribe markdown --out: %v", err)
	}
	rawMD, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read --out file: %v", err)
	}
	md := string(rawMD)
	if !strings.Contains(md, "# fix: override PR title Resolves #7") {
		t.Errorf("markdown missing overridden title:\n%s", md)
	}
	if !strings.Contains(md, "**Type:** `fix`") {
		t.Errorf("markdown missing inferred fix type from title:\n%s", md)
	}
	if !strings.Contains(md, "- Resolves #7") || !strings.Contains(md, "- Fixes #42") {
		t.Errorf("markdown missing linked issues:\n%s", md)
	}

	// 3. Rename + delete + non-conventional commit inference + validation errors.
	gitIn(t, repo, "mv", "internal/sarif/emitter.go", "internal/sarif/report.go")
	gitIn(t, repo, "rm", "README.md")
	gitIn(t, repo, "commit", "-qm", "Refactor SARIF file layout")

	var renameBuf bytes.Buffer
	if err := runPRDescribe(prDescribeOptions{
		repoDir:    repo,
		fromRef:    "HEAD~1",
		toRef:      "HEAD",
		jsonOutput: true,
	}, &renameBuf); err != nil {
		t.Fatalf("runPRDescribe rename: %v", err)
	}
	var renameDesc PRDescription
	if err := json.Unmarshal(renameBuf.Bytes(), &renameDesc); err != nil {
		t.Fatalf("unmarshal renameDesc: %v", err)
	}
	if renameDesc.ChangeType != "refactor" {
		t.Errorf("rename change_type = %q, want refactor", renameDesc.ChangeType)
	}
	if !strings.HasPrefix(renameDesc.Title, "refactor: ") {
		t.Errorf("rename title = %q, want refactor: prefix", renameDesc.Title)
	}
	if !strings.Contains(renameDesc.Markdown, "`internal/sarif/emitter.go` -> `internal/sarif/report.go`") {
		t.Errorf("markdown missing rename arrow:\n%s", renameDesc.Markdown)
	}

	// Single-commit repo fallback (no HEAD~1).
	singleRepo := initTestGitRepo(t)
	if err := os.MkdirAll(filepath.Join(singleRepo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitCommitFile(t, singleRepo, "docs/guide.md", "# Guide\n", "Update guide")
	var singleBuf bytes.Buffer
	if err := runPRDescribe(prDescribeOptions{repoDir: singleRepo, jsonOutput: true}, &singleBuf); err != nil {
		t.Fatalf("runPRDescribe single commit: %v", err)
	}
	var singleDesc PRDescription
	if err := json.Unmarshal(singleBuf.Bytes(), &singleDesc); err != nil {
		t.Fatalf("unmarshal singleDesc: %v", err)
	}
	if singleDesc.ChangeType != "docs" || len(singleDesc.Files) != 1 {
		t.Errorf("single commit desc unexpected: type=%q files=%+v", singleDesc.ChangeType, singleDesc.Files)
	}
	if !strings.Contains(singleDesc.Markdown, "_No linked issues detected._") {
		t.Errorf("expected no-linked-issues placeholder in markdown:\n%s", singleDesc.Markdown)
	}

	// Verify Cobra flag wiring on `smort pr describe`.
	for _, flagName := range []string{"repo", "from", "to", "title", "json", "out"} {
		if prDescribeCmd.Flags().Lookup(flagName) == nil {
			t.Errorf("pr describe missing expected flag --%s", flagName)
		}
	}

	// Reject option injection and directory --out.
	if err := runPRDescribe(prDescribeOptions{repoDir: repo, fromRef: "--exec=bad"}, &bytes.Buffer{}); err == nil {
		t.Error("expected error for option-like --from ref")
	}
	if err := runPRDescribe(prDescribeOptions{repoDir: repo, toRef: "nonexistent-ref-xyz"}, &bytes.Buffer{}); err == nil {
		t.Error("expected error for invalid --to ref")
	}
	if err := runPRDescribe(prDescribeOptions{repoDir: repo, outPath: t.TempDir()}, &bytes.Buffer{}); err == nil {
		t.Error("expected error for directory --out")
	}
}

func TestPRDescribeInferenceHelpers(t *testing.T) {
	// Conventional prefix & keyword & file-based category inference.
	typeCases := []struct {
		name    string
		title   string
		commits []prCommit
		files   []PRDescribeFile
		want    string
	}{
		{"title override docs", "docs: update guide", nil, nil, "docs"},
		{"commit chore", "", []prCommit{{Subject: "ci: bump runner"}}, nil, "chore"},
		{"commit perf->refactor", "", []prCommit{{Subject: "perf(cache): avoid alloc"}}, nil, "refactor"},
		{"keyword fix", "", []prCommit{{Subject: "Resolve crash on nil input"}}, nil, "fix"},
		{"keyword feat", "", []prCommit{{Subject: "Support custom webhook retries"}}, nil, "feat"},
		{"keyword docs", "", []prCommit{{Subject: "Update readme examples"}}, nil, "docs"},
		{"keyword test", "", []prCommit{{Subject: "Add unit test cases"}}, nil, "feat"},
		{"keyword test only", "", []prCommit{{Subject: "Expand spec assertions"}}, nil, "test"},
		{"files all docs", "", []prCommit{{Subject: "misc update"}}, []PRDescribeFile{{Path: "docs/api.md", Status: "modified"}}, "docs"},
		{"files all tests", "", []prCommit{{Subject: "misc update"}}, []PRDescribeFile{{Path: "pkg/a_test.go", Status: "modified"}}, "test"},
		{"files all config", "", []prCommit{{Subject: "misc update"}}, []PRDescribeFile{{Path: ".github/workflows/ci.yml", Status: "modified"}}, "chore"},
		{"files mostly added", "", []prCommit{{Subject: "misc update"}}, []PRDescribeFile{{Path: "pkg/new.go", Status: "added"}}, "feat"},
		{"files fallback chore", "", nil, []PRDescribeFile{{Path: "pkg/old.go", Status: "modified"}}, "chore"},
	}
	for _, tc := range typeCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := inferPRChangeType(tc.title, tc.commits, tc.files); got != tc.want {
				t.Errorf("inferPRChangeType = %q, want %q", got, tc.want)
			}
		})
	}

	// Status mapping.
	for code, want := range map[string]string{
		"A": "added", "D": "deleted", "R100": "renamed", "C95": "copied", "M": "modified",
	} {
		if got := mapGitStatusCode(code); got != want {
			t.Errorf("mapGitStatusCode(%q) = %q, want %q", code, got, want)
		}
	}

	// Title inference edge cases (merge commit fallback, empty commits with hotspot/root).
	if got := inferPRTitle("", "chore", []prCommit{{Subject: "Merge branch 'main'"}}, nil); got != "chore: merge branch 'main'" {
		t.Errorf("merge commit title = %q", got)
	}
	if got := inferPRTitle("", "feat", nil, []dirHotspot{{Dir: "internal/sarif"}}); got != "feat: update internal/sarif" {
		t.Errorf("hotspot fallback title = %q", got)
	}
	if got := inferPRTitle("", "chore", nil, nil); got != "chore: update repository" {
		t.Errorf("empty fallback title = %q", got)
	}
	if got := lowerFirstASCII(""); got != "" {
		t.Errorf("lowerFirstASCII empty = %q", got)
	}
	if got := lowerFirstASCII("SARIF output"); got != "SARIF output" {
		t.Errorf("lowerFirstASCII acronym = %q, want unchanged", got)
	}

	// Hotspots and binary/empty markdown rendering.
	hotspots := computeDirHotspots([]PRDescribeFile{
		{Path: "README.md", Status: "modified", Additions: 2, Deletions: 2},
		{Path: "internal/sarif/sub/a.go", Status: "added", Additions: 2, Deletions: 0},
		{Path: "internal/sarif/sub/b.go", Status: "added", Additions: 2, Deletions: 0},
		{Path: "cmd/smort/b.go", Status: "added", Additions: 4, Deletions: 0},
		{Path: "assets/logo.png", Status: "added", Binary: true},
	})
	if len(hotspots) != 4 || hotspots[0].Dir != "internal/sarif" || hotspots[1].Dir != "." || hotspots[2].Dir != "cmd/smort" {
		t.Errorf("unexpected hotspots order: %+v", hotspots)
	}
	emptyMD := renderPRDescriptionMarkdown(PRDescription{
		Title:      "chore: empty",
		Summary:    "No changes.",
		ChangeType: "chore",
		Checklist:  []string{"Check"},
	}, "HEAD~1..HEAD", nil, nil)
	if !strings.Contains(emptyMD, "_No file changes detected in range._") {
		t.Errorf("expected empty files placeholder:\n%s", emptyMD)
	}
	binMD := renderPRDescriptionMarkdown(PRDescription{
		Title:      "chore: add asset",
		Summary:    "Adds binary asset.",
		ChangeType: "chore",
		Files:      []PRDescribeFile{{Path: "assets/logo.png", Status: "added", Binary: true}},
		Checklist:  []string{"Check"},
	}, "HEAD~1..HEAD", nil, nil)
	if !strings.Contains(binMD, "`binary`") {
		t.Errorf("expected binary badge in markdown:\n%s", binMD)
	}
}
