// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// JobKind identifies the worker execution task.
type JobKind string

const (
	JobReview             JobKind = "review"
	JobFullReview         JobKind = "full_review"
	JobSummary            JobKind = "summary"
	JobChat               JobKind = "chat"
	JobResolve            JobKind = "resolve"
	JobGenerateDiagram    JobKind = "generate_sequence_diagram"
	JobGenerateDocstrings JobKind = "generate_docstrings"
	JobGenerateUnitTests  JobKind = "generate_unit_tests"
	JobRemember           JobKind = "remember"
)

// Job is the JSON contract passed from the control plane to smort-worker.
type Job struct {
	ID             string  `json:"id"`
	Kind           JobKind `json:"kind"`
	DeliveryID     string  `json:"delivery_id,omitempty"`
	InstallationID int64   `json:"installation_id,omitempty"`
	Owner          string  `json:"owner"`
	Repo           string  `json:"repo"`
	PRNumber       int     `json:"pr_number"`
	BaseRef        string  `json:"base_ref,omitempty"`
	BaseSHA        string  `json:"base_sha,omitempty"`
	HeadRef        string  `json:"head_ref,omitempty"`
	HeadSHA        string  `json:"head_sha,omitempty"`
	PRTitle        string  `json:"pr_title,omitempty"`
	PRBody         string  `json:"pr_body,omitempty"`
	CommentID      int64   `json:"comment_id,omitempty"`
	CommentAuthor  string  `json:"comment_author,omitempty"`
	CommentPath    string  `json:"comment_path,omitempty"`
	DiffHunk       string  `json:"diff_hunk,omitempty"`
	Prompt         string  `json:"prompt,omitempty"`
	CheckRunID     int64   `json:"check_run_id,omitempty"`
}

// DispatchReceipt identifies a dispatched worker execution.
type DispatchReceipt struct {
	Driver    string `json:"driver"`
	ReceiptID string `json:"receipt_id"`
}

// Dispatcher schedules ephemeral worker jobs and optionally cancels superseded ones.
type Dispatcher interface {
	Dispatch(ctx context.Context, job Job) (DispatchReceipt, error)
	Cancel(ctx context.Context, receiptID string) error
}

// LocalDispatcher invokes a Go callback directly (used by self-hosted mode and tests).
type LocalDispatcher struct {
	OnDispatch func(ctx context.Context, job Job) error
	OnCancel   func(ctx context.Context, receiptID string) error
}

func (d *LocalDispatcher) Dispatch(ctx context.Context, job Job) (DispatchReceipt, error) {
	if d.OnDispatch != nil {
		if err := d.OnDispatch(ctx, job); err != nil {
			return DispatchReceipt{}, err
		}
	}
	return DispatchReceipt{Driver: "local", ReceiptID: job.ID}, nil
}

func (d *LocalDispatcher) Cancel(ctx context.Context, receiptID string) error {
	if d.OnCancel != nil {
		return d.OnCancel(ctx, receiptID)
	}
	return nil
}

// GitHubActionsDispatcher triggers a repository_dispatch event so repositories
// can run smort-worker on GitHub-hosted runners with zero extra infrastructure.
type GitHubActionsDispatcher struct {
	BaseURL    string
	Token      string
	EventType  string
	HTTPClient *http.Client
}

