// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/prrender"
	"github.com/smolboon/smort-code-review/internal/session"
	"github.com/spf13/cobra"
)

type prPublishOptions struct {
	repoDir         string
	repoSlug        string
	prNumber        int
	resultPath      string
	headSHA         string
	baseRef         string
	title           string
	body            string
	token           string
	apiBaseURL      string
	graphqlURL      string
	publishCheckRun bool
	outputPath      string
}

var prOpts prPublishOptions

var prCmd = &cobra.Command{
	Use:   "pr",
	Short: "Render or publish CodeRabbit-style pull request reviews",
	Long:  "Render pull request walkthroughs, Mermaid diagrams, Pre-Merge Checks, and publish reviews directly to GitHub.",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var prWalkthroughCmd = &cobra.Command{
	Use:   "walkthrough",
	Short: "Render a CodeRabbit-style PR walkthrough Markdown comment from a JSON review result",
	Example: `  smort review --from main --format json -o review.json
  smort pr walkthrough --result review.json --title "feat: add auth" --head-sha "$(git rev-parse HEAD)"`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPRWalkthrough(prOpts)
	},
}

var prPublishCmd = &cobra.Command{
	Use:   "publish",
	Short: "Publish walkthrough, batched inline findings, and Pre-Merge Checks to a GitHub PR",
	Example: `  smort pr publish --repo-slug smolboon/smort-code-review --pr 42 \
    --result review.json --head-sha "$(git rev-parse HEAD)" --check-run`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPRPublish(cmd.Context(), prOpts)
	},
}

func init() {
	registerCommonPRFlags := func(cmd *cobra.Command) {
		cmd.Flags().StringVar(&prOpts.repoDir, "repo", "", "repository directory for loading .smort.yaml (default: current directory)")
		cmd.Flags().StringVar(&prOpts.resultPath, "result", "", "path to JSON output produced by 'smort review --format json'")
		cmd.Flags().StringVar(&prOpts.headSHA, "head-sha", "", "PR head commit SHA (defaults to manifest resolved_head when available)")
		cmd.Flags().StringVar(&prOpts.baseRef, "base-ref", "main", "PR base branch name")
		cmd.Flags().StringVar(&prOpts.title, "title", "", "PR title for Pre-Merge Checks")
		cmd.Flags().StringVar(&prOpts.body, "body", "", "PR description body for Pre-Merge Checks")
	}

	registerCommonPRFlags(prWalkthroughCmd)
	prWalkthroughCmd.Flags().StringVarP(&prOpts.outputPath, "output", "o", "", "write walkthrough Markdown to file (default: stdout)")

	registerCommonPRFlags(prPublishCmd)
	prPublishCmd.Flags().StringVar(&prOpts.repoSlug, "repo-slug", "", "GitHub repository in owner/repo format (default: GITHUB_REPOSITORY)")
	prPublishCmd.Flags().IntVar(&prOpts.prNumber, "pr", 0, "GitHub pull request number")
	prPublishCmd.Flags().StringVar(&prOpts.token, "token", "", "GitHub token (default: GITHUB_TOKEN)")
	prPublishCmd.Flags().StringVar(&prOpts.apiBaseURL, "api-url", "", "GitHub REST API base URL override")
	prPublishCmd.Flags().StringVar(&prOpts.graphqlURL, "graphql-url", "", "GitHub GraphQL endpoint override")
	prPublishCmd.Flags().BoolVar(&prOpts.publishCheckRun, "check-run", true, "publish Pre-Merge Checks as a GitHub Check Run")

	prCmd.AddCommand(prWalkthroughCmd)
	prCmd.AddCommand(prPublishCmd)
}

type parsedReviewResult struct {
	Comments []model.LlmComment   `json:"comments"`
	Analysis *string              `json:"analysis,omitempty"`
	Manifest *session.RunManifest `json:"manifest,omitempty"`
}

func loadReviewResultJSON(path string) (parsedReviewResult, error) {
	if strings.TrimSpace(path) == "" {
		return parsedReviewResult{}, fmt.Errorf("--result path is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return parsedReviewResult{}, fmt.Errorf("read review result %s: %w", path, err)
	}
	var parsed parsedReviewResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return parsedReviewResult{}, fmt.Errorf("parse review result %s: %w", path, err)
	}
	return parsed, nil
}

func extractFileChanges(res parsedReviewResult) []prrender.FileChange {
	seen := make(map[string]bool)
	var files []prrender.FileChange
	if res.Manifest != nil {
		for _, item := range res.Manifest.Coverage.Selected {
			if item.Path == "" || seen[item.Path] {
				continue
			}
			seen[item.Path] = true
			status := "modified"
			if item.OldPath != "" && item.OldPath != item.Path {
				status = "renamed"
			}
			files = append(files, prrender.FileChange{
				Path:    item.Path,
				OldPath: item.OldPath,
				Status:  status,
			})
		}
	}
	for _, c := range res.Comments {
		if c.Path == "" || seen[c.Path] {
			continue
		}
		seen[c.Path] = true
		files = append(files, prrender.FileChange{
			Path:   c.Path,
			Status: "modified",
		})
	}
	return files
}

