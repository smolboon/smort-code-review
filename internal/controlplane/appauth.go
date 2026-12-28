// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ParseRSAPrivateKeyPEM parses a PKCS#1 or PKCS#8 RSA private key PEM (GitHub App format).
func ParseRSAPrivateKeyPEM(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("invalid PEM private key")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse RSA private key: %w", err)
	}
	rsaKey, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("expected RSA private key, got %T", parsed)
	}
	return rsaKey, nil
}

// MintAppJWT creates an RS256 JWT valid for GitHub App authentication (<= 10 min).
func MintAppJWT(appID string, key *rsa.PrivateKey, now time.Time) (string, error) {
	if strings.TrimSpace(appID) == "" || key == nil {
		return "", fmt.Errorf("appID and RSA private key are required")
	}
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": appID,
	})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign app jwt: %w", err)
	}
	return signingInput + "." + enc.EncodeToString(sig), nil
}

type cachedInstallToken struct {
	token     string
	expiresAt time.Time
}

// AppTokenMinter exchanges a GitHub App private key for short-lived installation
// tokens and caches them until 2 minutes prior to expiry.
type AppTokenMinter struct {
	AppID      string
	PrivateKey *rsa.PrivateKey
	BaseURL    string
	HTTPClient *http.Client

	mu    sync.Mutex
	cache map[int64]cachedInstallToken
}

// InstallationToken returns a valid bearer token for installationID.
func (m *AppTokenMinter) InstallationToken(ctx context.Context, installationID int64) (string, error) {
	if m == nil || installationID <= 0 {
		return "", fmt.Errorf("valid token minter and installation ID are required")
	}
	now := time.Now()
	m.mu.Lock()
	if m.cache != nil {
		if entry, ok := m.cache[installationID]; ok && now.Add(2*time.Minute).Before(entry.expiresAt) {
			m.mu.Unlock()
			return entry.token, nil
		}
	}
	m.mu.Unlock()

	jwtToken, err := MintAppJWT(m.AppID, m.PrivateKey, now)
	if err != nil {
		return "", err
	}
	base := strings.TrimRight(m.BaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	url := fmt.Sprintf("%s/app/installations/%d/access_tokens", base, installationID)
	respBytes, err := postJSON(ctx, m.HTTPClient, http.MethodPost, url, map[string]string{
		"Authorization":        "Bearer " + jwtToken,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}, map[string]any{})
	if err != nil {
		return "", fmt.Errorf("exchange installation token: %w", err)
	}
	var resp struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil || resp.Token == "" {
		return "", fmt.Errorf("invalid installation token response")
	}

	m.mu.Lock()
	if m.cache == nil {
		m.cache = make(map[int64]cachedInstallToken)
	}
	m.cache[installationID] = cachedInstallToken{token: resp.Token, expiresAt: resp.ExpiresAt}
	m.mu.Unlock()
	return resp.Token, nil
}