func (d *GitHubActionsDispatcher) Dispatch(ctx context.Context, job Job) (DispatchReceipt, error) {
	base := strings.TrimRight(d.BaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	eventType := d.EventType
	if eventType == "" {
		eventType = "smort_review_job"
	}
	url := fmt.Sprintf("%s/repos/%s/%s/dispatches", base, job.Owner, job.Repo)
	payload := map[string]any{
		"event_type":     eventType,
		"client_payload": job,
	}
	if _, err := postJSON(ctx, d.HTTPClient, http.MethodPost, url, map[string]string{
		"Authorization":        "Bearer " + d.Token,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}, payload); err != nil {
		return DispatchReceipt{}, fmt.Errorf("github-actions dispatch: %w", err)
	}
	return DispatchReceipt{Driver: "github-actions", ReceiptID: job.ID}, nil
}

func (d *GitHubActionsDispatcher) Cancel(_ context.Context, _ string) error {
	// GitHub Actions concurrency groups handle cancellation declaratively.
	return nil
}

// FlyMachinesDispatcher spawns a scale-to-zero Fly.io Machine with auto_destroy=true
// running ghcr.io/smolboon/smort-code-review:worker for each job.
type FlyMachinesDispatcher struct {
	APIBaseURL string // default https://api.machines.dev
	APIToken   string
	AppName    string
	Image      string // default ghcr.io/smolboon/smort-code-review:worker
	Region     string
	HTTPClient *http.Client
}

func (d *FlyMachinesDispatcher) Dispatch(ctx context.Context, job Job) (DispatchReceipt, error) {
	base := strings.TrimRight(d.APIBaseURL, "/")
	if base == "" {
		base = "https://api.machines.dev"
	}
	image := d.Image
	if image == "" {
		image = "ghcr.io/smolboon/smort-code-review:worker"
	}
	jobJSON, err := json.Marshal(job)
	if err != nil {
		return DispatchReceipt{}, err
	}
	body := map[string]any{
		"name":   "smort-" + job.ID,
		"region": d.Region,
		"config": map[string]any{
			"image":        image,
			"auto_destroy": true,
			"restart":      map[string]any{"policy": "no"},
			"env": map[string]string{
				"SMORT_JOB_JSON": string(jobJSON),
			},
		},
	}
	url := fmt.Sprintf("%s/v1/apps/%s/machines", base, d.AppName)
	respBytes, err := postJSON(ctx, d.HTTPClient, http.MethodPost, url, map[string]string{
		"Authorization": "Bearer " + d.APIToken,
	}, body)
	if err != nil {
		return DispatchReceipt{}, fmt.Errorf("fly machines dispatch: %w", err)
	}
	var res struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(respBytes, &res)
	receiptID := res.ID
	if receiptID == "" {
		receiptID = job.ID
	}
	return DispatchReceipt{Driver: "fly", ReceiptID: receiptID}, nil
}

func (d *FlyMachinesDispatcher) Cancel(ctx context.Context, receiptID string) error {
	if receiptID == "" || d.AppName == "" {
		return nil
	}
	base := strings.TrimRight(d.APIBaseURL, "/")
	if base == "" {
		base = "https://api.machines.dev"
	}
	url := fmt.Sprintf("%s/v1/apps/%s/machines/%s?force=true", base, d.AppName, receiptID)
	_, err := postJSON(ctx, d.HTTPClient, http.MethodDelete, url, map[string]string{
		"Authorization": "Bearer " + d.APIToken,
	}, nil)
	return err
}

// CloudRunJobsDispatcher triggers an ephemeral Google Cloud Run Job execution.
type CloudRunJobsDispatcher struct {
	RunURL     string // e.g. https://us-central1-run.googleapis.com/v2/projects/{p}/locations/{r}/jobs/smort-worker:run
	AuthToken  string
	HTTPClient *http.Client
}

func (d *CloudRunJobsDispatcher) Dispatch(ctx context.Context, job Job) (DispatchReceipt, error) {
	if strings.TrimSpace(d.RunURL) == "" {
		return DispatchReceipt{}, fmt.Errorf("cloudrun RunURL is required")
	}
	jobJSON, err := json.Marshal(job)
	if err != nil {
		return DispatchReceipt{}, err
	}
	body := map[string]any{
		"overrides": map[string]any{
			"containerOverrides": []map[string]any{
				{
					"env": []map[string]string{
						{"name": "SMORT_JOB_JSON", "value": string(jobJSON)},
					},
				},
			},
		},
	}
	respBytes, err := postJSON(ctx, d.HTTPClient, http.MethodPost, d.RunURL, map[string]string{
		"Authorization": "Bearer " + d.AuthToken,
	}, body)
	if err != nil {
		return DispatchReceipt{}, fmt.Errorf("cloudrun dispatch: %w", err)
	}
	var res struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(respBytes, &res)
	receiptID := res.Name
	if receiptID == "" {
		receiptID = job.ID
	}
	return DispatchReceipt{Driver: "cloudrun", ReceiptID: receiptID}, nil
}

func (d *CloudRunJobsDispatcher) Cancel(_ context.Context, _ string) error {
	return nil
}

func postJSON(ctx context.Context, hc *http.Client, method, url string, headers map[string]string, payload any) ([]byte, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return respBytes, nil
}
