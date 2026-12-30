// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/knowledge"
)

const (
	maxValidateBodyBytes = 64 * 1024
	maxLearningBodyBytes = 64 * 1024
)

var sortedAnalyzerTools = []string{
	"actionlint",
	"ast_grep",
	"biome",
	"eslint",
	"gitleaks",
	"golangci_lint",
	"hadolint",
	"ruff",
	"semgrep",
	"shellcheck",
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, s.metrics.FormatPrometheus())
}

func (s *Server) authorizeBearerToken(w http.ResponseWriter, r *http.Request) bool {
	expected := strings.TrimSpace(s.cfg.ServerToken)
	if expected == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server job API token not configured"})
		return false
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	scheme, token, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return false
	}
	token = strings.TrimSpace(token)
	if subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return false
	}
	return true
}

func (s *Server) authorizeLearnings(w http.ResponseWriter, r *http.Request) bool {
	if strings.TrimSpace(s.cfg.ServerToken) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server job API token not configured"})
		return false
	}
	if s.cfg.Learnings == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "learnings store not configured"})
		return false
	}
	return s.authorizeBearerToken(w, r)
}

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeBearerToken(w, r) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
		return
	}
	if len(body) > maxWebhookBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "job payload too large"})
		return
	}

	var job Job
	if err := json.Unmarshal(body, &job); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid job payload"})
		return
	}
	if strings.TrimSpace(job.Owner) == "" || strings.TrimSpace(job.Repo) == "" || strings.TrimSpace(string(job.Kind)) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "owner, repo, and kind are required"})
		return
	}
	if strings.TrimSpace(job.ID) == "" {
		job.ID = uuid.NewString()
	}

	supersede := job.Kind == JobReview || job.Kind == JobFullReview
	s.dispatchPRJob(r.Context(), w, job, supersede)
}

func (s *Server) handleValidateYAML(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxValidateBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"valid":  false,
			"errors": []string{"failed to read request body"},
		})
		return
	}
	if len(raw) > maxValidateBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"valid":  false,
			"errors": []string{"request body exceeds maximum size of 65536 bytes"},
		})
		return
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"valid":  false,
			"errors": []string{"request body is empty"},
		})
		return
	}

	yamlText := string(raw)
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(contentType, "application/json") {
		var req struct {
			YAML *string `json:"yaml"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"valid":  false,
				"errors": []string{"invalid JSON request body"},
			})
			return
		}
		if req.YAML == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"valid":  false,
				"errors": []string{"JSON body must include a string 'yaml' field"},
			})
			return
		}
		yamlText = *req.YAML
		if strings.TrimSpace(yamlText) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"valid":  false,
				"errors": []string{"yaml content is empty"},
			})
			return
		}
	}

	cfg, err := smortyaml.Parse([]byte(yamlText))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid":  false,
			"errors": []string{err.Error()},
		})
		return
	}

	language := strings.TrimSpace(cfg.Language)
	if language == "" {
		language = smortyaml.Default().Language
	}
	effort := strings.ToLower(strings.TrimSpace(cfg.Reviews.Effort))
	if effort == "" {
		effort = "medium"
	}
	enabledTools := make([]string, 0, len(sortedAnalyzerTools))
	for _, toolName := range sortedAnalyzerTools {
		if cfg.Reviews.Tools.ToolEnabled(toolName) {
			enabledTools = append(enabledTools, toolName)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"valid":  true,
		"errors": []string{},
		"summary": map[string]any{
			"language":      language,
			"profile":       cfg.EffectiveProfile(),
			"effort":        effort,
			"enabled_tools": enabledTools,
		},
	})
}

func (s *Server) handleListLearnings(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeLearnings(w, r) {
		return
	}
	q := r.URL.Query()
	items := s.cfg.Learnings.List(knowledge.ListFilter{
		Repo:  q.Get("repo"),
		Scope: q.Get("scope"),
		Query: q.Get("q"),
	})
	if items == nil {
		items = []knowledge.Learning{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"learnings": items,
	})
}

func (s *Server) handleCreateLearning(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeLearnings(w, r) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxLearningBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
		return
	}
	if len(raw) > maxLearningBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "learning payload too large"})
		return
	}
	var req struct {
		Scope    string `json:"scope"`
		Repo     string `json:"repo"`
		PathGlob string `json:"path_glob"`
		Rule     string `json:"rule"`
		Source   string `json:"source"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid learning payload"})
		return
	}
	if strings.TrimSpace(req.Rule) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "learning rule must not be empty"})
		return
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "api"
	}
	created, err := s.cfg.Learnings.Add(knowledge.Learning{
		Scope:    req.Scope,
		Repo:     req.Repo,
		PathGlob: req.PathGlob,
		Rule:     req.Rule,
		Source:   source,
	})
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "invalid path_glob") || strings.Contains(err.Error(), "must not be empty") {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleDeleteLearning(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeLearnings(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "learning id is required"})
		return
	}
	deleted, err := s.cfg.Learnings.Delete(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "learning not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}
