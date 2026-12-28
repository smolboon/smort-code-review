// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"fmt"
	"sync"
	"time"
)

// ActiveJob tracks an in-flight worker job for a pull request so a newer push
// can cancel/supersede it cleanly.
type ActiveJob struct {
	JobID     string
	ReceiptID string
	HeadSHA   string
	CreatedAt time.Time
}

// StateStore persists delivery deduplication keys, active PR jobs, and pause flags.
type StateStore interface {
	// RecordDelivery records a GitHub delivery ID; returns false if already seen.
	RecordDelivery(deliveryID string) bool
	SetActiveJob(owner, repo string, prNumber int, job ActiveJob) (previous *ActiveJob)
	GetActiveJob(owner, repo string, prNumber int) (ActiveJob, bool)
	ClearActiveJob(owner, repo string, prNumber int, jobID string)
	SetPaused(owner, repo string, prNumber int, paused bool)
	IsPaused(owner, repo string, prNumber int) bool
}

// MemoryStore is a concurrency-safe in-memory StateStore with bounded delivery cache.
type MemoryStore struct {
	mu            sync.Mutex
	deliveries    map[string]time.Time
	activeJobs    map[string]ActiveJob
	pausedPRs     map[string]bool
	maxDeliveries int
}

// NewMemoryStore initializes a bounded in-memory StateStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		deliveries:    make(map[string]time.Time),
		activeJobs:    make(map[string]ActiveJob),
		pausedPRs:     make(map[string]bool),
		maxDeliveries: 10000,
	}
}

func prKey(owner, repo string, prNumber int) string {
	return fmt.Sprintf("%s/%s#%d", owner, repo, prNumber)
}

func (s *MemoryStore) RecordDelivery(deliveryID string) bool {
	if deliveryID == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.deliveries[deliveryID]; exists {
		return false
	}
	if len(s.deliveries) >= s.maxDeliveries {
		cutoff := time.Now().Add(-1 * time.Hour)
		for k, ts := range s.deliveries {
			if ts.Before(cutoff) {
				delete(s.deliveries, k)
			}
		}
	}
	s.deliveries[deliveryID] = time.Now()
	return true
}

func (s *MemoryStore) SetActiveJob(owner, repo string, prNumber int, job ActiveJob) *ActiveJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := prKey(owner, repo, prNumber)
	var prev *ActiveJob
	if existing, ok := s.activeJobs[key]; ok {
		cp := existing
		prev = &cp
	}
	s.activeJobs[key] = job
	return prev
}

func (s *MemoryStore) GetActiveJob(owner, repo string, prNumber int) (ActiveJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.activeJobs[prKey(owner, repo, prNumber)]
	return job, ok
}

func (s *MemoryStore) ClearActiveJob(owner, repo string, prNumber int, jobID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := prKey(owner, repo, prNumber)
	if existing, ok := s.activeJobs[key]; ok && (jobID == "" || existing.JobID == jobID) {
		delete(s.activeJobs, key)
	}
}

func (s *MemoryStore) SetPaused(owner, repo string, prNumber int, paused bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := prKey(owner, repo, prNumber)
	if paused {
		s.pausedPRs[key] = true
	} else {
		delete(s.pausedPRs, key)
	}
}

func (s *MemoryStore) IsPaused(owner, repo string, prNumber int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pausedPRs[prKey(owner, repo, prNumber)]
}
