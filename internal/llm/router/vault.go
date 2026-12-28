// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package router provides Managed + BYOK tenant LLM routing, tiered fast vs.
// frontier model selection, daily token quotas, and AES-256-GCM key encryption.
package router

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
)

const sealedPrefix = "v1:"

// KeyVault encrypts and decrypts tenant BYOK API keys using AES-256-GCM.
type KeyVault struct {
	aead cipher.AEAD
}

// NewKeyVault builds a KeyVault from a 32-byte AES-256 master key.
func NewKeyVault(masterKey []byte) (*KeyVault, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("master key must be exactly 32 bytes (got %d)", len(masterKey))
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("init AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init GCM: %w", err)
	}
	return &KeyVault{aead: aead}, nil
}

// NewKeyVaultFromBase64 decodes a base64-encoded 32-byte master key.
func NewKeyVaultFromBase64(b64 string) (*KeyVault, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, fmt.Errorf("decode base64 master key: %w", err)
	}
	return NewKeyVault(raw)
}

// Encrypt seals plaintext with a fresh random 96-bit nonce and optional AAD (e.g. tenantID).
func (v *KeyVault) Encrypt(plaintext, aad string) (string, error) {
	if v == nil || v.aead == nil {
		return "", fmt.Errorf("key vault is not initialized")
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	ciphertext := v.aead.Seal(nonce, nonce, []byte(plaintext), []byte(aad))
	return sealedPrefix + base64.StdEncoding.EncodeToString(ciphertext), nil
}

// Decrypt unseals a v1 AES-256-GCM secret with matching AAD.
func (v *KeyVault) Decrypt(sealed, aad string) (string, error) {
	if v == nil || v.aead == nil {
		return "", fmt.Errorf("key vault is not initialized")
	}
	payload, ok := strings.CutPrefix(strings.TrimSpace(sealed), sealedPrefix)
	if !ok {
		return "", fmt.Errorf("unsupported ciphertext version")
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext: %w", err)
	}
	ns := v.aead.NonceSize()
	if len(raw) < ns {
		return "", fmt.Errorf("ciphertext truncated")
	}
	plain, err := v.aead.Open(nil, raw[:ns], raw[ns:], []byte(aad))
	if err != nil {
		return "", fmt.Errorf("decrypt key failed (invalid key or tenant context)")
	}
	return string(plain), nil
}
