// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package knowledge manages persistent team and repository review learnings
// with hybrid path-glob and token-similarity retrieval.
package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/smolboon/smort-code-review/internal/smorthome"
)

const (
	ScopeRepo   = "repo"
	ScopeOrg    = "org"
	ScopeGlobal = "global"

	defaultFilename = "learnings.json"
	defaultTopK     = 8
)

// Learning represents one durable review convention or false-positive suppression.
type Learning struct {
	ID        string    `json:"id"`
	Scope     string    `json:"scope"` // repo | org | global
	Repo      string    `json:"repo,omitempty"`
	PathGlob  string    `json:"path_glob,omitempty"`
	Rule      string    `json:"rule"`
	Source    string    `json:"source,omitempty"` // cli | pr_reply | remember_cmd | ide_fp | dashboard
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ListFilter narrows stored learnings.
type ListFilter struct {
	Scope string
	Repo  string
	Query string
}

// RetrieveQuery requests the top-K learnings relevant to a set of changed files and context.
type RetrieveQuery struct {
	Repo         string
	ChangedPaths []string
	ContextText  string
	TopK         int
}

// ScoredLearning pairs a Learning with its deterministic relevance score.
type ScoredLearning struct {
	Learning Learning
	Score    float64
}

type persistedFile struct {
	Version   int        `json:"version"`
	Learnings []Learning `json:"learnings"`
}

// Store is a concurrency-safe persistent store for review learnings backed by
// an atomic JSON file (typically ~/.smort/learnings.json).
type Store struct {
	mu        sync.RWMutex
	path      string
	learnings []Learning
}

// DefaultPath returns ~/.smort/learnings.json (respecting SMORT_HOME).
func DefaultPath() (string, error) {
	dir, err := smorthome.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, defaultFilename), nil
}

// OpenDefault opens or initializes ~/.smort/learnings.json.
func OpenDefault() (*Store, error) {
	path, err := DefaultPath()
	if err != nil {
		return nil, err
	}
	return Open(path)
}

