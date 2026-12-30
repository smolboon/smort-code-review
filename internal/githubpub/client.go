// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package githubpub publishes Smort walkthroughs, batched inline review
// comments, Check Runs, and outdated-thread resolutions to GitHub via REST and
// GraphQL without external SDK dependencies.
package githubpub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultBaseURL    = "https://api.github.com"
	defaultGraphQLURL = "https://api.github.com/graphql"
	defaultUserAgent  = "smort-code-review"
	apiVersion        = "2022-11-28"
)

// APIError captures a non-2xx GitHub HTTP response.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github api HTTP %d: %s", e.StatusCode, e.Message)
}

// IsUnprocessable reports whether err is a GitHub HTTP 422 validation error
// (commonly returned when an inline review line falls outside the PR diff hunk).
func IsUnprocessable(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity
}

// Client talks to GitHub's REST and GraphQL APIs using a bearer token
// (GitHub App installation token, GITHUB_TOKEN, or PAT).
type Client struct {
	BaseURL    string
	GraphQLURL string
	Token      string
	UserAgent  string
	HTTPClient *http.Client
}

// NewClient creates a GitHub API client authenticated with token.
func NewClient(token string) *Client {
	return &Client{
		BaseURL:    defaultBaseURL,
		GraphQLURL: defaultGraphQLURL,
		Token:      token,
		UserAgent:  defaultUserAgent,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Client) baseURL() string {
	if strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return defaultBaseURL
}

func (c *Client) graphqlURL() string {
	if strings.TrimSpace(c.GraphQLURL) != "" {
		return c.GraphQLURL
	}
	return defaultGraphQLURL
}

func (c *Client) doJSON(ctx context.Context, method, fullURL string, reqBody, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	ua := c.UserAgent
	if ua == "" {
		ua = defaultUserAgent
	}
	req.Header.Set("User-Agent", ua)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBytes))
		var ghErr struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(respBytes, &ghErr) == nil && ghErr.Message != "" {
			msg = ghErr.Message
		}
		return &APIError{StatusCode: resp.StatusCode, Message: msg}
	}
	if out != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// IssueComment represents a top-level PR / issue comment.
