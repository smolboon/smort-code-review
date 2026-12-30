// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import React, { useEffect, useMemo, useState } from 'react';
import Navbar from '../components/Navbar';
import Footer from '../components/Footer';
import { copyText } from '../utils/copyText';

type TabId = 'overview' | 'config' | 'learnings' | 'routing' | 'playground';

interface HealthPayload {
  status: string;
  service: string;
  public_url: string;
  webhook_configured: boolean;
  worker_driver: string;
}

interface StudioLearning {
  id: string;
  scope: 'repo' | 'org' | 'global';
  repo: string;
  path_glob: string;
  rule: string;
  source: string;
  created_at: string;
}

const LEARNINGS_STORAGE_KEY = 'smort.dashboard.learnings.v1';
const PUBLIC_URL = 'https://smort-code-review.vercel.app';
const SCHEMA_URL = `${PUBLIC_URL}/schema/smort.v2.json`;
const WEBHOOK_URL = `${PUBLIC_URL}/api/webhooks/github`;

const GITHUB_APP_MANIFEST_JSON = JSON.stringify({
  name: 'Smort Code Review',
  url: PUBLIC_URL,
  hook_attributes: {
    url: WEBHOOK_URL,
    active: true,
  },
  redirect_url: `${PUBLIC_URL}/app`,
  public: true,
  default_permissions: {
    pull_requests: 'write',
    checks: 'write',
    contents: 'read',
    issues: 'write',
    metadata: 'read',
  },
  default_events: ['pull_request', 'issue_comment', 'pull_request_review_comment'],
});

interface ValidationResult {
  valid: boolean;
  errors: string[];
  summary?: {
    profile: string;
    effort: string;
    enabled_tools: string[];
  };
}

interface PreviewFile {
  path: string;
  old_path?: string;
  status: string;
  insertions: number;
  deletions: number;
}

interface PreviewCheck {
  name: string;
  status: 'pass' | 'warn' | 'fail' | 'skipped';
  mode: string;
  summary: string;
}

interface PreviewEffort {
  score: number;
  label: string;
  estimated_minutes: number;
  visual: string;
  total_files: number;
  total_insertions: number;
  total_deletions: number;
  total_churn: number;
}

interface WalkthroughPreviewResult {
  effort: PreviewEffort;
  files: PreviewFile[];
  checks: PreviewCheck[];
  mermaid: string;
  markdown: string;
}

const SAMPLE_PLAYGROUND_TITLE = 'feat(auth): enforce constant-time token verification';
const SAMPLE_PLAYGROUND_BODY =
  'Switches bearer token comparison to crypto/subtle.ConstantTimeCompare and adds unit tests covering malformed headers and mismatched lengths.';
const SAMPLE_PLAYGROUND_DIFF = `diff --git a/internal/auth/token.go b/internal/auth/token.go
index 1111111..2222222 100644
--- a/internal/auth/token.go
+++ b/internal/auth/token.go
@@ -12,6 +12,11 @@ package auth
+import "crypto/subtle"
+
 func VerifyBearer(expected, got string) bool {
-  return expected == got
+  if len(expected) == 0 || len(expected) != len(got) {
+    return false
+  }
+  return subtle.ConstantTimeCompare([]byte(expected), []byte(got)) == 1
 }
diff --git a/internal/auth/token_test.go b/internal/auth/token_test.go
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/internal/auth/token_test.go
@@ -0,0 +1,12 @@
+package auth
+
+import "testing"
+
+func TestVerifyBearer(t *testing.T) {
+  if !VerifyBearer("token-123", "token-123") {
+    t.Fatal("expected matching tokens to pass")
+  }
+  if VerifyBearer("token-123", "token-124") {
+    t.Fatal("expected mismatched tokens to fail")
+  }
+}`;

const ANALYZER_KEYS = [
  'ast_grep',
  'gitleaks',
  'semgrep',
  'golangci_lint',
  'ruff',
  'eslint',
  'biome',
  'shellcheck',
  'actionlint',
  'hadolint',
] as const;

type AnalyzerKey = (typeof ANALYZER_KEYS)[number];

const DEFAULT_LEARNINGS: StudioLearning[] = [
  {
    id: 'lrn_demo_providers',
    scope: 'repo',
    repo: 'smolboon/smort-code-review',
    path_glob: 'internal/llm/providers.go',
    rule: 'Run go generate ./internal/llm after modifying provider presets.',
    source: 'dashboard',
    created_at: '2026-12-28T00:00:00Z',
  },
];

function loadSavedLearnings(): StudioLearning[] {
  try {
    const raw = window.localStorage.getItem(LEARNINGS_STORAGE_KEY);
    if (!raw) return DEFAULT_LEARNINGS;
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : DEFAULT_LEARNINGS;
  } catch {
    return DEFAULT_LEARNINGS;
  }
}

const cardStyle: React.CSSProperties = {
  background: '#111111',
  border: '1px solid rgba(255,255,255,0.12)',
  borderRadius: 12,
  padding: 24,
};