// Open loads an existing learnings store from path, or prepares an empty store
// if the file does not yet exist.
func Open(path string) (*Store, error) {
	st := &Store{path: path}
	if path == "" {
		return st, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, fmt.Errorf("read learnings store %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return st, nil
	}
	var pf persistedFile
	if err := json.Unmarshal(raw, &pf); err != nil {
		return nil, fmt.Errorf("parse learnings store %s: %w", path, err)
	}
	st.learnings = pf.Learnings
	return st, nil
}

// Add inserts or deduplicates a learning and persists the store atomically.
func (s *Store) Add(l Learning) (Learning, error) {
	l.Rule = strings.TrimSpace(l.Rule)
	if l.Rule == "" {
		return Learning{}, fmt.Errorf("learning rule must not be empty")
	}
	l.Scope = normalizeScope(l.Scope)
	l.Repo = strings.TrimSpace(l.Repo)
	l.PathGlob = strings.TrimSpace(l.PathGlob)
	if l.PathGlob != "" && !doublestar.ValidatePattern(l.PathGlob) {
		return Learning{}, fmt.Errorf("invalid path_glob %q", l.PathGlob)
	}
	if l.Source == "" {
		l.Source = "cli"
	}

	now := time.Now().UTC()
	if l.ID == "" {
		l.ID = computeLearningID(l)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.learnings {
		if s.learnings[i].ID == l.ID {
			s.learnings[i].Rule = l.Rule
			s.learnings[i].Source = l.Source
			s.learnings[i].UpdatedAt = now
			updated := s.learnings[i]
			if err := s.saveLocked(); err != nil {
				return Learning{}, err
			}
			return updated, nil
		}
	}

	l.CreatedAt = now
	l.UpdatedAt = now
	s.learnings = append(s.learnings, l)
	if err := s.saveLocked(); err != nil {
		return Learning{}, err
	}
	return l, nil
}

// Delete removes a learning by ID. Returns true when a matching entry was removed.
func (s *Store) Delete(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.learnings {
		if l.ID == id {
			s.learnings = slices.Delete(s.learnings, i, i+1)
			if err := s.saveLocked(); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	return false, nil
}

// List returns stored learnings matching filter in deterministic newest-first order.
func (s *Store) List(filter ListFilter) []Learning {
	s.mu.RLock()
	defer s.mu.RUnlock()

	scopeFilter := strings.ToLower(strings.TrimSpace(filter.Scope))
	repoFilter := strings.ToLower(strings.TrimSpace(filter.Repo))
	queryFilter := strings.ToLower(strings.TrimSpace(filter.Query))

	var out []Learning
	for _, l := range s.learnings {
		if scopeFilter != "" && strings.ToLower(l.Scope) != scopeFilter {
			continue
		}
		if repoFilter != "" && strings.ToLower(l.Repo) != repoFilter {
			continue
		}
		if queryFilter != "" {
			hay := strings.ToLower(l.Rule + " " + l.PathGlob + " " + l.Repo)
			if !strings.Contains(hay, queryFilter) {
				continue
			}
		}
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b Learning) int {
		if !a.CreatedAt.Equal(b.CreatedAt) {
			if a.CreatedAt.After(b.CreatedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Retrieve scores and selects up to TopK learnings relevant to q using hybrid
// repo-scope filtering, path-glob matching, and token similarity.
func (s *Store) Retrieve(q RetrieveQuery) []ScoredLearning {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	items := slices.Clone(s.learnings)
	s.mu.RUnlock()
	if len(items) == 0 {
		return nil
	}

	topK := q.TopK
	if topK <= 0 {
		topK = defaultTopK
	}
	queryTokens := tokenize(strings.Join(q.ChangedPaths, " ") + " " + q.ContextText)
	repoNorm := strings.ToLower(strings.TrimSpace(q.Repo))

	var scored []ScoredLearning
	for _, l := range items {
		// Repo-scoped learnings apply only to their owning repository when Repo is specified.
		if l.Scope == ScopeRepo && l.Repo != "" && repoNorm != "" && strings.ToLower(l.Repo) != repoNorm {
			continue
		}

		// When a path glob is set and ChangedPaths are supplied, require a match.
		pathMatched := false
		if l.PathGlob != "" {
			if len(q.ChangedPaths) == 0 {
				continue
			}
			for _, p := range q.ChangedPaths {
				if ok, _ := doublestar.Match(strings.ToLower(l.PathGlob), strings.ToLower(filepath.ToSlash(p))); ok {
					pathMatched = true
					break
				}
			}
			if !pathMatched {
				continue
			}
		}

		score := 1.0
		if l.Scope == ScopeRepo {
			score += 1.0
		} else if l.Scope == ScopeOrg {
			score += 0.5
		}
		if pathMatched {
			score += 2.0
		}
		ruleTokens := tokenize(l.Rule + " " + l.PathGlob)
		score += jaccardOverlap(queryTokens, ruleTokens) * 3.0

		scored = append(scored, ScoredLearning{Learning: l, Score: score})
	}

	slices.SortFunc(scored, func(a, b ScoredLearning) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Learning.ID, b.Learning.ID)
	})
	if len(scored) > topK {
		scored = scored[:topK]
	}
	return scored
}

// FormatPromptContext renders selected learnings into a deterministic XML block
// for injection into review and chat prompts.
func FormatPromptContext(items []ScoredLearning) string {
	if len(items) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<team_learnings>\n")
	sb.WriteString("Apply these previously confirmed team conventions and false-positive suppressions where relevant:\n")
	for _, item := range items {
		l := item.Learning
		fmt.Fprintf(&sb, "- [%s", l.ID)
		if l.PathGlob != "" {
			fmt.Fprintf(&sb, " path=%q", l.PathGlob)
		}
		fmt.Fprintf(&sb, "] %s\n", l.Rule)
	}
	sb.WriteString("</team_learnings>")
	return sb.String()
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create learnings directory: %w", err)
	}
	data, err := json.MarshalIndent(persistedFile{Version: 1, Learnings: s.learnings}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal learnings: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".learnings-*")
	if err != nil {
		return fmt.Errorf("create temp learnings file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, s.path)
}

func normalizeScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case ScopeOrg:
		return ScopeOrg
	case ScopeGlobal:
		return ScopeGlobal
	default:
		return ScopeRepo
	}
}

func computeLearningID(l Learning) string {
	h := sha256.New()
	for _, part := range []string{
		strings.ToLower(l.Scope),
		strings.ToLower(l.Repo),
		strings.ToLower(l.PathGlob),
		strings.ToLower(l.Rule),
	} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return "lrn_" + hex.EncodeToString(h.Sum(nil))[:12]
}

func tokenize(text string) map[string]struct{} {
	out := make(map[string]struct{})
	var buf strings.Builder
	flush := func() {
		if buf.Len() >= 2 {
			out[buf.String()] = struct{}{}
		}
		buf.Reset()
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			buf.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func jaccardOverlap(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