type IssueComment struct {
	ID      int64  `json:"id"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	User    struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

// ReviewComment represents an existing inline PR review comment.
type ReviewComment struct {
	ID           int64  `json:"id"`
	Path         string `json:"path"`
	Line         int    `json:"line"`
	OriginalLine int    `json:"original_line"`
	StartLine    int    `json:"start_line"`
	Body         string `json:"body"`
}

// InlineReviewComment is one comment in a CreatePullRequestReview payload.
type InlineReviewComment struct {
	Path      string `json:"path"`
	Body      string `json:"body"`
	Line      int    `json:"line"`
	StartLine int    `json:"start_line,omitempty"`
	Side      string `json:"side,omitempty"`
	StartSide string `json:"start_side,omitempty"`
}

// CreateReviewRequest posts a batch of inline comments on a pull request.
type CreateReviewRequest struct {
	CommitID string                `json:"commit_id,omitempty"`
	Event    string                `json:"event"` // COMMENT
	Body     string                `json:"body,omitempty"`
	Comments []InlineReviewComment `json:"comments"`
}

// CheckRunOutput holds GitHub Check Run title and Markdown summary.
type CheckRunOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Text    string `json:"text,omitempty"`
}

// CheckRunRequest creates or updates a GitHub Check Run.
type CheckRunRequest struct {
	Name       string          `json:"name,omitempty"`
	HeadSHA    string          `json:"head_sha,omitempty"`
	Status     string          `json:"status,omitempty"`     // queued | in_progress | completed
	Conclusion string          `json:"conclusion,omitempty"` // success | neutral | failure | skipped
	DetailsURL string          `json:"details_url,omitempty"`
	Output     *CheckRunOutput `json:"output,omitempty"`
}

// CheckRunResponse holds the GitHub Check Run identifier and URL.
type CheckRunResponse struct {
	ID      int64  `json:"id"`
	HTMLURL string `json:"html_url"`
}

// ReviewThread represents a PR review thread returned by GraphQL.
type ReviewThread struct {
	ID           string
	IsResolved   bool
	IsOutdated   bool
	RootBody     string
	RootAuthor   string
	RootIsBotApp bool
}

// PullRequestFile describes one changed file returned by GitHub's PR files endpoint.
type PullRequestFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename,omitempty"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Patch            string `json:"patch,omitempty"`
}

// IssueLabel represents a GitHub label attached to an issue.
type IssueLabel struct {
	Name string `json:"name"`
}

// Issue represents a GitHub issue returned by the REST issues endpoint.
type Issue struct {
	Number  int          `json:"number"`
	Title   string       `json:"title"`
	Body    string       `json:"body"`
	State   string       `json:"state"`
	HTMLURL string       `json:"html_url"`
	Labels  []IssueLabel `json:"labels,omitempty"`
}

// GetIssue fetches a single GitHub issue by repository and number.
func (c *Client) GetIssue(ctx context.Context, owner, repo string, number int) (*Issue, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(repo) == "" || number <= 0 {
		return nil, fmt.Errorf("owner, repo, and positive issue number are required")
	}
	url := fmt.Sprintf("%s/repos/%s/%s/issues/%d", c.baseURL(), owner, repo, number)
	var iss Issue
	if err := c.doJSON(ctx, http.MethodGet, url, nil, &iss); err != nil {
		return nil, err
	}
	if iss.Number == 0 && strings.TrimSpace(iss.Title) == "" {
		return nil, fmt.Errorf("empty issue response for %s/%s#%d", owner, repo, number)
	}
	return &iss, nil
}

// UpdatePullRequestBody updates a pull request's title and/or body via PATCH,
// sending only non-empty fields.
func (c *Client) UpdatePullRequestBody(ctx context.Context, owner, repo string, prNumber int, title, body string) error {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(repo) == "" || prNumber <= 0 {
		return fmt.Errorf("owner, repo, and positive PR number are required")
	}
	payload := make(map[string]string, 2)
	if trimmedTitle := strings.TrimSpace(title); trimmedTitle != "" {
		payload["title"] = trimmedTitle
	}
	if strings.TrimSpace(body) != "" {
		payload["body"] = body
	}
	if len(payload) == 0 {
		return nil
	}
	url := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", c.baseURL(), owner, repo, prNumber)
	return c.doJSON(ctx, http.MethodPatch, url, payload, nil)
}

// ListPullRequestFiles fetches changed files and patches on a pull request.
func (c *Client) ListPullRequestFiles(ctx context.Context, owner, repo string, prNumber int) ([]PullRequestFile, error) {
	var all []PullRequestFile
	for page := 1; page <= 5; page++ {
		url := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/files?per_page=100&page=%d", c.baseURL(), owner, repo, prNumber, page)
		var batch []PullRequestFile
		if err := c.doJSON(ctx, http.MethodGet, url, nil, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// ReplyToReviewComment posts a reply directly inside an existing PR inline review thread.
func (c *Client) ReplyToReviewComment(ctx context.Context, owner, repo string, prNumber int, commentID int64, body string) (ReviewComment, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments/%d/replies", c.baseURL(), owner, repo, prNumber, commentID)
	var res ReviewComment
	err := c.doJSON(ctx, http.MethodPost, url, map[string]string{"body": body}, &res)
	return res, err
}

// AddIssueCommentReaction adds an emoji reaction (e.g. "eyes", "+1") to an issue/PR comment.
func (c *Client) AddIssueCommentReaction(ctx context.Context, owner, repo string, commentID int64, content string) error {
	url := fmt.Sprintf("%s/repos/%s/%s/issues/comments/%d/reactions", c.baseURL(), owner, repo, commentID)
	return c.doJSON(ctx, http.MethodPost, url, map[string]string{"content": content}, nil)
}

// AddReviewCommentReaction adds an emoji reaction to an inline PR review comment.
func (c *Client) AddReviewCommentReaction(ctx context.Context, owner, repo string, commentID int64, content string) error {
	url := fmt.Sprintf("%s/repos/%s/%s/pulls/comments/%d/reactions", c.baseURL(), owner, repo, commentID)
	return c.doJSON(ctx, http.MethodPost, url, map[string]string{"content": content}, nil)
}

// ListIssueComments fetches top-level PR comments (up to 100 per page, capped at 5 pages).
func (c *Client) ListIssueComments(ctx context.Context, owner, repo string, prNumber int) ([]IssueComment, error) {
	var all []IssueComment
	for page := 1; page <= 5; page++ {
		url := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments?per_page=100&page=%d", c.baseURL(), owner, repo, prNumber, page)
		var batch []IssueComment
		if err := c.doJSON(ctx, http.MethodGet, url, nil, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// CreateIssueComment creates a top-level PR comment.
func (c *Client) CreateIssueComment(ctx context.Context, owner, repo string, prNumber int, body string) (IssueComment, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", c.baseURL(), owner, repo, prNumber)
	var res IssueComment
	err := c.doJSON(ctx, http.MethodPost, url, map[string]string{"body": body}, &res)
	return res, err
}

// UpdateIssueComment updates an existing top-level PR comment in place.
func (c *Client) UpdateIssueComment(ctx context.Context, owner, repo string, commentID int64, body string) (IssueComment, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/issues/comments/%d", c.baseURL(), owner, repo, commentID)
	var res IssueComment
	err := c.doJSON(ctx, http.MethodPatch, url, map[string]string{"body": body}, &res)
	return res, err
}

// ListReviewComments lists existing inline review comments on a PR.
func (c *Client) ListReviewComments(ctx context.Context, owner, repo string, prNumber int) ([]ReviewComment, error) {
	var all []ReviewComment
	for page := 1; page <= 5; page++ {
		url := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments?per_page=100&page=%d", c.baseURL(), owner, repo, prNumber, page)
		var batch []ReviewComment
		if err := c.doJSON(ctx, http.MethodGet, url, nil, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// CreatePullRequestReview creates a batched PR review with inline comments.
func (c *Client) CreatePullRequestReview(ctx context.Context, owner, repo string, prNumber int, req CreateReviewRequest) error {
	url := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/reviews", c.baseURL(), owner, repo, prNumber)
	return c.doJSON(ctx, http.MethodPost, url, req, nil)
}

// CreateCheckRun creates a new GitHub Check Run on HeadSHA.
func (c *Client) CreateCheckRun(ctx context.Context, owner, repo string, req CheckRunRequest) (CheckRunResponse, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/check-runs", c.baseURL(), owner, repo)
	var res CheckRunResponse
	err := c.doJSON(ctx, http.MethodPost, url, req, &res)
	return res, err
}

// UpdateCheckRun updates an existing GitHub Check Run by ID.
func (c *Client) UpdateCheckRun(ctx context.Context, owner, repo string, checkRunID int64, req CheckRunRequest) (CheckRunResponse, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/check-runs/%d", c.baseURL(), owner, repo, checkRunID)
	var res CheckRunResponse
	err := c.doJSON(ctx, http.MethodPatch, url, req, &res)
	return res, err
}

// ListReviewThreads fetches review threads on a pull request via GraphQL so
// outdated Smort threads can be resolved safely.
func (c *Client) ListReviewThreads(ctx context.Context, owner, repo string, prNumber int) ([]ReviewThread, error) {
	const query = `query($owner: String!, $repo: String!, $number: Int!) {
  repository(owner: $owner, name: $repo) {
    pullRequest(number: $number) {
      reviewThreads(first: 100) {
        nodes {
          id
          isResolved
          isOutdated
          comments(first: 1) {
            nodes {
              body
              author {
                __typename
                login
              }
            }
          }
        }
      }
    }
  }
}`
	payload := map[string]any{
		"query": query,
		"variables": map[string]any{
			"owner":  owner,
			"repo":   repo,
			"number": prNumber,
		},
	}
	var resp struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						Nodes []struct {
							ID         string `json:"id"`
							IsResolved bool   `json:"isResolved"`
							IsOutdated bool   `json:"isOutdated"`
							Comments   struct {
								Nodes []struct {
									Body   string `json:"body"`
									Author struct {
										TypeName string `json:"__typename"`
										Login    string `json:"login"`
									} `json:"author"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.doJSON(ctx, http.MethodPost, c.graphqlURL(), payload, &resp); err != nil {
		return nil, err
	}
	if len(resp.Errors) > 0 {
		return nil, fmt.Errorf("github graphql error: %s", resp.Errors[0].Message)
	}
	nodes := resp.Data.Repository.PullRequest.ReviewThreads.Nodes
	out := make([]ReviewThread, 0, len(nodes))
	for _, n := range nodes {
		rt := ReviewThread{
			ID:         n.ID,
			IsResolved: n.IsResolved,
			IsOutdated: n.IsOutdated,
		}
		if len(n.Comments.Nodes) > 0 {
			c0 := n.Comments.Nodes[0]
			rt.RootBody = c0.Body
			rt.RootAuthor = c0.Author.Login
			rt.RootIsBotApp = c0.Author.TypeName == "Bot"
		}
		out = append(out, rt)
	}
	return out, nil
}

// ResolveReviewThread marks a pull request review thread as resolved via GraphQL.
func (c *Client) ResolveReviewThread(ctx context.Context, threadID string) error {
	const mutation = `mutation($threadId: ID!) {
  resolveReviewThread(input: {threadId: $threadId}) {
    thread {
      id
      isResolved
    }
  }
}`
	payload := map[string]any{
		"query":     mutation,
		"variables": map[string]any{"threadId": threadID},
	}
	var resp struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.doJSON(ctx, http.MethodPost, c.graphqlURL(), payload, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		return fmt.Errorf("resolveReviewThread error: %s", resp.Errors[0].Message)
	}
	return nil
}
