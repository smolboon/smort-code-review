// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Command smort-worker executes a single ephemeral PR review, @smort chat reply,
// Finishing Touch, or thread-resolution job dispatched by smort-server or Vercel.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/worker"
)

func main() {
	var jobFile string
	var repoDir string
	flag.StringVar(&jobFile, "job-file", "", "path to JSON job file (defaults to SMORT_JOB_JSON or stdin)")
	flag.StringVar(&repoDir, "repo-dir", "", "optional pre-checked-out repository path (skips git clone when set)")
	flag.Parse()

	job, err := loadJob(jobFile, os.Getenv("SMORT_JOB_JSON"), os.Stdin)
	if err != nil {
		log.Fatalf("smort-worker load job: %v", err)
	}

	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		log.Fatalf("smort-worker: GITHUB_TOKEN is required")
	}
	ghClient := githubpub.NewClient(token)
	if base := strings.TrimSpace(os.Getenv("SMORT_GITHUB_API_URL")); base != "" {
		ghClient.BaseURL = base
	}
	if gql := strings.TrimSpace(os.Getenv("SMORT_GITHUB_GRAPHQL_URL")); gql != "" {
		ghClient.GraphQLURL = gql
	}

	var llmClient llm.LLMClient
	var modelName, providerName string
	if ep, epErr := llm.ResolveEndpointWithOptions("", llm.ResolveOptions{Context: context.Background()}); epErr == nil {
		llmClient = llm.NewLLMClient(ep, nil, nil)
		modelName = ep.Model
		providerName = ep.Provider
	}

	cloneURL := strings.TrimSpace(os.Getenv("SMORT_CLONE_URL"))
	if cloneURL == "" {
		cloneURL = fmt.Sprintf("https://github.com/%s/%s.git", job.Owner, job.Repo)
	}
	learningsStore, _ := knowledge.OpenDefault()

	if err := worker.Execute(context.Background(), job, worker.Deps{
		GitHubClient: ghClient,
		LLMClient:    llmClient,
		Model:        modelName,
		Provider:     providerName,
		Learnings:    learningsStore,
		RepoDir:      repoDir,
		CloneURL:     cloneURL,
		GitToken:     token,
	}); err != nil {
		log.Fatalf("smort-worker job %s (%s) failed: %v", job.ID, job.Kind, err)
	}
}

func loadJob(jobFile, envJSON string, stdin io.Reader) (controlplane.Job, error) {
	var raw []byte
	var err error
	switch {
	case strings.TrimSpace(jobFile) != "":
		raw, err = os.ReadFile(jobFile)
	case strings.TrimSpace(envJSON) != "":
		raw = []byte(envJSON)
	case stdin != nil:
		raw, err = io.ReadAll(io.LimitReader(stdin, 2*1024*1024))
	default:
		return controlplane.Job{}, fmt.Errorf("provide --job-file, SMORT_JOB_JSON, or stdin")
	}
	if err != nil {
		return controlplane.Job{}, fmt.Errorf("read job payload: %w", err)
	}
	var job controlplane.Job
	if err := json.Unmarshal(raw, &job); err != nil {
		return controlplane.Job{}, fmt.Errorf("parse job JSON: %w", err)
	}
	if job.Owner == "" || job.Repo == "" || job.PRNumber <= 0 {
		return controlplane.Job{}, fmt.Errorf("job requires owner, repo, and pr_number")
	}
	return job, nil
}
