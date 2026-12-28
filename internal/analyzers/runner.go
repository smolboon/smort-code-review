// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package analyzers

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
)

const (
	defaultAnalyzerTimeout = 60 * time.Second
	defaultMaxConcurrency  = 4
)

// Runner coordinates parallel static analyzer execution with bounded
// concurrency, per-analyzer timeouts, and changed-file scoping.
type Runner struct {
	Analyzers      []Analyzer
	LookPath       LookPathFunc
	Exec           ExecFunc
	Timeout        time.Duration
	MaxConcurrency int
}

// NewDefaultRunner builds a Runner wired with all built-in analyzers and OS exec.
func NewDefaultRunner() *Runner {
	return &Runner{
		Analyzers:      DefaultAnalyzers(),
		LookPath:       exec.LookPath,
		Exec:           DefaultExec,
		Timeout:        defaultAnalyzerTimeout,
		MaxConcurrency: defaultMaxConcurrency,
	}
}

// Run executes all enabled, available analyzers matching changedFiles and
// returns a deterministic, deduplicated Report filtered strictly to changedFiles.
func (r *Runner) Run(ctx context.Context, repoDir string, changedFiles []string, cfg smortyaml.ToolsConfig) Report {
	if r == nil || repoDir == "" || len(changedFiles) == 0 {
		return Report{}
	}

	lookPath := r.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	execFn := r.Exec
	if execFn == nil {
		execFn = DefaultExec
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = defaultAnalyzerTimeout
	}
	concurrency := r.MaxConcurrency
	if concurrency <= 0 {
		concurrency = defaultMaxConcurrency
	}

	normalizedFiles := make([]string, 0, len(changedFiles))
	changedSet := make(map[string]struct{}, len(changedFiles))
	for _, f := range changedFiles {
		norm := NormalizePath(repoDir, f)
		if norm == "" {
			continue
		}
		if _, dup := changedSet[norm]; dup {
			continue
		}
		changedSet[norm] = struct{}{}
		normalizedFiles = append(normalizedFiles, norm)
	}
	if len(normalizedFiles) == 0 {
		return Report{}
	}
	slices.Sort(normalizedFiles)

	analyzers := r.Analyzers
	if len(analyzers) == 0 {
		analyzers = DefaultAnalyzers()
	}

	statuses := make([]AnalyzerStatus, len(analyzers))
	perAnalyzerFindings := make([][]Finding, len(analyzers))

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for i, analyzer := range analyzers {
		name := analyzer.Name()
		if !cfg.ToolEnabled(name) {
			statuses[i] = AnalyzerStatus{Name: name, State: "skipped", Reason: "disabled in .smort.yaml"}
			continue
		}
		matched := analyzer.MatchesFiles(normalizedFiles)
		if len(matched) == 0 {
			statuses[i] = AnalyzerStatus{Name: name, State: "skipped", Reason: "no matching changed files"}
			continue
		}
		bin, ok := analyzer.Detect(lookPath)
		if !ok {
			statuses[i] = AnalyzerStatus{Name: name, State: "skipped", Reason: "binary not found in PATH"}
			continue
		}

		wg.Add(1)
		go func(idx int, a Analyzer, binary string, targets []string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				statuses[idx] = AnalyzerStatus{Name: a.Name(), State: "failed", Reason: ctx.Err().Error()}
				return
			}
			defer func() { <-sem }()

			runCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			start := time.Now()
			findings, err := a.Run(runCtx, RunRequest{
				RepoDir:      repoDir,
				ChangedFiles: targets,
				Binary:       binary,
				Config:       cfg,
				Exec:         execFn,
			})
			elapsedMs := time.Since(start).Milliseconds()
			if err != nil {
				statuses[idx] = AnalyzerStatus{
					Name:       a.Name(),
					State:      "failed",
					DurationMs: elapsedMs,
					Reason:     strings.TrimSpace(err.Error()),
				}
				return
			}

			// Scope strictly to the changed files so repo-wide scanners never
			// pollute the review with pre-existing diagnostics in untouched files.
			scoped := make([]Finding, 0, len(findings))
			for _, f := range findings {
				p := filepath.ToSlash(f.Path)
				if _, ok := changedSet[p]; !ok {
					continue
				}
				f.Path = p
				scoped = append(scoped, f)
			}
			perAnalyzerFindings[idx] = scoped
			statuses[idx] = AnalyzerStatus{
				Name:          a.Name(),
				State:         "ran",
				FindingsCount: len(scoped),
				DurationMs:    elapsedMs,
			}
		}(i, analyzer, bin, matched)
	}

	wg.Wait()

	var allFindings []Finding
	for _, list := range perAnalyzerFindings {
		allFindings = append(allFindings, list...)
	}
	return Report{
		Findings: sortAndDedupeFindings(allFindings),
		Statuses: statuses,
	}
}
