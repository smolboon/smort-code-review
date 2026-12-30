// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package worker

import (
	"context"
	"fmt"
	"strings"

	"github.com/smolboon/smort-code-review/internal/agent"
	"github.com/smolboon/smort-code-review/internal/analyzers"
	"github.com/smolboon/smort-code-review/internal/chat"
	"github.com/smolboon/smort-code-review/internal/config/guidelines"
	"github.com/smolboon/smort-code-review/internal/config/rules"
	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/config/template"
	"github.com/smolboon/smort-code-review/internal/config/toolsconfig"
	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/gitcmd"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/prrender"
	"github.com/smolboon/smort-code-review/internal/tool"
)

// Deps supplies external integrations for executing a worker job.
type Deps struct {
	GitHubClient   *githubpub.Client
	LLMClient      llm.LLMClient
	Model          string
	Provider       string
	Learnings      *knowledge.Store
	AnalyzerRunner *analyzers.Runner
	// RepoDir optionally points to an already checked-out repository (e.g., on
	// a GitHub Actions runner or in tests). When empty on a review job, the
	// worker performs an ephemeral blobless checkout if CloneURL + HeadSHA are set.
	RepoDir  string
	CloneURL string
	GitToken string
}

// Execute runs a single controlplane.Job end-to-end and publishes its results to GitHub.
func Execute(ctx context.Context, job controlplane.Job, deps Deps) error {
	if deps.GitHubClient == nil {
		return fmt.Errorf("GitHub client is required")
	}

	switch job.Kind {
	case controlplane.JobResolve:
		return runResolve(ctx, job, deps.GitHubClient)
	case controlplane.JobRemember:
		return runRemember(ctx, job, deps)
	case controlplane.JobChat:
		return runChat(ctx, job, deps)
	case controlplane.JobDescribe:
		return runDescribe(ctx, job, deps)
	case controlplane.JobGenerateDocstrings, controlplane.JobGenerateUnitTests:
		return runFinishingTouch(ctx, job, deps)
	case controlplane.JobReview, controlplane.JobFullReview, controlplane.JobSummary, controlplane.JobGenerateDiagram:
		return runReviewOrSummary(ctx, job, deps)
	default:
		return fmt.Errorf("unsupported job kind %q", job.Kind)
	}
}

func runResolve(ctx context.Context, job controlplane.Job, client *githubpub.Client) error {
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

func runRemember(ctx context.Context, job controlplane.Job, deps Deps) error {
	rule := strings.TrimSpace(job.Prompt)
	if rule == "" {
		_, err := deps.GitHubClient.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber,
			"Usage: `@smort remember <convention or rule>` to store a team learning for future reviews.")
		return err
	}
	if deps.Learnings != nil {
		_, _ = deps.Learnings.Add(knowledge.Learning{
			Scope:    knowledge.ScopeRepo,
			Repo:     job.Owner + "/" + job.Repo,
			PathGlob: job.CommentPath,
			Rule:     rule,
			Source:   "remember_cmd",
		})
	}
	reply := fmt.Sprintf("🧠 **Learning recorded for `%s/%s`:**\n\n> %s", job.Owner, job.Repo, rule)
	return postReply(ctx, deps.GitHubClient, job, reply)
}

