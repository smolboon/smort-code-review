// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package githubpub

import (
	"context"
	"fmt"
	"strings"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

const (
	// DefaultBatchSize matches GitHub's soft guidance for inline comments per review.
	DefaultBatchSize = 50
	// DefaultOverlapThreshold matches post-review-comments.js inclusive_iou dedup.
	DefaultOverlapThreshold = 0.6
)

// PublishRequest bundles everything needed to publish a Smort review to a GitHub PR.
type PublishRequest struct {
	Owner            string
	Repo             string
	PRNumber         int
	HeadSHA          string
	PR               prrender.PRMetadata
	HighLevelSummary string
	MermaidDiagram   string
	Comments         []model.LlmComment
	Config           *smortyaml.Config
	CheckpointMarker string
	BatchSize        int
	OverlapThreshold float64
	// PublishCheckRun publishes the Smort Pre-Merge Checks GitHub Check Run when true.
	PublishCheckRun bool
}

// PublishStats summarizes what PublishReview wrote to GitHub.
type PublishStats struct {
	InlinePosted    int
	SkippedDupes    int
	NitpicksRouted  int
	OutsideDiff     int
	ResolvedThreads int
	SummaryURL      string
	CheckRunID      int64
	CheckRunURL     string
}

// LineRangeOverlapIoU computes inclusive line-range intersection-over-union in [0, 1].
func LineRangeOverlapIoU(startA, endA, startB, endB int) float64 {
	if startA <= 0 || startB <= 0 {
		return 0
	}
	if endA < startA {
		endA = startA
	}
	if endB < startB {
		endB = startB
	}
	interStart := max(startA, startB)
	interEnd := min(endA, endB)
	if interEnd < interStart {
		return 0
	}
	inter := interEnd - interStart + 1
	union := (endA - startA + 1) + (endB - startB + 1) - inter
	if union <= 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// DeduplicateInline filters out candidates that overlap an existing Smort inline
// comment on the same file with inclusive IoU >= threshold (or exact marker ID).
func DeduplicateInline(candidates []model.LlmComment, existing []ReviewComment, threshold float64) (fresh []model.LlmComment, skipped int) {
	if threshold <= 0 {
		threshold = DefaultOverlapThreshold
	}
	for _, c := range candidates {
		id := prrender.ComputeCommentID(c)
		marker := prrender.CommentMarkerPrefix + id + " -->"
		duplicate := false
		for _, ex := range existing {
			if strings.Contains(ex.Body, marker) {
				duplicate = true
				break
			}
			if ex.Path != c.Path {
				continue
			}
			if !strings.Contains(ex.Body, prrender.CommentMarkerPrefix) {
				continue
			}
			exEnd := ex.Line
			if exEnd <= 0 {
				exEnd = ex.OriginalLine
			}
			exStart := ex.StartLine
			if exStart <= 0 {
				exStart = exEnd
			}
			if LineRangeOverlapIoU(c.StartLine, c.EndLine, exStart, exEnd) >= threshold {
				duplicate = true
				break
			}
		}
		if duplicate {
			skipped++
			continue
		}
		fresh = append(fresh, c)
	}
	return fresh, skipped
}

// PublishReview executes the full CodeRabbit-style GitHub PR publishing lifecycle:
//  1. Deduplicate inline comments against prior Smort comments (inclusive_iou)
//  2. Route nitpicks & line-less findings into the sticky Walkthrough
//  3. Post actionable inline comments in batches (with 422 fallback to Outside-Diff)
//  4. Upsert the sticky Walkthrough summary comment
//  5. Auto-resolve outdated Smort review threads (when enabled)
//  6. Publish structured Pre-Merge Checks GitHub Check Run (when enabled)
func PublishReview(ctx context.Context, client *Client, req PublishRequest) (PublishStats, error) {
	var stats PublishStats
	if client == nil {
		return stats, fmt.Errorf("github client must not be nil")
	}
	cfg := req.Config
	if cfg == nil {
		cfg = smortyaml.Default()
	}
	batchSize := req.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultBatchSize
	}
	overlapThreshold := req.OverlapThreshold
	if overlapThreshold <= 0 {
		overlapThreshold = DefaultOverlapThreshold
	}

	aiPrompts := true
	if cfg.Reviews.AIAgentPrompts != nil {
		aiPrompts = *cfg.Reviews.AIAgentPrompts
	}
	autoResolve := true
	if cfg.Reviews.AutoResolveOutdated != nil {
		autoResolve = *cfg.Reviews.AutoResolveOutdated
	}

	existingInline, err := client.ListReviewComments(ctx, req.Owner, req.Repo, req.PRNumber)
	if err != nil {
		return stats, fmt.Errorf("list existing review comments: %w", err)
	}

	var inlineCandidates, nitpicks, outsideDiff []model.LlmComment
	for _, c := range req.Comments {
		if prrender.IsNitpick(c) {
			nitpicks = append(nitpicks, c)
			continue
		}
		if c.Path == "" || c.StartLine <= 0 {
			outsideDiff = append(outsideDiff, c)
			continue
		}
		inlineCandidates = append(inlineCandidates, c)
	}
	stats.NitpicksRouted = len(nitpicks)

	freshInline, skipped := DeduplicateInline(inlineCandidates, existingInline, overlapThreshold)
	stats.SkippedDupes = skipped

	// Post inline comments in <= BatchSize batches. On HTTP 422 (e.g., line outside
	// PR diff hunk), retry one-by-one so valid comments still post inline while
	// unpostable ones degrade cleanly to the Walkthrough's Outside-Diff section.
	for i := 0; i < len(freshInline); i += batchSize {
		end := min(i+batchSize, len(freshInline))
		chunk := freshInline[i:end]
		if err := postInlineBatch(ctx, client, req, chunk, aiPrompts); err != nil {
			if IsUnprocessable(err) && len(chunk) > 1 {
				for _, single := range chunk {
					if serr := postInlineBatch(ctx, client, req, []model.LlmComment{single}, aiPrompts); serr != nil {
						if IsUnprocessable(serr) {
							outsideDiff = append(outsideDiff, single)
							continue
						}
						return stats, fmt.Errorf("post inline comment on %s:%d: %w", single.Path, single.StartLine, serr)
					}
					stats.InlinePosted++
				}
				continue
			}
			if IsUnprocessable(err) {
				outsideDiff = append(outsideDiff, chunk...)
				continue
			}
			return stats, fmt.Errorf("post inline review batch: %w", err)
		}
		stats.InlinePosted += len(chunk)
	}
	stats.OutsideDiff = len(outsideDiff)

	checks := prrender.EvaluatePreMergeChecks(req.PR, cfg.Reviews.PreMergeChecks)

	walkthroughBody := prrender.RenderWalkthrough(prrender.WalkthroughInput{
		Title:            req.PR.Title,
		BaseRef:          req.PR.BaseBranch,
		HeadSHA:          req.HeadSHA,
		HighLevelSummary: req.HighLevelSummary,
		Files:            req.PR.Files,
		LinkedIssues:     req.PR.LinkedIssues,
		MermaidDiagram:   req.MermaidDiagram,
		ActionableCount:  stats.InlinePosted,
		Nitpicks:         nitpicks,
		OutsideDiff:      outsideDiff,
		PreMergeChecks:   &checks,
		Config:           cfg,
		CheckpointMarker: req.CheckpointMarker,
	})

	summaryComment, err := upsertStickySummary(ctx, client, req.Owner, req.Repo, req.PRNumber, walkthroughBody)
	if err != nil {
		return stats, fmt.Errorf("upsert walkthrough summary: %w", err)
	}
	stats.SummaryURL = summaryComment.HTMLURL

	if autoResolve {
		resolved, rerr := resolveOutdatedSmortThreads(ctx, client, req.Owner, req.Repo, req.PRNumber)
		if rerr == nil {
			stats.ResolvedThreads = resolved
		}
	}

	if req.PublishCheckRun && req.HeadSHA != "" {
		cr, cerr := client.CreateCheckRun(ctx, req.Owner, req.Repo, CheckRunRequest{
			Name:       "Smort Pre-Merge Checks",
			HeadSHA:    req.HeadSHA,
			Status:     "completed",
			Conclusion: checks.Conclusion,
			DetailsURL: stats.SummaryURL,
			Output: &CheckRunOutput{
				Title:   checks.Title,
				Summary: checks.SummaryMarkdown,
			},
		})
		if cerr != nil {
			return stats, fmt.Errorf("create pre-merge check run: %w", cerr)
		}
		stats.CheckRunID = cr.ID
		stats.CheckRunURL = cr.HTMLURL
	}

	return stats, nil
}

func postInlineBatch(ctx context.Context, client *Client, req PublishRequest, comments []model.LlmComment, aiPrompts bool) error {
	payload := make([]InlineReviewComment, 0, len(comments))
	for _, c := range comments {
		endLine := c.EndLine
		if endLine < c.StartLine {
			endLine = c.StartLine
		}
		irc := InlineReviewComment{
			Path: c.Path,
			Line: endLine,
			Side: "RIGHT",
			Body: prrender.RenderInlineComment(c, prrender.InlineOptions{
				AIAgentPrompts: aiPrompts,
				CommentID:      prrender.ComputeCommentID(c),
			}),
		}
		if c.StartLine > 0 && c.StartLine < endLine {
			irc.StartLine = c.StartLine
			irc.StartSide = "RIGHT"
		}
		payload = append(payload, irc)
	}
	return client.CreatePullRequestReview(ctx, req.Owner, req.Repo, req.PRNumber, CreateReviewRequest{
		CommitID: req.HeadSHA,
		Event:    "COMMENT",
		Comments: payload,
	})
}

func upsertStickySummary(ctx context.Context, client *Client, owner, repo string, prNumber int, body string) (IssueComment, error) {
	comments, err := client.ListIssueComments(ctx, owner, repo, prNumber)
	if err != nil {
		return IssueComment{}, err
	}
	for i := len(comments) - 1; i >= 0; i-- {
		if strings.Contains(comments[i].Body, prrender.SummaryMarker) {
			return client.UpdateIssueComment(ctx, owner, repo, comments[i].ID, body)
		}
	}
	return client.CreateIssueComment(ctx, owner, repo, prNumber, body)
}

func resolveOutdatedSmortThreads(ctx context.Context, client *Client, owner, repo string, prNumber int) (int, error) {
	threads, err := client.ListReviewThreads(ctx, owner, repo, prNumber)
	if err != nil {
		return 0, err
	}
	resolved := 0
	for _, th := range threads {
		if th.IsResolved || !th.IsOutdated {
			continue
		}
		if !strings.Contains(th.RootBody, prrender.CommentMarkerPrefix) {
			continue
		}
		if err := client.ResolveReviewThread(ctx, th.ID); err != nil {
			continue
		}
		resolved++
	}
	return resolved, nil
}
