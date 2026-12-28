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

	"github.com/smolboon/smort-code-review/internal/chat"
	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

type workerDeps struct {
	GitHubClient *githubpub.Client
	LLMClient    llm.LLMClient
	Model        string
	Learnings    *knowledge.Store
}

func main() {
	var jobFile string
	flag.StringVar(&jobFile, "job-file", "", "path to JSON job file (defaults to SMORT_JOB_JSON or stdin)")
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
	var modelName string
	if ep, epErr := llm.ResolveEndpointWithOptions("", llm.ResolveOptions{Context: context.Background()}); epErr == nil {
		llmClient = llm.NewLLMClient(ep, nil, nil)
		modelName = ep.Model
	}

	learningsStore, _ := knowledge.OpenDefault()
	if err := executeJob(context.Background(), job, workerDeps{
		GitHubClient: ghClient,
		LLMClient:    llmClient,
		Model:        modelName,
		Learnings:    learningsStore,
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

func executeJob(ctx context.Context, job controlplane.Job, deps workerDeps) error {
	if deps.GitHubClient == nil {
		return fmt.Errorf("GitHub client is required")
	}

	switch job.Kind {
	case controlplane.JobResolve:
		return handleResolveJob(ctx, job, deps.GitHubClient)
	case controlplane.JobRemember:
		rule := strings.TrimSpace(job.Prompt)
		if rule == "" {
			_, err := deps.GitHubClient.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber,
				"Usage: `@smort remember <convention or rule>` to store a team learning for future reviews.")
			return err
		}
		if deps.Learnings != nil {
			_, _ = deps.Learnings.Add(knowledge.Learning{
				Scope:  knowledge.ScopeRepo,
				Repo:   job.Owner + "/" + job.Repo,
				Rule:   rule,
				Source: "remember_cmd",
			})
		}
		_, err := deps.GitHubClient.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber,
			fmt.Sprintf("🧠 **Learning recorded for `%s/%s`:**\n\n> %s", job.Owner, job.Repo, rule))
		return err
	case controlplane.JobChat:
		res, err := chat.Respond(ctx, deps.LLMClient, chat.ChatRequest{
			Model:    deps.Model,
			PRTitle:  job.PRTitle,
			PRBody:   job.PRBody,
			FilePath: job.CommentPath,
			DiffHunk: job.DiffHunk,
			Question: job.Prompt,
		})
		if err != nil {
			return err
		}
		if res.ExtractedLearning != nil && deps.Learnings != nil {
			_, _ = deps.Learnings.Add(knowledge.Learning{
				Scope:    res.ExtractedLearning.Scope,
				Repo:     job.Owner + "/" + job.Repo,
				PathGlob: res.ExtractedLearning.PathGlob,
				Rule:     res.ExtractedLearning.Rule,
				Source:   "pr_reply",
			})
		}
		_, err = deps.GitHubClient.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber, res.Reply)
		return err
	case controlplane.JobGenerateDocstrings, controlplane.JobGenerateUnitTests:
		kind := chat.TouchDocstrings
		if job.Kind == controlplane.JobGenerateUnitTests {
			kind = chat.TouchUnitTests
		}
		snippet := chat.ChangedFileSnippet{Path: job.CommentPath, Diff: job.DiffHunk}
		if snippet.Path == "" {
			snippet.Path = "pull-request.diff"
		}
		res, err := chat.GenerateFinishingTouch(ctx, deps.LLMClient, chat.FinishingTouchRequest{
			Model:   deps.Model,
			Kind:    kind,
			PRTitle: job.PRTitle,
			Files:   []chat.ChangedFileSnippet{snippet},
		})
		if err != nil {
			return err
		}
		_, err = deps.GitHubClient.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber, res.Markdown)
		return err
	case controlplane.JobReview, controlplane.JobFullReview, controlplane.JobSummary, controlplane.JobGenerateDiagram:
		_, err := githubpub.PublishReview(ctx, deps.GitHubClient, githubpub.PublishRequest{
			Owner:    job.Owner,
			Repo:     job.Repo,
			PRNumber: job.PRNumber,
			HeadSHA:  job.HeadSHA,
			PR: prrender.PRMetadata{
				Title:      job.PRTitle,
				Body:       job.PRBody,
				HeadSHA:    job.HeadSHA,
				BaseBranch: job.BaseRef,
			},
			PublishCheckRun: job.HeadSHA != "",
		})
		if err != nil {
			return err
		}
		if job.CheckRunID > 0 {
			_, _ = deps.GitHubClient.UpdateCheckRun(ctx, job.Owner, job.Repo, job.CheckRunID, githubpub.CheckRunRequest{
				Status:     "completed",
				Conclusion: "success",
				Output: &githubpub.CheckRunOutput{
					Title:   "Smort review completed",
					Summary: fmt.Sprintf("Completed `%s` job `%s` for PR #%d.", job.Kind, job.ID, job.PRNumber),
				},
			})
		}
		return nil
	default:
		return fmt.Errorf("unsupported job kind %q", job.Kind)
	}
}

func handleResolveJob(ctx context.Context, job controlplane.Job, client *githubpub.Client) error {
	threads, err := client.ListReviewThreads(ctx, job.Owner, job.Repo, job.PRNumber)
	if err != nil {
		return err
	}
	resolved := 0
	for _, th := range threads {
		if th.IsResolved || !strings.Contains(th.RootBody, prrender.CommentMarkerPrefix) {
			continue
		}
		if err := client.ResolveReviewThread(ctx, th.ID); err == nil {
			resolved++
		}
	}
	_, err = client.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber,
		fmt.Sprintf("✅ Resolved **%d** open Smort review thread(s).", resolved))
	return err
}
