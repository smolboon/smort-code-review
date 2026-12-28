-- SPDX-License-Identifier: Apache-2.0
-- Copyright 2026 smolboon / smort-code-review Contributors

-- Phase 5 PostgreSQL + pgvector schema for hosted & self-hosted Smort deployments.
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS installations (
  id BIGINT PRIMARY KEY,
  account_login TEXT NOT NULL,
  account_type TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS repositories (
  id BIGSERIAL PRIMARY KEY,
  installation_id BIGINT NOT NULL REFERENCES installations(id) ON DELETE CASCADE,
  full_name TEXT NOT NULL UNIQUE,
  auto_review_enabled BOOLEAN NOT NULL DEFAULT TRUE,
  paused_prs JSONB NOT NULL DEFAULT '[]'::jsonb,
  config_override JSONB NOT NULL DEFAULT '{}'::jsonb,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS learnings (
  id TEXT PRIMARY KEY,
  installation_id BIGINT REFERENCES installations(id) ON DELETE CASCADE,
  repo_full_name TEXT,
  scope TEXT NOT NULL CHECK (scope IN ('repo', 'org', 'global')),
  path_glob TEXT NOT NULL DEFAULT '',
  rule TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT 'pr_reply',
  embedding vector(1536),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_learnings_repo_scope ON learnings (scope, repo_full_name);
CREATE INDEX IF NOT EXISTS idx_learnings_embedding_hnsw
  ON learnings USING hnsw (embedding vector_cosine_ops);

CREATE TABLE IF NOT EXISTS tenant_llm_keys (
  installation_id BIGINT PRIMARY KEY REFERENCES installations(id) ON DELETE CASCADE,
  mode TEXT NOT NULL DEFAULT 'managed' CHECK (mode IN ('managed', 'byok')),
  provider TEXT NOT NULL DEFAULT '',
  base_url TEXT NOT NULL DEFAULT '',
  fast_model TEXT NOT NULL DEFAULT '',
  frontier_model TEXT NOT NULL DEFAULT '',
  encrypted_api_key TEXT NOT NULL DEFAULT '',
  daily_token_limit BIGINT NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS review_runs (
  id TEXT PRIMARY KEY,
  installation_id BIGINT REFERENCES installations(id) ON DELETE SET NULL,
  repo_full_name TEXT NOT NULL,
  pr_number INTEGER NOT NULL,
  head_sha TEXT NOT NULL,
  kind TEXT NOT NULL,
  status TEXT NOT NULL,
  findings_count INTEGER NOT NULL DEFAULT 0,
  input_tokens BIGINT NOT NULL DEFAULT 0,
  output_tokens BIGINT NOT NULL DEFAULT 0,
  started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  finished_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_review_runs_repo_pr ON review_runs (repo_full_name, pr_number, started_at DESC);