func runChat(ctx context.Context, job controlplane.Job, deps Deps) error {
	// Acknowledge immediately with an eyes reaction (best effort).
	if job.CommentID > 0 {
		if job.CommentPath != "" {
			_ = deps.GitHubClient.AddReviewCommentReaction(ctx, job.Owner, job.Repo, job.CommentID, "eyes")
		} else {
			_ = deps.GitHubClient.AddIssueCommentReaction(ctx, job.Owner, job.Repo, job.CommentID, "eyes")
		}
	}

	var changedFiles []string
	if prFiles, err := deps.GitHubClient.ListPullRequestFiles(ctx, job.Owner, job.Repo, job.PRNumber); err == nil {
		for _, f := range prFiles {
			changedFiles = append(changedFiles, f.Filename)
		}
	}

	var tone, guideText string
	if deps.RepoDir != "" {
		if cfg, _, err := smortyaml.LoadRepo(deps.RepoDir, false); err == nil && cfg != nil {
			tone = cfg.ToneInstructions
		}
		if gs, err := guidelines.Discover(deps.RepoDir, guidelines.Options{Enabled: true, AutoDetect: true}); err == nil {
			guideText = gs.FormatForPaths([]string{job.CommentPath})
		}
	}

	res, err := chat.Respond(ctx, deps.LLMClient, chat.ChatRequest{
		Model:          deps.Model,
		PRTitle:        job.PRTitle,
		PRBody:         job.PRBody,
		FilePath:       job.CommentPath,
		DiffHunk:       job.DiffHunk,
		ChangedFiles:   changedFiles,
		Question:       job.Prompt,
		ToneGuidance:   tone,
		GuidelinesText: guideText,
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
	return postReply(ctx, deps.GitHubClient, job, res.Reply)
}

func runFinishingTouch(ctx context.Context, job controlplane.Job, deps Deps) error {
	kind := chat.TouchDocstrings
	if job.Kind == controlplane.JobGenerateUnitTests {
		kind = chat.TouchUnitTests
	}

	var snippets []chat.ChangedFileSnippet
	if prFiles, err := deps.GitHubClient.ListPullRequestFiles(ctx, job.Owner, job.Repo, job.PRNumber); err == nil {
		for _, f := range prFiles {
			if strings.TrimSpace(f.Patch) == "" {
				continue
			}
			snippets = append(snippets, chat.ChangedFileSnippet{
				Path: f.Filename,
				Diff: f.Patch,
			})
		}
	}
	if len(snippets) == 0 && strings.TrimSpace(job.DiffHunk) != "" {
		path := job.CommentPath
		if path == "" {
			path = "pull-request.diff"
		}
		snippets = append(snippets, chat.ChangedFileSnippet{Path: path, Diff: job.DiffHunk})
	}
	if len(snippets) == 0 {
		_, err := deps.GitHubClient.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber,
			"No changed file patches were available to generate Finishing Touches.")
		return err
	}

	res, err := chat.GenerateFinishingTouch(ctx, deps.LLMClient, chat.FinishingTouchRequest{
		Model:   deps.Model,
		Kind:    kind,
		PRTitle: job.PRTitle,
		Files:   snippets,
	})
	if err != nil {
		return err
	}
	_, err = deps.GitHubClient.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber, res.Markdown)
	return err
}

