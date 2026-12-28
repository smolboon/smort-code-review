// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package router

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// TaskTier selects between a fast low-latency model and a deep reasoning model.
type TaskTier string

const (
	TierFast     TaskTier = "fast"     // walkthroughs, chat Q&A, pre-merge checks
	TierFrontier TaskTier = "frontier" // defect hunting, deep review, unit tests
)

// Mode distinguishes platform-managed credentials from tenant BYOK keys.
type Mode string

const (
	ModeManaged Mode = "managed"
	ModeBYOK    Mode = "byok"
)

// PoolEndpoint describes one managed fallback endpoint.
type PoolEndpoint struct {
	Provider string
	BaseURL  string
	Model    string
	APIKey   string
}

// ManagedPool configures Smort's platform-managed tiered model endpoints.
type ManagedPool struct {
	Fast     PoolEndpoint
	Frontier PoolEndpoint
}

// TenantPolicy stores per-organization LLM routing and quota configuration.
type TenantPolicy struct {
	TenantID        string
	Mode            Mode
	Provider        string
	BaseURL         string
	FastModel       string
	FrontierModel   string
	EncryptedAPIKey string
	DailyTokenLimit int64 // 0 = unlimited
}

// ResolvedRoute is the concrete model endpoint selected for a request.
type ResolvedRoute struct {
	Mode     Mode
	Tier     TaskTier
	Provider string
	BaseURL  string
	Model    string
	APIKey   string
}

// Router resolves tiered LLM routes for tenants and enforces per-tenant daily quotas.
type Router struct {
	pool  ManagedPool
	vault *KeyVault

	mu       sync.Mutex
	usageDay string
	used     map[string]int64
}

// New builds a Router backed by a managed model pool and an optional BYOK KeyVault.
func New(pool ManagedPool, vault *KeyVault) *Router {
	return &Router{
		pool:  pool,
		vault: vault,
		used:  make(map[string]int64),
	}
}

// Resolve picks the concrete provider, model, and decrypted API key for tenant + tier.
func (r *Router) Resolve(policy TenantPolicy, tier TaskTier) (ResolvedRoute, error) {
	if err := r.CheckQuota(policy.TenantID, policy.DailyTokenLimit); err != nil {
		return ResolvedRoute{}, err
	}

	if policy.Mode == ModeBYOK {
		if strings.TrimSpace(policy.EncryptedAPIKey) == "" {
			return ResolvedRoute{}, fmt.Errorf("tenant %q BYOK policy has no encrypted_api_key", policy.TenantID)
		}
		if r.vault == nil {
			return ResolvedRoute{}, fmt.Errorf("BYOK vault is not configured")
		}
		apiKey, err := r.vault.Decrypt(policy.EncryptedAPIKey, policy.TenantID)
		if err != nil {
			return ResolvedRoute{}, err
		}
		model := policy.FrontierModel
		if tier == TierFast && strings.TrimSpace(policy.FastModel) != "" {
			model = policy.FastModel
		}
		if strings.TrimSpace(model) == "" {
			model = policy.FastModel
		}
		if strings.TrimSpace(model) == "" {
			return ResolvedRoute{}, fmt.Errorf("tenant %q BYOK policy has no model configured", policy.TenantID)
		}
		return ResolvedRoute{
			Mode:     ModeBYOK,
			Tier:     tier,
			Provider: policy.Provider,
			BaseURL:  policy.BaseURL,
			Model:    model,
			APIKey:   apiKey,
		}, nil
	}

	ep := r.pool.Frontier
	if tier == TierFast && r.pool.Fast.Model != "" {
		ep = r.pool.Fast
	}
	if ep.Model == "" {
		return ResolvedRoute{}, fmt.Errorf("managed pool has no model configured for tier %q", tier)
	}
	return ResolvedRoute{
		Mode:     ModeManaged,
		Tier:     tier,
		Provider: ep.Provider,
		BaseURL:  ep.BaseURL,
		Model:    ep.Model,
		APIKey:   ep.APIKey,
	}, nil
}

// CheckQuota returns an error when tenantID has reached dailyLimit (> 0) for the current UTC day.
func (r *Router) CheckQuota(tenantID string, dailyLimit int64) error {
	if dailyLimit <= 0 || tenantID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resetIfNewDayLocked(time.Now().UTC())
	if r.used[tenantID] >= dailyLimit {
		return fmt.Errorf("tenant %q exceeded daily token quota (%d/%d)", tenantID, r.used[tenantID], dailyLimit)
	}
	return nil
}

// RecordUsage attributes consumed tokens to tenantID for the current UTC day.
func (r *Router) RecordUsage(tenantID string, tokens int64) {
	if tenantID == "" || tokens <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resetIfNewDayLocked(time.Now().UTC())
	r.used[tenantID] += tokens
}

// DailyUsage returns tokens recorded today for tenantID.
func (r *Router) DailyUsage(tenantID string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resetIfNewDayLocked(time.Now().UTC())
	return r.used[tenantID]
}

func (r *Router) resetIfNewDayLocked(now time.Time) {
	today := now.Format("2006-01-02")
	if r.usageDay != today {
		r.usageDay = today
		r.used = make(map[string]int64)
	}
}
