// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package router

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func TestKeyVaultEncryptDecryptAndTenantBinding(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	vault, err := NewKeyVaultFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatalf("NewKeyVaultFromBase64: %v", err)
	}

	sealed, err := vault.Encrypt("sk-tenant-secret-123", "org-alpha")
	if err != nil || !strings.HasPrefix(sealed, "v1:") || strings.Contains(sealed, "sk-tenant") {
		t.Fatalf("Encrypt = (%q, %v)", sealed, err)
	}

	plain, err := vault.Decrypt(sealed, "org-alpha")
	if err != nil || plain != "sk-tenant-secret-123" {
		t.Fatalf("Decrypt = (%q, %v)", plain, err)
	}

	// Wrong AAD (cross-tenant replay attempt) must fail decryption.
	if _, err := vault.Decrypt(sealed, "org-beta"); err == nil {
		t.Fatal("expected AAD mismatch error across tenants")
	}
	if _, err := vault.Decrypt("v2:bad", "org-alpha"); err == nil {
		t.Fatal("expected unsupported version error")
	}
	if _, err := NewKeyVault([]byte("short")); err == nil {
		t.Fatal("expected invalid master key length error")
	}
}

func TestRouterTieredManagedBYOKAndQuotas(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	vault, err := NewKeyVault(key)
	if err != nil {
		t.Fatal(err)
	}

	r := New(ManagedPool{
		Fast:     PoolEndpoint{Provider: "anthropic", Model: "claude-haiku-4-5", APIKey: "managed-fast"},
		Frontier: PoolEndpoint{Provider: "anthropic", Model: "claude-opus-4-6", APIKey: "managed-frontier"},
	}, vault)

	// Managed fast vs frontier routing.
	fastRoute, err := r.Resolve(TenantPolicy{TenantID: "org-1", Mode: ModeManaged}, TierFast)
	if err != nil || fastRoute.Model != "claude-haiku-4-5" || fastRoute.APIKey != "managed-fast" {
		t.Fatalf("fast managed route = (%+v, %v)", fastRoute, err)
	}
	deepRoute, err := r.Resolve(TenantPolicy{TenantID: "org-1", Mode: ModeManaged}, TierFrontier)
	if err != nil || deepRoute.Model != "claude-opus-4-6" {
		t.Fatalf("frontier managed route = (%+v, %v)", deepRoute, err)
	}

	// BYOK decrypts tenant secret cleanly.
	sealed, err := vault.Encrypt("sk-byok-key", "org-2")
	if err != nil {
		t.Fatal(err)
	}
	byokPolicy := TenantPolicy{
		TenantID:        "org-2",
		Mode:            ModeBYOK,
		Provider:        "openai",
		FastModel:       "gpt-5-mini",
		FrontierModel:   "gpt-5.4",
		EncryptedAPIKey: sealed,
		DailyTokenLimit: 1000,
	}
	byokRoute, err := r.Resolve(byokPolicy, TierFrontier)
	if err != nil || byokRoute.APIKey != "sk-byok-key" || byokRoute.Model != "gpt-5.4" {
		t.Fatalf("byok route = (%+v, %v)", byokRoute, err)
	}

	// Daily quota enforcement.
	r.RecordUsage("org-2", 600)
	if r.DailyUsage("org-2") != 600 {
		t.Fatalf("DailyUsage = %d, want 600", r.DailyUsage("org-2"))
	}
	r.RecordUsage("org-2", 500)
	if _, err := r.Resolve(byokPolicy, TierFast); err == nil || !strings.Contains(err.Error(), "daily token quota") {
		t.Fatalf("expected quota exceeded error, got %v", err)
	}

	// Missing key errors cleanly.
	if _, err := r.Resolve(TenantPolicy{TenantID: "org-3", Mode: ModeBYOK}, TierFast); err == nil {
		t.Error("expected missing encrypted_api_key error")
	}
}