func runReviewOrSummary(ctx context.Context, job controlplane.Job, deps Deps) error {
	repoDir := deps.RepoDir
	if repoDir == "" && deps.CloneURL != "" && job.HeadSHA != "" {
		dir, cleanup, err := PrepareRepo(ctx, CheckoutOptions{
			CloneURL: deps.CloneURL,
			Token:    deps.GitToken,
			BaseSHA:  job.BaseSHA,
			HeadSHA:  job.HeadSHA,
			PRNumber: job.PRNumber,
		})
		if err != nil {
			failCheckRun(ctx, deps.GitHubClient, job, err)
			return err
		}
		defer cleanup()
		repoDir = dir
	}

	cfg := smortyaml.Default()
	if repoDir != "" {
		if repoCfg, _, err := smortyaml.LoadRepo(repoDir, false); err == nil && repoCfg != nil {
			cfg = smortyaml.Merge(cfg, repoCfg)
		}
	}

	var files []prrender.FileChange
	if repoDir != "" && job.BaseSHA != "" && job.HeadSHA != "" {
		if gitFiles, err := CollectGitFileChanges(ctx, repoDir, job.BaseSHA, job.HeadSHA); err == nil {
			files = gitFiles
		}
	}
	if len(files) == 0 {
		if prFiles, err := deps.GitHubClient.ListPullRequestFiles(ctx, job.Owner, job.Repo, job.PRNumber); err == nil {
			for _, f := range prFiles {
				files = append(files, prrender.FileChange{
					Path:       f.Filename,
					OldPath:    f.PreviousFilename,
					Status:     f.Status,
					Insertions: f.Additions,
					Deletions:  f.Deletions,
				})
			}
		}
	}

	linkedIssues := FetchLinkedIssues(ctx, deps.GitHubClient, job.PRBody, job.Owner, job.Repo, DefaultMaxLinkedIssues)

	var comments []model.LlmComment
	runDefectAgent := (job.Kind == controlplane.JobReview || job.Kind == controlplane.JobFullReview) &&
		repoDir != "" && deps.LLMClient != nil && job.BaseSHA != "" && job.HeadSHA != ""

	if runDefectAgent {
		reviewedComments, err := executeAgentReview(ctx, repoDir, job, cfg, deps, linkedIssues)
		if err != nil {
			failCheckRun(ctx, deps.GitHubClient, job, err)
			return err
		}
		comments = reviewedComments
	}

	stats, err := githubpub.PublishReview(ctx, deps.GitHubClient, githubpub.PublishRequest{
		Owner:    job.Owner,
		Repo:     job.Repo,
		PRNumber: job.PRNumber,
		HeadSHA:  job.HeadSHA,
		PR: prrender.PRMetadata{
			Title:        job.PRTitle,
			Body:         job.PRBody,
			HeadSHA:      job.HeadSHA,
			BaseBranch:   job.BaseRef,
			Files:        files,
			LinkedIssues: linkedIssues,
		},
		Comments:        comments,
		Config:          cfg,
		PublishCheckRun: job.HeadSHA != "",
	})
	if err != nil {
		failCheckRun(ctx, deps.GitHubClient, job, err)
		return err
	}

	if job.CheckRunID > 0 {
		_, _ = deps.GitHubClient.UpdateCheckRun(ctx, job.Owner, job.Repo, job.CheckRunID, githubpub.CheckRunRequest{
			Status:     "completed",
			Conclusion: "success",
			DetailsURL: stats.SummaryURL,
			Output: &githubpub.CheckRunOutput{
				Title: fmt.Sprintf("Smort review complete (%d inline, %d nitpicks)", stats.InlinePosted, stats.NitpicksRouted),
				Summary: fmt.Sprintf("Completed `%s` job `%s` for PR #%d across %d file(s).",
					job.Kind, job.ID, job.PRNumber, len(files)),
			},
		})
	}
	return nil
}