func loadPRConfig(repoDirInput string) (*smortyaml.Config, error) {
	if repoDirInput == "" {
		wd, err := os.Getwd()
		if err != nil {
			return smortyaml.Default(), nil
		}
		repoDirInput = wd
	}
	cfg, _, err := smortyaml.LoadRepo(repoDirInput, false)
	if err != nil {
		return nil, fmt.Errorf("load .smort.yaml: %w", err)
	}
	if cfg == nil {
		return smortyaml.Default(), nil
	}
	return smortyaml.Merge(smortyaml.Default(), cfg), nil
}

func runPRWalkthrough(opts prPublishOptions) error {
	parsed, err := loadReviewResultJSON(opts.resultPath)
	if err != nil {
		return err
	}
	cfg, err := loadPRConfig(opts.repoDir)
	if err != nil {
		return err
	}

	headSHA := opts.headSHA
	if headSHA == "" && parsed.Manifest != nil {
		headSHA = parsed.Manifest.Input.ResolvedHead
	}
	files := extractFileChanges(parsed)

	var actionable int
	var nitpicks, outsideDiff []model.LlmComment
	for _, c := range parsed.Comments {
		switch {
		case prrender.IsNitpick(c):
			nitpicks = append(nitpicks, c)
		case c.Path == "" || c.StartLine <= 0:
			outsideDiff = append(outsideDiff, c)
		default:
			actionable++
		}
	}

	var highLevel string
	if parsed.Analysis != nil {
		highLevel = strings.TrimSpace(*parsed.Analysis)
	}

	var checks *prrender.PreMergeReport
	if opts.title != "" || opts.body != "" {
		rep := prrender.EvaluatePreMergeChecks(prrender.PRMetadata{
			Title:      opts.title,
			Body:       opts.body,
			HeadSHA:    headSHA,
			BaseBranch: opts.baseRef,
			Files:      files,
		}, cfg.Reviews.PreMergeChecks)
		checks = &rep
	}

	markdown := prrender.RenderWalkthrough(prrender.WalkthroughInput{
		Title:            opts.title,
		BaseRef:          opts.baseRef,
		HeadSHA:          headSHA,
		HighLevelSummary: highLevel,
		Files:            files,
		ActionableCount:  actionable,
		Nitpicks:         nitpicks,
		OutsideDiff:      outsideDiff,
		PreMergeChecks:   checks,
		Config:           cfg,
	})

	if opts.outputPath != "" && opts.outputPath != "-" {
		if err := os.WriteFile(opts.outputPath, []byte(markdown+"\n"), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", opts.outputPath, err)
		}
		return nil
	}
	fmt.Println(markdown)
	return nil
}

func runPRPublish(ctx context.Context, opts prPublishOptions) error {
	slug := strings.TrimSpace(opts.repoSlug)
	if slug == "" {
		slug = strings.TrimSpace(os.Getenv("GITHUB_REPOSITORY"))
	}
	owner, repo, ok := strings.Cut(slug, "/")
	if !ok || owner == "" || repo == "" {
		return fmt.Errorf("--repo-slug must be in owner/repo format (or set GITHUB_REPOSITORY)")
	}
	if opts.prNumber <= 0 {
		return fmt.Errorf("--pr must be a positive pull request number")
	}
	token := strings.TrimSpace(opts.token)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}
	if token == "" {
		return fmt.Errorf("GitHub token required via --token or GITHUB_TOKEN")
	}

	parsed, err := loadReviewResultJSON(opts.resultPath)
	if err != nil {
		return err
	}
	cfg, err := loadPRConfig(opts.repoDir)
	if err != nil {
		return err
	}

	headSHA := opts.headSHA
	if headSHA == "" && parsed.Manifest != nil {
		headSHA = parsed.Manifest.Input.ResolvedHead
	}
	files := extractFileChanges(parsed)
	var highLevel string
	if parsed.Analysis != nil {
		highLevel = strings.TrimSpace(*parsed.Analysis)
	}

	client := githubpub.NewClient(token)
	if opts.apiBaseURL != "" {
		client.BaseURL = opts.apiBaseURL
	}
	if opts.graphqlURL != "" {
		client.GraphQLURL = opts.graphqlURL
	}

	stats, err := githubpub.PublishReview(ctx, client, githubpub.PublishRequest{
		Owner:    owner,
		Repo:     repo,
		PRNumber: opts.prNumber,
		HeadSHA:  headSHA,
		PR: prrender.PRMetadata{
			Title:      opts.title,
			Body:       opts.body,
			HeadSHA:    headSHA,
			BaseBranch: opts.baseRef,
			Files:      files,
		},
		HighLevelSummary: highLevel,
		Comments:         parsed.Comments,
		Config:           cfg,
		PublishCheckRun:  opts.publishCheckRun,
	})
	if err != nil {
		return err
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(stats)
}
