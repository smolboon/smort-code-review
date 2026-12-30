// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/smolboon/smort-code-review/internal/botcmd"
	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/prrender"
)

const maxWebhookBodyBytes = 5 * 1024 * 1024

// ServerConfig configures the portable GitHub App control plane HTTP server.
type ServerConfig struct {
	WebhookSecret string
	ServerToken   string
	PublicURL     string
	Store         StateStore
	Dispatcher    Dispatcher
	Learnings     *knowledge.Store
	// ClientForInstallation returns a GitHub API client for the given installation.
	// Optional; when nil, instant comments and Check Run creation are skipped cleanly.
	ClientForInstallation func(ctx context.Context, installationID int64) (*githubpub.Client, error)
	// ConfigForRepo resolves optional org/repo .smort.yaml overrides at webhook time.
	ConfigForRepo func(ctx context.Context, owner, repo string) *smortyaml.Config
}

// Server handles GitHub webhooks, metrics, validation, jobs, learnings, and health endpoints.
type Server struct {
	cfg     ServerConfig
	metrics *Metrics
}

// NewServer constructs a control-plane Server with sensible defaults.
func NewServer(cfg ServerConfig) *Server {
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	if cfg.Dispatcher == nil {
		cfg.Dispatcher = &LocalDispatcher{}
	}
	metrics := NewMetrics()
	if ld, ok := cfg.Dispatcher.(*LocalDispatcher); ok {
		ld.setMetrics(metrics)
	}
	return &Server{cfg: cfg, metrics: metrics}
}

// Metrics returns the control-plane metrics counters for this server.
func (s *Server) Metrics() *Metrics {
	return s.metrics
}

// Handler returns the HTTP mux exposing webhook, job forwarding, validation,
// learnings, metrics, and health endpoints.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleHealth)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("POST /api/webhooks/github", s.handleGitHubWebhook)
	mux.HandleFunc("POST /api/jobs", s.handleJobs)
	mux.HandleFunc("POST /api/v1/validate", s.handleValidateYAML)
	mux.HandleFunc("GET /api/v1/learnings", s.handleListLearnings)
	mux.HandleFunc("POST /api/v1/learnings", s.handleCreateLearning)
	mux.HandleFunc("DELETE /api/v1/learnings/{id}", s.handleDeleteLearning)
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "smort-server",
	})
}

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	s.metrics.WebhooksTotal.Add(1)

	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil {
		s.metrics.WebhooksRejectedTotal.Add(1)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
		return
	}
	if len(body) > maxWebhookBodyBytes {
		s.metrics.WebhooksRejectedTotal.Add(1)
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "webhook payload too large"})
		return
	}

	sig := r.Header.Get("X-Hub-Signature-256")
	if !VerifyGitHubSignature(s.cfg.WebhookSecret, body, sig) {
		s.metrics.WebhooksRejectedTotal.Add(1)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid webhook signature"})
		return
	}

	eventType := r.Header.Get("X-GitHub-Event")
	deliveryID := r.Header.Get("X-GitHub-Delivery")
	if eventType == "ping" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "pong"})
		return
	}
	if !s.cfg.Store.RecordDelivery(deliveryID) {
		s.metrics.DeliveriesDeduplicatedTotal.Add(1)
		writeJSON(w, http.StatusOK, map[string]string{"status": "duplicate", "delivery_id": deliveryID})
		return
	}

	ctx := r.Context()
	switch eventType {
	case "pull_request":
		s.handlePullRequestEvent(ctx, w, deliveryID, body)
	case "issue_comment":
		s.handleIssueCommentEvent(ctx, w, deliveryID, body)
	case "pull_request_review_comment":
		s.handleReviewCommentEvent(ctx, w, deliveryID, body)
	case "installation", "installation_repositories":
		writeJSON(w, http.StatusOK, map[string]string{"status": "acknowledged", "event": eventType})
	default:
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "event": eventType})
	}
}

func (s *Server) repoConfig(ctx context.Context, owner, repo string) *smortyaml.Config {
	if s.cfg.ConfigForRepo != nil {
		if cfg := s.cfg.ConfigForRepo(ctx, owner, repo); cfg != nil {
			return cfg
		}
	}
	return smortyaml.Default()
}

func (s *Server) ghClient(ctx context.Context, installationID int64) *githubpub.Client {
	if s.cfg.ClientForInstallation == nil {
		return nil
	}
	c, err := s.cfg.ClientForInstallation(ctx, installationID)
	if err != nil {
		return nil
	}
	return c
}