const inputStyle: React.CSSProperties = {
  width: '100%',
  background: '#050505',
  border: '1px solid rgba(255,255,255,0.18)',
  borderRadius: 8,
  padding: '10px 12px',
  color: '#ffffff',
  fontSize: 14,
};

const buttonStyle: React.CSSProperties = {
  background: '#ffffff',
  color: '#000000',
  border: 'none',
  borderRadius: 8,
  padding: '9px 16px',
  fontSize: 13,
  fontWeight: 600,
  cursor: 'pointer',
};

const secondaryButtonStyle: React.CSSProperties = {
  background: 'rgba(255,255,255,0.08)',
  color: '#ffffff',
  border: '1px solid rgba(255,255,255,0.16)',
  borderRadius: 8,
  padding: '8px 14px',
  fontSize: 13,
  fontWeight: 500,
  cursor: 'pointer',
};

const DashboardPage: React.FC = () => {
  const [activeTab, setActiveTab] = useState<TabId>('overview');
  const [health, setHealth] = useState<HealthPayload | null>(null);
  const [healthError, setHealthError] = useState<string | null>(null);
  const [copiedMsg, setCopiedMsg] = useState('');

  // .smort.yaml Studio state
  const [profile, setProfile] = useState<'chill' | 'assertive'>('assertive');
  const [effort, setEffort] = useState<'low' | 'medium' | 'high'>('medium');
  const [aiSlop, setAiSlop] = useState(true);
  const [seqDiagrams, setSeqDiagrams] = useState(true);
  const [aiPrompts, setAiPrompts] = useState(true);
  const [autoGuidelines, setAutoGuidelines] = useState(true);
  const [docstrings, setDocstrings] = useState(true);
  const [unitTests, setUnitTests] = useState(true);
  const [tone, setTone] = useState('Be direct, concrete, and concise. Prioritize correctness and security.');
  const [validation, setValidation] = useState<ValidationResult | null>(null);
  const [validating, setValidating] = useState(false);
  const [tools, setTools] = useState<Record<AnalyzerKey, boolean>>({
    ast_grep: true,
    gitleaks: true,
    semgrep: true,
    golangci_lint: true,
    ruff: true,
    eslint: true,
    biome: true,
    shellcheck: true,
    actionlint: true,
    hadolint: true,
  });

  // Learnings Manager state
  const [learnings, setLearnings] = useState<StudioLearning[]>(loadSavedLearnings);
  const [learningQuery, setLearningQuery] = useState('');
  const [newScope, setNewScope] = useState<'repo' | 'org' | 'global'>('repo');
  const [newRepo, setNewRepo] = useState('smolboon/smort-code-review');
  const [newGlob, setNewGlob] = useState('');
  const [newRule, setNewRule] = useState('');

  // LLM Router & BYOK state
  const [routingMode, setRoutingMode] = useState<'managed' | 'byok'>('byok');
  const [byokProvider, setByokProvider] = useState('anthropic');
  const [fastModel, setFastModel] = useState('claude-haiku-4-5');
  const [frontierModel, setFrontierModel] = useState('claude-opus-4-6');
  const [dailyQuota, setDailyQuota] = useState('2000000');
  const [workerDriver, setWorkerDriver] = useState<'github-actions' | 'fly' | 'cloudrun' | 'server-forward'>('github-actions');

  // Walkthrough Playground state
  const [pgTitle, setPgTitle] = useState(SAMPLE_PLAYGROUND_TITLE);
  const [pgBody, setPgBody] = useState(SAMPLE_PLAYGROUND_BODY);
  const [pgProfile, setPgProfile] = useState<'assertive' | 'chill'>('assertive');
  const [pgDiff, setPgDiff] = useState(SAMPLE_PLAYGROUND_DIFF);
  const [pgLoading, setPgLoading] = useState(false);
  const [pgError, setPgError] = useState<string | null>(null);
  const [pgResult, setPgResult] = useState<WalkthroughPreviewResult | null>(null);

  useEffect(() => {
    let active = true;
    if (typeof fetch !== 'function') return;
    fetch('/api/health')
      .then((res) => (res.ok ? res.json() : Promise.reject(new Error(`HTTP ${res.status}`))))
      .then((data: HealthPayload) => {
        if (active) setHealth(data);
      })
      .catch((err: unknown) => {
        if (active) setHealthError(err instanceof Error ? err.message : 'unavailable');
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    try {
      window.localStorage.setItem(LEARNINGS_STORAGE_KEY, JSON.stringify(learnings));
    } catch {
      // Ignore storage quota / private-mode restrictions.
    }
  }, [learnings]);

  const generatedYAML = useMemo(() => {
    const toolLines = ANALYZER_KEYS.map((key) => {
      if (key === 'ast_grep') {
        return `    ast_grep:\n      enabled: ${tools[key]}\n      essentials: true`;
      }
      return `    ${key}:\n      enabled: ${tools[key]}`;
    }).join('\n');

    const escapedTone = tone.replace(/"/g, '\\"');
    return `# yaml-language-server: $schema=${SCHEMA_URL}
language: en-US
tone_instructions: "${escapedTone}"

reviews:
  profile: ${profile}
  high_level_summary: true
  sequence_diagrams: ${seqDiagrams}
  collapse_walkthrough: false
  review_status: true
  commit_status: true
  auto_resolve_outdated: true
  ai_agent_prompts: ${aiPrompts}
  ai_slop_detection: ${aiSlop}
  effort: ${effort}

  auto_review:
    enabled: true
    drafts: false
    incremental: true
    base_branches: ["main"]
    ignore_title_keywords: ["WIP", "DO NOT MERGE"]

  finishing_touches:
    docstrings:
      enabled: ${docstrings}
    unit_tests:
      enabled: ${unitTests}

  tools:
${toolLines}

chat:
  auto_reply: true

knowledge_base:
  opt_out: false
  learnings:
    scope: auto
  code_guidelines:
    enabled: ${autoGuidelines}
    auto_detect: ${autoGuidelines}
    file_patterns: []
`;
  }, [profile, effort, aiSlop, seqDiagrams, aiPrompts, autoGuidelines, docstrings, unitTests, tone, tools]);

  const filteredLearnings = useMemo(() => {
    const q = learningQuery.trim().toLowerCase();
    if (!q) return learnings;
    return learnings.filter(
      (item) =>
        item.rule.toLowerCase().includes(q) ||
        item.repo.toLowerCase().includes(q) ||
        item.path_glob.toLowerCase().includes(q) ||
        item.scope.toLowerCase().includes(q)
    );
  }, [learnings, learningQuery]);

  const routingEnvSnippet = useMemo(() => {
    const lines = [
      `SMORT_PUBLIC_URL=https://smort-code-review.vercel.app`,
      `SMORT_WEBHOOK_SECRET=<generate-with-openssl-rand-hex-32>`,
      `SMORT_WORKER_DRIVER=${workerDriver}`,
      `SMORT_LLM_MODE=${routingMode}`,
      `SMORT_LLM_PROVIDER=${byokProvider}`,
      `SMORT_LLM_FAST_MODEL=${fastModel}`,
      `SMORT_LLM_FRONTIER_MODEL=${frontierModel}`,
      `SMORT_DAILY_TOKEN_LIMIT=${dailyQuota}`,
    ];
    if (workerDriver === 'fly') {
      lines.push('FLY_WORKER_APP=smort-workers', 'FLY_API_TOKEN=<fly-token>');
    } else if (workerDriver === 'cloudrun') {
      lines.push('CLOUDRUN_JOB_RUN_URL=https://<region>-run.googleapis.com/v2/projects/<project>/locations/<region>/jobs/smort-worker:run');
    } else if (workerDriver === 'server-forward') {
      lines.push('SMORT_SERVER_URL=https://smort.internal.example.com', 'SMORT_SERVER_TOKEN=<shared-bearer-token>');
    } else {
      lines.push('SMORT_GITHUB_DISPATCH_TOKEN=<github-installation-or-pat>');
    }
    return lines.join('\n');
  }, [routingMode, byokProvider, fastModel, frontierModel, dailyQuota, workerDriver]);

  const handleValidateLive = async () => {
    setValidating(true);
    setValidation(null);
    try {
      const res = await fetch('/api/v1/validate', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ yaml: generatedYAML }),
      });
      const data = (await res.json()) as ValidationResult;
      setValidation(data);
    } catch (err: unknown) {
      setValidation({
        valid: false,
        errors: [err instanceof Error ? err.message : 'Validation request failed'],
      });
    } finally {
      setValidating(false);
    }
  };

  const handleCopy = async (text: string, label: string) => {
    await copyText(text);
    setCopiedMsg(`Copied ${label}`);
    window.setTimeout(() => setCopiedMsg(''), 2000);
  };

  const handleAddLearning = (e: React.FormEvent) => {
    e.preventDefault();
    const rule = newRule.trim();
    if (!rule) return;
    const id = `lrn_${Math.random().toString(16).slice(2, 14)}`;
    const entry: StudioLearning = {
      id,
      scope: newScope,
      repo: newRepo.trim(),
      path_glob: newGlob.trim(),
      rule,
      source: 'dashboard',
      created_at: new Date().toISOString(),
    };
    setLearnings((prev) => [entry, ...prev]);
    setNewRule('');
    setNewGlob('');
  };

  const handleLoadSampleDiff = () => {
    setPgTitle(SAMPLE_PLAYGROUND_TITLE);
    setPgBody(SAMPLE_PLAYGROUND_BODY);
    setPgProfile('assertive');
    setPgDiff(SAMPLE_PLAYGROUND_DIFF);
    setPgError(null);
  };

  const handleGenerateWalkthrough = async () => {
    setPgLoading(true);
    setPgError(null);
    try {
      const res = await fetch('/api/v1/preview-walkthrough', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          diff: pgDiff,
          title: pgTitle,
          body: pgBody,
          profile: pgProfile,
        }),
      });
      const data = await res.json();
      if (!res.ok) {
        setPgResult(null);
        setPgError(typeof data?.error === 'string' ? data.error : `Preview failed (HTTP ${res.status})`);
        return;
      }
      setPgResult(data as WalkthroughPreviewResult);
    } catch (err: unknown) {
      setPgResult(null);
      setPgError(err instanceof Error ? err.message : 'Walkthrough preview request failed');
    } finally {
      setPgLoading(false);
    }
  };

  return (
    <div style={{ minHeight: '100vh', background: '#000000', color: '#ffffff' }}>
      <Navbar />
      <main style={{ maxWidth: 1160, margin: '0 auto', padding: '104px 24px 80px' }}>
        <header style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', alignItems: 'flex-end', gap: 16, marginBottom: 32 }}>
          <div>
            <p style={{ margin: '0 0 8px', fontSize: 12, letterSpacing: '0.08em', textTransform: 'uppercase', color: 'rgba(255,255,255,0.6)' }}>
              Smort Platform Control Plane
            </p>
            <h1 style={{ margin: 0, fontSize: 32, fontWeight: 700, letterSpacing: '-0.02em' }}>
              Smort Dashboard
            </h1>
          </div>
          {copiedMsg && (
            <span
              role="status"
              style={{
                background: 'rgba(56, 189, 248, 0.16)',
                border: '1px solid rgba(56, 189, 248, 0.45)',
                color: '#7dd3fc',
                padding: '6px 12px',
                borderRadius: 999,
                fontSize: 13,
              }}
            >
              {copiedMsg}
            </span>
          )}
        </header>

        {/* Tab Bar */}
        <div role="tablist" aria-label="Dashboard sections" style={{ display: 'flex', flexWrap: 'wrap', gap: 8, marginBottom: 24 }}>
          {(
            [
              ['overview', 'Overview & Webhook'],
              ['config', '.smort.yaml Studio'],
              ['learnings', 'Learnings Manager'],
              ['routing', 'LLM Router & Workers'],
              ['playground', 'Walkthrough Playground'],
            ] as [TabId, string][]
          ).map(([id, label]) => {
            const active = activeTab === id;
            return (
              <button
                key={id}
                role="tab"
                type="button"
                aria-selected={active}
                onClick={() => setActiveTab(id)}
                style={{
                  padding: '10px 16px',
                  borderRadius: 8,
                  border: active ? '1px solid #ffffff' : '1px solid rgba(255,255,255,0.16)',
                  background: active ? '#ffffff' : 'rgba(255,255,255,0.04)',
                  color: active ? '#000000' : '#ffffff',
                  fontSize: 14,
                  fontWeight: 600,
                  cursor: 'pointer',
                }}
              >
                {label}
              </button>
            );
          })}
        </div>

        {/* Overview Tab */}
        {activeTab === 'overview' && (
          <section style={{ display: 'grid', gap: 20 }}>
            <div style={cardStyle}>
              <h2 style={{ margin: '0 0 12px', fontSize: 20 }}>Control Plane Health</h2>
              {health ? (
                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))', gap: 16 }}>
                  <div>
                    <div style={{ fontSize: 12, color: 'rgba(255,255,255,0.6)' }}>Status</div>
                    <div style={{ fontSize: 18, fontWeight: 600, color: '#4ade80' }}>{health.status.toUpperCase()}</div>
                  </div>
                  <div>
                    <div style={{ fontSize: 12, color: 'rgba(255,255,255,0.6)' }}>Webhook Secret</div>
                    <div style={{ fontSize: 18, fontWeight: 600, color: health.webhook_configured ? '#4ade80' : '#fbbf24' }}>
                      {health.webhook_configured ? 'Configured' : 'Set SMORT_WEBHOOK_SECRET'}
                    </div>
                  </div>
                  <div>
                    <div style={{ fontSize: 12, color: 'rgba(255,255,255,0.6)' }}>Worker Driver</div>
                    <div style={{ fontSize: 18, fontWeight: 600 }}>{health.worker_driver}</div>
                  </div>
                </div>
              ) : (
                <p style={{ margin: 0, color: 'rgba(255,255,255,0.7)', fontSize: 14 }}>
                  {healthError ? `Control plane health endpoint not reachable locally (${healthError}).` : 'Checking /api/health...'}
                </p>
              )}
            </div>

            <div style={cardStyle}>
              <h2 style={{ margin: '0 0 12px', fontSize: 20 }}>Connect Your GitHub App</h2>
              <p style={{ margin: '0 0 16px', color: 'rgba(255,255,255,0.75)', fontSize: 14, lineHeight: 1.6 }}>
                Point a GitHub App webhook directly to this Vercel deployment — zero custom domain required.
              </p>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, alignItems: 'center', marginBottom: 16 }}>
                <form
                  method="post"
                  action="https://github.com/settings/apps/new"
                  target="_blank"
                  rel="noopener noreferrer"
                  style={{ display: 'inline-block' }}
                >
                  <input type="hidden" name="manifest" value={GITHUB_APP_MANIFEST_JSON} />
                  <button type="submit" style={buttonStyle}>
                    Create GitHub App in 1 Click
                  </button>
                </form>
                <code style={{ background: '#050505', border: '1px solid rgba(255,255,255,0.16)', borderRadius: 8, padding: '10px 14px', fontSize: 13 }}>
                  {WEBHOOK_URL}
                </code>
                <button type="button" style={secondaryButtonStyle} onClick={() => handleCopy(WEBHOOK_URL, 'Webhook URL')}>
                  Copy Webhook URL
                </button>
                <button type="button" style={secondaryButtonStyle} onClick={() => handleCopy(SCHEMA_URL, 'JSON Schema URL')}>
                  Copy Schema URL
                </button>
              </div>
              <ul style={{ margin: 0, paddingLeft: 20, color: 'rgba(255,255,255,0.8)', fontSize: 14, lineHeight: 1.8 }}>
                <li>Permissions: <strong>Pull requests (Read &amp; write)</strong>, <strong>Checks (Read &amp; write)</strong>, <strong>Contents (Read)</strong>, <strong>Issues (Read &amp; write)</strong>.</li>
                <li>Subscribe to events: <code>pull_request</code>, <code>issue_comment</code>, <code>pull_request_review_comment</code>.</li>
                <li>Add <code>SMORT_WEBHOOK_SECRET</code> and your chosen worker driver credentials in Vercel Project Settings.</li>
              </ul>
            </div>
          </section>
        )}

        {/* .smort.yaml Studio Tab */}
        {activeTab === 'config' && (
          <section style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 20 }}>
            <div style={cardStyle}>
              <h2 style={{ margin: '0 0 16px', fontSize: 20 }}>Review Settings</h2>
              <div style={{ display: 'grid', gap: 14 }}>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Review Profile</span>
                  <select
                    aria-label="Review Profile"
                    value={profile}
                    onChange={(e) => setProfile(e.target.value as 'chill' | 'assertive')}
                    style={inputStyle}
                  >
                    <option value="assertive">assertive (thorough + low-severity nitpicks)</option>
                    <option value="chill">chill (high-signal bugs &amp; security only)</option>
                  </select>
                </label>

                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Review Effort</span>
                  <select
                    aria-label="Review Effort"
                    value={effort}
                    onChange={(e) => setEffort(e.target.value as 'low' | 'medium' | 'high')}
                    style={inputStyle}
                  >
                    <option value="low">low (1 pass)</option>
                    <option value="medium">medium (2 passes)</option>
                    <option value="high">high (3 passes)</option>
                  </select>
                </label>

                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Tone Instructions</span>
                  <input
                    aria-label="Tone Instructions"
                    value={tone}
                    onChange={(e) => setTone(e.target.value)}
                    style={inputStyle}
                  />
                </label>

                <div style={{ display: 'grid', gap: 8, fontSize: 14 }}>
                  <label><input type="checkbox" checked={aiSlop} onChange={(e) => setAiSlop(e.target.checked)} /> AI-slop detection</label>
                  <label><input type="checkbox" checked={seqDiagrams} onChange={(e) => setSeqDiagrams(e.target.checked)} /> Mermaid sequence / flow diagrams</label>
                  <label><input type="checkbox" checked={aiPrompts} onChange={(e) => setAiPrompts(e.target.checked)} /> Copyable Prompt for AI Agents</label>
                  <label><input type="checkbox" checked={autoGuidelines} onChange={(e) => setAutoGuidelines(e.target.checked)} /> Auto-ingest AGENTS.md / CLAUDE.md / .cursor/rules</label>
                  <label><input type="checkbox" checked={docstrings} onChange={(e) => setDocstrings(e.target.checked)} /> Finishing Touches: Docstrings</label>
                  <label><input type="checkbox" checked={unitTests} onChange={(e) => setUnitTests(e.target.checked)} /> Finishing Touches: Unit Tests</label>
                </div>

                <div>
                  <div style={{ fontSize: 13, marginBottom: 8, color: 'rgba(255,255,255,0.8)' }}>Static Analyzers</div>
                  <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: 6, fontSize: 13 }}>
                    {ANALYZER_KEYS.map((key) => (
                      <label key={key}>
                        <input
                          type="checkbox"
                          checked={tools[key]}
                          onChange={(e) => setTools((prev) => ({ ...prev, [key]: e.target.checked }))}
                        />{' '}
                        {key}
                      </label>
                    ))}
                  </div>
                </div>
              </div>
            </div>

            <div style={cardStyle}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, marginBottom: 12 }}>
                <h2 style={{ margin: 0, fontSize: 20 }}>Generated .smort.yaml</h2>
                <div style={{ display: 'flex', gap: 8 }}>
                  <button type="button" style={secondaryButtonStyle} onClick={handleValidateLive} disabled={validating}>
                    {validating ? 'Validating...' : 'Validate Live'}
                  </button>
                  <button type="button" style={buttonStyle} onClick={() => handleCopy(generatedYAML, '.smort.yaml')}>
                    Copy YAML
                  </button>
                </div>
              </div>
              {validation && (
                <div
                  role="status"
                  data-testid="yaml-validation-status"
                  style={{
                    marginBottom: 12,
                    padding: '10px 12px',
                    borderRadius: 8,
                    fontSize: 13,
                    background: validation.valid ? 'rgba(74, 222, 128, 0.12)' : 'rgba(248, 113, 113, 0.14)',
                    border: validation.valid ? '1px solid rgba(74, 222, 128, 0.4)' : '1px solid rgba(248, 113, 113, 0.4)',
                    color: validation.valid ? '#86efac' : '#fca5a5',
                  }}
                >
                  {validation.valid
                    ? `Valid .smort.yaml (${validation.summary?.profile ?? profile} / ${validation.summary?.effort ?? effort}, ${validation.summary?.enabled_tools.length ?? 0} analyzers enabled)`
                    : `Invalid: ${validation.errors.join('; ')}`}
                </div>
              )}
              <pre
                data-testid="generated-smort-yaml"
                style={{
                  margin: 0,
                  background: '#050505',
                  border: '1px solid rgba(255,255,255,0.14)',
                  borderRadius: 8,
                  padding: 16,
                  fontSize: 12,
                  lineHeight: 1.55,
                  overflowX: 'auto',
                  maxHeight: 540,
                }}
              >
                {generatedYAML}
              </pre>
            </div>
          </section>
        )}

        {/* Learnings Manager Tab */}
        {activeTab === 'learnings' && (
          <section style={{ display: 'grid', gap: 20 }}>
            <form onSubmit={handleAddLearning} style={cardStyle}>
              <h2 style={{ margin: '0 0 16px', fontSize: 20 }}>Add Team Learning</h2>
              <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: 12, marginBottom: 12 }}>
                <select aria-label="Learning Scope" value={newScope} onChange={(e) => setNewScope(e.target.value as 'repo' | 'org' | 'global')} style={inputStyle}>
                  <option value="repo">repo</option>
                  <option value="org">org</option>
                  <option value="global">global</option>
                </select>
                <input aria-label="Repository" placeholder="owner/repo" value={newRepo} onChange={(e) => setNewRepo(e.target.value)} style={inputStyle} />
                <input aria-label="Path Glob" placeholder="Optional glob (e.g. internal/**/*.go)" value={newGlob} onChange={(e) => setNewGlob(e.target.value)} style={inputStyle} />
              </div>
              <div style={{ display: 'flex', gap: 12 }}>
                <input
                  aria-label="Learning Rule"
                  placeholder="Describe the team convention or false-positive rule..."
                  value={newRule}
                  onChange={(e) => setNewRule(e.target.value)}
                  style={inputStyle}
                />
                <button type="submit" style={buttonStyle}>Add</button>
              </div>
            </form>

            <div style={cardStyle}>
              <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', alignItems: 'center', gap: 12, marginBottom: 16 }}>
                <h2 style={{ margin: 0, fontSize: 20 }}>Stored Learnings ({filteredLearnings.length})</h2>
                <div style={{ display: 'flex', gap: 8 }}>
                  <input
                    aria-label="Search learnings"
                    placeholder="Filter learnings..."
                    value={learningQuery}
                    onChange={(e) => setLearningQuery(e.target.value)}
                    style={{ ...inputStyle, width: 220 }}
                  />
                  <button
                    type="button"
                    style={secondaryButtonStyle}
                    onClick={() => handleCopy(JSON.stringify({ version: 1, learnings }, null, 2), 'learnings.json')}
                  >
                    Export JSON
                  </button>
                </div>
              </div>
              <div style={{ display: 'grid', gap: 10 }}>
                {filteredLearnings.map((item) => (
                  <div
                    key={item.id}
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      gap: 12,
                      padding: 14,
                      background: '#050505',
                      border: '1px solid rgba(255,255,255,0.12)',
                      borderRadius: 8,
                    }}
                  >
                    <div>
                      <div style={{ fontSize: 12, color: 'rgba(255,255,255,0.6)', marginBottom: 4 }}>
                        <code>{item.scope}</code>
                        {item.repo ? ` · ${item.repo}` : ''}
                        {item.path_glob ? ` · ${item.path_glob}` : ''}
                      </div>
                      <div style={{ fontSize: 14 }}>{item.rule}</div>
                    </div>
                    <button
                      type="button"
                      aria-label={`Remove ${item.id}`}
                      style={secondaryButtonStyle}
                      onClick={() => setLearnings((prev) => prev.filter((l) => l.id !== item.id))}
                    >
                      Remove
                    </button>
                  </div>
                ))}
                {filteredLearnings.length === 0 && (
                  <p style={{ margin: 0, color: 'rgba(255,255,255,0.6)', fontSize: 14 }}>No learnings match your filter.</p>
                )}
              </div>
            </div>
          </section>
        )}

        {/* LLM Router & Worker Compute Tab */}
        {activeTab === 'routing' && (
          <section style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 20 }}>
            <div style={cardStyle}>
              <h2 style={{ margin: '0 0 16px', fontSize: 20 }}>Tiered Routing &amp; Worker Driver</h2>
              <div style={{ display: 'grid', gap: 14 }}>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Credential Mode</span>
                  <select aria-label="Credential Mode" value={routingMode} onChange={(e) => setRoutingMode(e.target.value as 'managed' | 'byok')} style={inputStyle}>
                    <option value="byok">BYOK (AES-256-GCM tenant-encrypted API key)</option>
                    <option value="managed">Managed Model Pool</option>
                  </select>
                </label>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Provider</span>
                  <input aria-label="Provider" value={byokProvider} onChange={(e) => setByokProvider(e.target.value)} style={inputStyle} />
                </label>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Fast Tier Model (Walkthrough / Chat / Pre-Merge)</span>
                  <input aria-label="Fast Tier Model" value={fastModel} onChange={(e) => setFastModel(e.target.value)} style={inputStyle} />
                </label>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Frontier Tier Model (Deep Defect Review)</span>
                  <input aria-label="Frontier Tier Model" value={frontierModel} onChange={(e) => setFrontierModel(e.target.value)} style={inputStyle} />
                </label>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Daily Token Quota (0 = unlimited)</span>
                  <input aria-label="Daily Token Quota" value={dailyQuota} onChange={(e) => setDailyQuota(e.target.value)} style={inputStyle} />
                </label>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Worker Compute Driver</span>
                  <select
                    aria-label="Worker Compute Driver"
                    value={workerDriver}
                    onChange={(e) => setWorkerDriver(e.target.value as 'github-actions' | 'fly' | 'cloudrun' | 'server-forward')}
                    style={inputStyle}
                  >
                    <option value="github-actions">GitHub Actions (repository_dispatch, zero extra infra)</option>
                    <option value="fly">Fly.io Machines (scale-to-zero ephemeral containers)</option>
                    <option value="cloudrun">Google Cloud Run Jobs (scale-to-zero)</option>
                    <option value="server-forward">Self-Hosted smort-server Forward (Kubernetes / Docker)</option>
                  </select>
                </label>
              </div>
            </div>

            <div style={cardStyle}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12 }}>
                <h2 style={{ margin: 0, fontSize: 20 }}>Vercel / Self-Hosted Environment</h2>
                <button type="button" style={buttonStyle} onClick={() => handleCopy(routingEnvSnippet, 'env config')}>
                  Copy Env
                </button>
              </div>
              <pre
                data-testid="routing-env-snippet"
                style={{
                  margin: 0,
                  background: '#050505',
                  border: '1px solid rgba(255,255,255,0.14)',
                  borderRadius: 8,
                  padding: 16,
                  fontSize: 12,
                  lineHeight: 1.6,
                  overflowX: 'auto',
                }}
              >
                {routingEnvSnippet}
              </pre>
            </div>
          </section>
        )}

        {/* Walkthrough Playground Tab */}
        {activeTab === 'playground' && (
          <section style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 20 }}>
            <div style={cardStyle}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, marginBottom: 16 }}>
                <h2 style={{ margin: 0, fontSize: 20 }}>Pull Request Diff Input</h2>
                <button type="button" style={secondaryButtonStyle} onClick={handleLoadSampleDiff}>
                  Load Sample Diff
                </button>
              </div>
              <div style={{ display: 'grid', gap: 14 }}>
                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>PR Title</span>
                  <input
                    aria-label="PR Title"
                    placeholder="feat(auth): enforce constant-time token verification"
                    value={pgTitle}
                    onChange={(e) => setPgTitle(e.target.value)}
                    style={inputStyle}
                  />
                </label>

                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>PR Description</span>
                  <textarea
                    aria-label="PR Description"
                    rows={3}
                    placeholder="Describe motivation, impact, and verification..."
                    value={pgBody}
                    onChange={(e) => setPgBody(e.target.value)}
                    style={{ ...inputStyle, resize: 'vertical' }}
                  />
                </label>

                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Review Profile</span>
                  <select
                    aria-label="Playground Profile"
                    value={pgProfile}
                    onChange={(e) => setPgProfile(e.target.value as 'assertive' | 'chill')}
                    style={inputStyle}
                  >
                    <option value="assertive">assertive (stricter diff-size checks)</option>
                    <option value="chill">chill (relaxed thresholds)</option>
                  </select>
                </label>

                <label style={{ display: 'grid', gap: 6, fontSize: 13 }}>
                  <span>Unified Diff</span>
                  <textarea
                    aria-label="Unified Diff"
                    rows={12}
                    placeholder="Paste unified git diff..."
                    value={pgDiff}
                    onChange={(e) => setPgDiff(e.target.value)}
                    style={{
                      ...inputStyle,
                      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
                      fontSize: 12,
                      lineHeight: 1.5,
                      resize: 'vertical',
                    }}
                  />
                </label>

                <div>
                  <button
                    type="button"
                    style={buttonStyle}
                    onClick={handleGenerateWalkthrough}
                    disabled={pgLoading || !pgDiff.trim()}
                  >
                    {pgLoading ? 'Generating...' : 'Generate Walkthrough'}
                  </button>
                </div>
              </div>
            </div>

            <div style={cardStyle}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, marginBottom: 12 }}>
                <h2 style={{ margin: 0, fontSize: 20 }}>Walkthrough Preview</h2>
                {pgResult && (
                  <button
                    type="button"
                    style={buttonStyle}
                    onClick={() => handleCopy(pgResult.markdown, 'walkthrough markdown')}
                  >
                    Copy Markdown
                  </button>
                )}
              </div>

              {pgError && (
                <div
                  role="alert"
                  style={{
                    marginBottom: 12,
                    padding: '10px 12px',
                    borderRadius: 8,
                    fontSize: 13,
                    background: 'rgba(248, 113, 113, 0.14)',
                    border: '1px solid rgba(248, 113, 113, 0.4)',
                    color: '#fca5a5',
                  }}
                >
                  {pgError}
                </div>
              )}

              {pgResult ? (
                <div style={{ display: 'grid', gap: 14 }}>
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'center' }}>
                    <span
                      data-testid="walkthrough-effort-badge"
                      style={{
                        background: 'rgba(56, 189, 248, 0.16)',
                        border: '1px solid rgba(56, 189, 248, 0.45)',
                        color: '#7dd3fc',
                        padding: '5px 12px',
                        borderRadius: 999,
                        fontSize: 13,
                        fontWeight: 600,
                      }}
                    >
                      Effort {pgResult.effort.score}/5 · {pgResult.effort.label} (~{pgResult.effort.estimated_minutes} min)
                    </span>
                    <span
                      data-testid="walkthrough-file-count"
                      style={{
                        background: 'rgba(255,255,255,0.08)',
                        border: '1px solid rgba(255,255,255,0.16)',
                        color: '#ffffff',
                        padding: '5px 12px',
                        borderRadius: 999,
                        fontSize: 13,
                      }}
                    >
                      {pgResult.files.length} {pgResult.files.length === 1 ? 'file' : 'files'} (+{pgResult.effort.total_insertions}/-{pgResult.effort.total_deletions})
                    </span>
                  </div>

                  <div data-testid="walkthrough-checks" style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                    {pgResult.checks.map((check) => {
                      const isPass = check.status === 'pass';
                      const isFail = check.status === 'fail';
                      const bg = isPass
                        ? 'rgba(74, 222, 128, 0.12)'
                        : isFail
                          ? 'rgba(248, 113, 113, 0.14)'
                          : 'rgba(251, 191, 36, 0.14)';
                      const border = isPass
                        ? 'rgba(74, 222, 128, 0.4)'
                        : isFail
                          ? 'rgba(248, 113, 113, 0.4)'
                          : 'rgba(251, 191, 36, 0.4)';
                      const color = isPass ? '#86efac' : isFail ? '#fca5a5' : '#fde68a';
                      const badgeText = isPass ? 'PASS' : isFail ? 'FAIL' : 'WARN';
                      return (
                        <span
                          key={check.name}
                          title={check.summary}
                          style={{
                            background: bg,
                            border: `1px solid ${border}`,
                            color,
                            padding: '4px 10px',
                            borderRadius: 8,
                            fontSize: 12,
                            fontWeight: 500,
                          }}
                        >
                          {badgeText} · {check.name}
                        </span>
                      );
                    })}
                  </div>

                  <pre
                    data-testid="walkthrough-preview-markdown"
                    style={{
                      margin: 0,
                      background: '#050505',
                      border: '1px solid rgba(255,255,255,0.14)',
                      borderRadius: 8,
                      padding: 16,
                      fontSize: 12,
                      lineHeight: 1.55,
                      overflowX: 'auto',
                      maxHeight: 500,
                      whiteSpace: 'pre-wrap',
                    }}
                  >
                    {pgResult.markdown}
                  </pre>
                </div>
              ) : (
                <p style={{ margin: 0, color: 'rgba(255,255,255,0.7)', fontSize: 14, lineHeight: 1.6 }}>
                  Paste any unified <code>git diff</code> and click <strong>Generate Walkthrough</strong> to preview Effort
                  scoring, Mermaid component flow, Pre-Merge Checks, and Walkthrough Markdown via{' '}
                  <code>POST /api/v1/preview-walkthrough</code>.
                </p>
              )}
            </div>
          </section>
        )}
      </main>
      <Footer />
    </div>
  );
};

export default DashboardPage;