func executeAgentReview(ctx context.Context, repoDir string, job controlplane.Job, cfg *smortyaml.Config, deps Deps, linkedIssues []prrender.LinkedIssue) ([]model.LlmComment, error) {
	tpl, err := template.LoadDefault()
	if err != nil {
		return nil, fmt.Errorf("load review template: %w", err)
	}
	tpl.ApplyLanguage(cfg.Language)
	if cfg.Reviews.Effort != "" {
		if eff, eerr := template.ParseEffort(cfg.Reviews.Effort); eerr == nil {
			tpl.ApplyEffort(eff)
		}
	}
	// Disable PlanTask for snappy single-pass/bounded worker execution unless configured otherwise.
	tpl.PlanTask = nil

	gitRunner := gitcmd.New(8)
	resolver, fileFilter, err := rules.NewResolver(repoDir, "", rules.ResolverOptions{
		Ref:    job.HeadSHA,
		Runner: gitRunner,
	})
	if err != nil {
		return nil, fmt.Errorf("load review rules: %w", err)
	}

	guideSet, _ := guidelines.Discover(repoDir, guidelines.Options{
		Enabled:      cfg.EffectiveCodeGuidelinesEnabled(),
		AutoDetect:   cfg.EffectiveCodeGuidelinesAutoDetect(),
		FilePatterns: cfg.KnowledgeBase.CodeGuidelines.FilePatterns,
		Ref:          job.HeadSHA,
		Runner:       gitRunner,
	})

	entries, err := toolsconfig.LoadDefault()
	if err != nil {
		return nil, fmt.Errorf("load default tool defs: %w", err)
	}
	mainToolDefs, err := toolsconfig.Resolve(entries, tpl.MainTask.Tools)
	if err != nil {
		return nil, fmt.Errorf("resolve tool defs: %w", err)
	}
	mainToolDefs, err = toolsconfig.WithComparisonSides(mainToolDefs)
	if err != nil {
		return nil, err
	}

	collector := tool.NewCommentCollector()
	currentReader := tool.RevisionReader(repoDir, job.HeadSHA, gitRunner)
	prevReader := tool.RevisionReader(repoDir, job.BaseSHA, gitRunner)
	codeAccess, err := tool.NewComparisonCodeAccess(currentReader, prevReader)
	if err != nil {
		return nil, fmt.Errorf("build comparison code access: %w", err)
	}

	reg := tool.NewRegistry()
	fileRead := tool.NewFileRead(&currentReader)
	fileRead.Access = codeAccess
	fileFind := tool.NewFileFind(&currentReader)
	fileFind.Access = codeAccess
	codeSearch := tool.NewCodeSearch(&currentReader)
	codeSearch.Access = codeAccess
	reg.Register(fileRead)
	reg.Register(fileFind)
	reg.Register(tool.NewFileReadDiff(tool.DiffMap{}))
	reg.Register(codeSearch)
	reg.Register(&tool.CodeCommentProvider{Collector: collector})

	analyzerRunner := deps.AnalyzerRunner
	if analyzerRunner == nil {
		analyzerRunner = analyzers.NewDefaultRunner()
	}

	background := strings.TrimSpace(job.PRTitle + "\n\n" + job.PRBody)
	if issueCtx := FormatLinkedIssuesBackground(linkedIssues); issueCtx != "" {
		if background != "" {
			background += "\n\n"
		}
		background += issueCtx
	}

	ag := agent.New(agent.Args{
		RepoDir:          repoDir,
		From:             job.BaseSHA,
		To:               job.HeadSHA,
		ReviewMode:       "range",
		Template:         *tpl,
		SystemRule:       resolver,
		FileFilter:       fileFilter,
		LLMClient:        deps.LLMClient,
		Tools:            reg,
		MainToolDefs:     mainToolDefs,
		CommentCollector: collector,
		MaxConcurrency:   4,
		Model:            deps.Model,
		Provider:         deps.Provider,
		Background:       background,
		GitRunner:        gitRunner,
		MaxTokensBudget:  int64(cfg.Reviews.MaxTokensBudget),
		ReviewProfile:    cfg.EffectiveProfile(),
		AISlopDetection:  cfg.EffectiveAISlopDetection(),
		ToneInstructions: cfg.ToneInstructions,
		Guidelines:       guideSet,
		AnalyzerRunner:   analyzerRunner,
		AnalyzerConfig:   cfg.Reviews.Tools,
		Learnings:        deps.Learnings,
		RepoSlug:         job.Owner + "/" + job.Repo,
	})

	return ag.Run(ctx)
}

func postReply(ctx context.Context, client *githubpub.Client, job controlplane.Job, body string) error {
	// If the trigger came from an inline PR review thread, reply directly in that thread.
	if job.CommentPath != "" && job.CommentID > 0 {
		if _, err := client.ReplyToReviewComment(ctx, job.Owner, job.Repo, job.PRNumber, job.CommentID, body); err == nil {
			return nil
		}
	}
	_, err := client.CreateIssueComment(ctx, job.Owner, job.Repo, job.PRNumber, body)
	return err
}

func failCheckRun(ctx context.Context, client *githubpub.Client, job controlplane.Job, runErr error) {
	if job.CheckRunID <= 0 {
		return
	}
	_, _ = client.UpdateCheckRun(ctx, job.Owner, job.Repo, job.CheckRunID, githubpub.CheckRunRequest{
		Status:     "completed",
		Conclusion: "failure",
		Output: &githubpub.CheckRunOutput{
			Title:   "Smort review failed",
			Summary: fmt.Sprintf("Job `%s` failed: %v", job.ID, runErr),
		},
	})
}