func (s *Server) handlePullRequestEvent(ctx context.Context, w http.ResponseWriter, deliveryID string, body []byte) {
	var ev PullRequestEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		s.metrics.WebhooksRejectedTotal.Add(1)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid pull_request payload"})
		return
	}
	owner := ev.Repository.Owner.Login
	repo := ev.Repository.Name
	prNum := ev.PullRequest.Number

	if ev.Action == "closed" {
		if prev, ok := s.cfg.Store.GetActiveJob(owner, repo, prNum); ok {
			_ = s.cfg.Dispatcher.Cancel(ctx, prev.ReceiptID)
			s.cfg.Store.ClearActiveJob(owner, repo, prNum, prev.JobID)
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled_on_close"})
		return
	}

	switch ev.Action {
	case "opened", "synchronize", "reopened", "ready_for_review":
	default:
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored_action", "action": ev.Action})
		return
	}

	if s.cfg.Store.IsPaused(owner, repo, prNum) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "paused"})
		return
	}

	cfg := s.repoConfig(ctx, owner, repo)
	if ok, reason := ShouldAutoReview(ev.PullRequest, cfg); !ok {
		writeJSON(w, http.StatusOK, map[string]string{"status": "skipped", "reason": reason})
		return
	}

	job := Job{
		ID:             uuid.NewString(),
		Kind:           JobReview,
		DeliveryID:     deliveryID,
		InstallationID: ev.Installation.ID,
		Owner:          owner,
		Repo:           repo,
		PRNumber:       prNum,
		BaseRef:        ev.PullRequest.Base.Ref,
		BaseSHA:        ev.PullRequest.Base.SHA,
		HeadRef:        ev.PullRequest.Head.Ref,
		HeadSHA:        ev.PullRequest.Head.SHA,
		PRTitle:        ev.PullRequest.Title,
		PRBody:         ev.PullRequest.Body,
	}

	s.dispatchPRJob(ctx, w, job, true)
}

func (s *Server) handleIssueCommentEvent(ctx context.Context, w http.ResponseWriter, deliveryID string, body []byte) {
	var ev IssueCommentEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		s.metrics.WebhooksRejectedTotal.Add(1)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid issue_comment payload"})
		return
	}
	if ev.Issue.PullRequest == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored_non_pr"})
		return
	}

	owner := ev.Repository.Owner.Login
	repo := ev.Repository.Name
	prNum := ev.Issue.Number

	// Detect Finishing Touches checkboxes toggled on Smort's sticky walkthrough comment.
	if ev.Action == "edited" && strings.Contains(ev.Comment.Body, prrender.SummaryMarker) &&
		ev.Changes != nil && ev.Changes.Body != nil {
		triggers := botcmd.DetectFinishingTouchTriggers(ev.Changes.Body.From, ev.Comment.Body)
		if len(triggers) == 0 {
			writeJSON(w, http.StatusOK, map[string]string{"status": "no_checkbox_trigger"})
			return
		}
		var receipts []DispatchReceipt
		for _, trig := range triggers {
			job := Job{
				ID:             uuid.NewString(),
				Kind:           commandToJobKind(trig),
				DeliveryID:     deliveryID,
				InstallationID: ev.Installation.ID,
				Owner:          owner,
				Repo:           repo,
				PRNumber:       prNum,
				PRTitle:        ev.Issue.Title,
				PRBody:         ev.Issue.Body,
				CommentID:      ev.Comment.ID,
				CommentAuthor:  ev.Sender.Login,
			}
			rec, err := s.cfg.Dispatcher.Dispatch(ctx, job)
			if err != nil {
				s.metrics.JobsFailedTotal.Add(1)
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
				return
			}
			s.metrics.JobsDispatchedTotal.Add(1)
			receipts = append(receipts, rec)
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "dispatched", "receipts": receipts})
		return
	}

	if ev.Action != "created" || ev.Comment.User.IsBot() {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored"})
		return
	}

	cmd, ok := botcmd.Parse(ev.Comment.Body)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]string{"status": "no_mention"})
		return
	}

	s.handleBotCommand(ctx, w, deliveryID, ev.Installation.ID, owner, repo, prNum, ev.Issue.Title, ev.Issue.Body, "", "", "", ev.Comment.ID, ev.Comment.User.Login, "", "", cmd)
}

func (s *Server) handleReviewCommentEvent(ctx context.Context, w http.ResponseWriter, deliveryID string, body []byte) {
	var ev PullRequestReviewCommentEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		s.metrics.WebhooksRejectedTotal.Add(1)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid pull_request_review_comment payload"})
		return
	}
	if ev.Action != "created" || ev.Comment.User.IsBot() {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored"})
		return
	}
	cmd, ok := botcmd.Parse(ev.Comment.Body)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]string{"status": "no_mention"})
		return
	}
	s.handleBotCommand(
		ctx, w, deliveryID, ev.Installation.ID,
		ev.Repository.Owner.Login, ev.Repository.Name, ev.PullRequest.Number,
		ev.PullRequest.Title, ev.PullRequest.Body,
		ev.PullRequest.Base.Ref, ev.PullRequest.Base.SHA, ev.PullRequest.Head.SHA,
		ev.Comment.ID, ev.Comment.User.Login, ev.Comment.Path, ev.Comment.DiffHunk, cmd,
	)
}

