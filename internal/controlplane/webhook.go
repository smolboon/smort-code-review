// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package controlplane implements Smort's GitHub App webhook verification,
// delivery idempotency, supersede tracking, GitHub App JWT authentication,
// and pluggable review-worker dispatchers (GitHub Actions, Fly.io Machines,
// Google Cloud Run Jobs, and local execution).
package controlplane

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
)

// VerifyGitHubSignature validates X-Hub-Signature-256 ("sha256=<hex>") in constant time.
func VerifyGitHubSignature(secret string, payload []byte, signatureHeader string) bool {
	if secret == "" {
		return false
	}
	hexSig, ok := strings.CutPrefix(strings.TrimSpace(signatureHeader), "sha256=")
	if !ok || len(hexSig) != sha256.Size*2 {
		return false
	}
	provided, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	expected := mac.Sum(nil)
	return hmac.Equal(expected, provided)
}

// SignGitHubPayload computes the X-Hub-Signature-256 header value for payload.
func SignGitHubPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// WebhookUser identifies the GitHub actor who triggered an event.
type WebhookUser struct {
	Login string `json:"login"`
	Type  string `json:"type"` // "User" | "Bot"
}

// IsBot reports whether the GitHub actor is an automated bot account.
func (u WebhookUser) IsBot() bool {
	return strings.EqualFold(u.Type, "Bot") || strings.HasSuffix(strings.ToLower(u.Login), "[bot]")
}

// WebhookRepository holds minimal repo coordinates from a GitHub webhook.
type WebhookRepository struct {
	FullName string `json:"full_name"`
	Name     string `json:"name"`
	Private  bool   `json:"private"`
	Owner    struct {
		Login string `json:"login"`
	} `json:"owner"`
}

// WebhookInstallation identifies the GitHub App installation ID.
type WebhookInstallation struct {
	ID int64 `json:"id"`
}

// WebhookPullRequest carries PR metadata from a pull_request event.
type WebhookPullRequest struct {
	Number int         `json:"number"`
	Title  string      `json:"title"`
	Body   string      `json:"body"`
	Draft  bool        `json:"draft"`
	State  string      `json:"state"`
	User   WebhookUser `json:"user"`
	Head   struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"base"`
}

// PullRequestEvent represents a GitHub pull_request webhook payload.
type PullRequestEvent struct {
	Action       string              `json:"action"`
	Number       int                 `json:"number"`
	PullRequest  WebhookPullRequest  `json:"pull_request"`
	Repository   WebhookRepository   `json:"repository"`
	Installation WebhookInstallation `json:"installation"`
	Sender       WebhookUser         `json:"sender"`
}

// IssueCommentEvent represents a GitHub issue_comment webhook payload.
type IssueCommentEvent struct {
	Action string `json:"action"`
	Issue  struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		Body        string `json:"body"`
		PullRequest *struct {
			URL string `json:"url"`
		} `json:"pull_request,omitempty"`
	} `json:"issue"`
	Comment struct {
		ID   int64       `json:"id"`
		Body string      `json:"body"`
		User WebhookUser `json:"user"`
	} `json:"comment"`
	Changes *struct {
		Body *struct {
			From string `json:"from"`
		} `json:"body,omitempty"`
	} `json:"changes,omitempty"`
	Repository   WebhookRepository   `json:"repository"`
	Installation WebhookInstallation `json:"installation"`
	Sender       WebhookUser         `json:"sender"`
}

// PullRequestReviewCommentEvent represents an inline review comment reply webhook.
type PullRequestReviewCommentEvent struct {
	Action      string             `json:"action"`
	PullRequest WebhookPullRequest `json:"pull_request"`
	Comment     struct {
		ID          int64       `json:"id"`
		InReplyToID int64       `json:"in_reply_to_id,omitempty"`
		Path        string      `json:"path"`
		DiffHunk    string      `json:"diff_hunk"`
		Body        string      `json:"body"`
		User        WebhookUser `json:"user"`
	} `json:"comment"`
	Repository   WebhookRepository   `json:"repository"`
	Installation WebhookInstallation `json:"installation"`
	Sender       WebhookUser         `json:"sender"`
}

// ShouldAutoReview evaluates .smort.yaml auto_review settings against a PR.
// Returns (true, "") when the PR should be reviewed, or (false, reason) otherwise.
func ShouldAutoReview(pr WebhookPullRequest, cfg *smortyaml.Config) (bool, string) {
	if cfg == nil {
		cfg = smortyaml.Default()
	}
	ar := cfg.Reviews.AutoReview
	if ar.Enabled != nil && !*ar.Enabled {
		return false, "auto_review disabled in .smort.yaml"
	}
	if pr.Draft && (ar.Drafts == nil || !*ar.Drafts) {
		return false, "draft pull requests skipped by auto_review.drafts=false"
	}
	if len(ar.BaseBranches) > 0 && pr.Base.Ref != "" {
		matched := false
		for _, pat := range ar.BaseBranches {
			if ok, _ := doublestar.Match(pat, pr.Base.Ref); ok {
				matched = true
				break
			}
		}
		if !matched {
			return false, "base branch excluded by auto_review.base_branches"
		}
	}
	lowerTitle := strings.ToLower(pr.Title)
	for _, kw := range ar.IgnoreTitleKeywords {
		trimmed := strings.ToLower(strings.TrimSpace(kw))
		if trimmed != "" && strings.Contains(lowerTitle, trimmed) {
			return false, "title matches ignore_title_keywords"
		}
	}
	return true, ""
}