func (s *Server) handleBotCommand(
	ctx context.Context,
	w http.ResponseWriter,
	deliveryID string,
	installationID int64,
	owner, repo string,
	prNum int,
	prTitle, prBody, baseRef, baseSHA, headSHA string,
	commentID int64,
	author, commentPath, diffHunk string,
	cmd botcmd.ParsedCommand,
) {
	client := s.ghClient(ctx, installationID)

	// Fast control-plane commands reply immediately without booting a worker container.
	switch cmd.Kind {
	case botcmd.CmdHelp:
		if client != nil {
			_, _ = client.CreateIssueComment(ctx, owner, repo, prNum, botcmd.HelpMarkdown())
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "replied", "command": string(cmd.Kind)})
		return
	case botcmd.CmdPause:
		s.cfg.Store.SetPaused(owner, repo, prNum, true)
		if client != nil {
			_, _ = client.CreateIssueComment(ctx, owner, repo, prNum, "⏸️ Automatic Smort reviews are now **paused** on this pull request. Comment `@smort resume` to re-enable them.")
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "paused", "command": string(cmd.Kind)})
		return
	case botcmd.CmdResume:
		s.cfg.Store.SetPaused(owner, repo, prNum, false)
		if client != nil {
			_, _ = client.CreateIssueComment(ctx, owner, repo, prNum, "▶️ Automatic Smort reviews have been **resumed** on this pull request.")
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "resumed", "command": string(cmd.Kind)})
		return
	case botcmd.CmdConfiguration:
		cfg := s.repoConfig(ctx, owner, repo)
		if client != nil {
			_, _ = client.CreateIssueComment(ctx, owner, repo, prNum, botcmd.ConfigurationMarkdown(cfg))
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "replied", "command": string(cmd.Kind)})
		return
	}

	job := Job{
		ID:             uuid.NewString(),
		Kind:           commandToJobKind(cmd.Kind),
		DeliveryID:     deliveryID,
		InstallationID: installationID,
		Owner:          owner,
		Repo:           repo,
		PRNumber:       prNum,
		BaseRef:        baseRef,
		BaseSHA:        baseSHA,
		HeadSHA:        headSHA,
		PRTitle:        prTitle,
		PRBody:         prBody,
		CommentID:      commentID,
		CommentAuthor:  author,
		CommentPath:    commentPath,
		DiffHunk:       diffHunk,
		Prompt:         cmd.Arguments,
	}
	supersede := job.Kind == JobReview || job.Kind == JobFullReview
	s.dispatchPRJob(ctx, w, job, supersede)
}

func (s *Server) dispatchPRJob(ctx context.Context, w http.ResponseWriter, job Job, supersede bool) {
	if client := s.ghClient(ctx, job.InstallationID); client != nil && job.HeadSHA != "" && (job.Kind == JobReview || job.Kind == JobFullReview) {
		cr, err := client.CreateCheckRun(ctx, job.Owner, job.Repo, githubpub.CheckRunRequest{
			Name:       "Smort Code Review",
			HeadSHA:    job.HeadSHA,
			Status:     "in_progress",
			DetailsURL: s.cfg.PublicURL,
			Output: &githubpub.CheckRunOutput{
				Title:   "Smort review in progress",
				Summary: fmt.Sprintf("Queued review job `%s` for PR #%d.", job.ID, job.PRNumber),
			},
		})
		if err == nil {
			job.CheckRunID = cr.ID
		}
	}

	receipt, err := s.cfg.Dispatcher.Dispatch(ctx, job)
	if err != nil {
		s.metrics.JobsFailedTotal.Add(1)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("dispatch job: %v", err)})
		return
	}
	s.metrics.JobsDispatchedTotal.Add(1)

	if supersede {
		prev := s.cfg.Store.SetActiveJob(job.Owner, job.Repo, job.PRNumber, ActiveJob{
			JobID:     job.ID,
			ReceiptID: receipt.ReceiptID,
			HeadSHA:   job.HeadSHA,
			CreatedAt: time.Now(),
		})
		if prev != nil && prev.ReceiptID != "" {
			_ = s.cfg.Dispatcher.Cancel(ctx, prev.ReceiptID)
		}
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":  "dispatched",
		"id":      job.ID,
		"job_id":  job.ID,
		"kind":    job.Kind,
		"receipt": receipt,
	})
}

func commandToJobKind(k botcmd.Kind) JobKind {
	switch k {
	case botcmd.CmdReview:
		return JobReview
	case botcmd.CmdFullReview:
		return JobFullReview
	case botcmd.CmdSummary:
		return JobSummary
	case botcmd.CmdDescribe:
		return JobDescribe
	case botcmd.CmdResolve:
		return JobResolve
	case botcmd.CmdGenerateDiagram:
		return JobGenerateDiagram
	case botcmd.CmdGenerateDocstrings:
		return JobGenerateDocstrings
	case botcmd.CmdGenerateUnitTests:
		return JobGenerateUnitTests
	case botcmd.CmdRemember:
		return JobRemember
	default:
		return JobChat
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
