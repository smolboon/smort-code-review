---
title: Self-Hosting & GitHub App
---

[1-Click GitHub App](#github-app-registration) · [Vercel Hosting](#vercel-control-plane) · [Worker Drivers](#worker-compute-drivers) · [Docker & Compose](#self-hosted-docker) · [Kubernetes Helm](#kubernetes-helm-chart) · [`.smort.yaml` v2](#smort-yaml-v2) · [SARIF 2.1.0](#sarif-code-scanning) · [`@smort` Commands](#pr-commands)

Smort Code Review runs as a lightweight webhook control plane paired with ephemeral review workers. You can connect a GitHub App in one click on Vercel with zero custom domain, or self-host the entire stack on Docker or Kubernetes.

## 1-Click GitHub App Registration {#github-app-registration}

Register a pre-wired GitHub App directly from the hosted [Smort Dashboard](https://smort-code-review.vercel.app/app):

1. Open [https://smort-code-review.vercel.app/app](https://smort-code-review.vercel.app/app) and stay on the **Overview & Webhook** tab.
2. Click **Create GitHub App in 1 Click**. This submits the manifest returned by `GET /api/app-manifest` to GitHub's App Manifest flow with all required permissions and webhook events pre-selected.
3. Save the generated **Webhook Secret** (`SMORT_WEBHOOK_SECRET`), **App ID**, and private key, then install the App on your target repositories or organization.

### Required GitHub App permissions and events

| Setting | Values |
|---|---|
| Repository permissions | `pull_requests: write`, `checks: write`, `contents: read`, `issues: write`, `metadata: read` |
| Webhook events | `pull_request`, `issue_comment`, `pull_request_review_comment` |
| Webhook URL | `https://smort-code-review.vercel.app/api/webhooks/github` (or your self-hosted URL) |
| Signature verification | HMAC-SHA256 via `X-Hub-Signature-256`; fails closed with HTTP `503` when `SMORT_WEBHOOK_SECRET` is unset |

## Vercel Control Plane (Zero Custom Domain) {#vercel-control-plane}

The Vercel deployment serves the web dashboard, JSON Schema (`/schema/smort.v2.json`), and zero-dependency Node serverless functions on `*.vercel.app` with no custom domain required.

| Endpoint | Method | Purpose |
|---|---|---|
| `/api/health` | `GET` | Reports control-plane status, `webhook_configured`, and active `worker_driver` |
| `/api/app-manifest` | `GET` | Returns the pre-wired GitHub App Manifest JSON pointing to your `SMORT_PUBLIC_URL` |
| `/api/webhooks/github` | `POST` | Verifies `X-Hub-Signature-256`, parses `@smort` commands and Finishing Touches checkboxes, and dispatches review jobs |
| `/api/v1/validate` | `POST` | Validates `.smort.yaml` v2 configs (`application/json` `{ "yaml": "..." }` or raw `text/yaml`) |
| `/api/v1/preview-walkthrough` | `POST` | Parses unified diffs (up to 256 KiB) into Effort scores, Mermaid component flow diagrams, Pre-Merge Checks, and Walkthrough Markdown |

Configure these environment variables in **Vercel Project Settings → Environment Variables**:

```bash
SMORT_PUBLIC_URL=https://smort-code-review.vercel.app
SMORT_WEBHOOK_SECRET=<generate-with-openssl-rand-hex-32>
SMORT_WORKER_DRIVER=github-actions
SMORT_GITHUB_DISPATCH_TOKEN=<github-installation-token-or-pat>
```

## Worker Compute Drivers {#worker-compute-drivers}

Select how the control plane executes heavy diff analysis and LLM reviews via `SMORT_WORKER_DRIVER`:

| Driver | How it runs | Required environment variables |
|---|---|---|
| `github-actions` | Triggers `repository_dispatch` (`smort_review_job`) in the target repository; handles `@smort help` inline from Vercel | `SMORT_GITHUB_DISPATCH_TOKEN` (or `GITHUB_TOKEN`), optional `SMORT_GITHUB_DISPATCH_EVENT` |
| `fly` | Launches scale-to-zero ephemeral Fly.io Machines (`auto_destroy: true`) running `SMORT_JOB_JSON` | `FLY_WORKER_APP`, `FLY_API_TOKEN`, optional `FLY_REGION`, `SMORT_WORKER_IMAGE` |
| `cloudrun` | Triggers an ephemeral Google Cloud Run Job execution with `SMORT_JOB_JSON` container overrides | `CLOUDRUN_JOB_RUN_URL`, `CLOUDRUN_AUTH_TOKEN` |
| `server-forward` | Forwards verified jobs from Vercel to a private `smort-server` instance at `POST /api/jobs` | `SMORT_SERVER_URL`, optional `SMORT_SERVER_TOKEN` |
| `local` | Executes review jobs inside the self-hosted `smort-server` process/host for single-node Docker or air-gapped networks | Self-hosted `smort-server` runtime with LLM and GitHub credentials |

Use the **LLM Router & Workers** tab in the [Smort Dashboard](https://smort-code-review.vercel.app/app) to generate environment snippets for BYOK or managed routing and any compute driver.

## Self-Hosted Docker & Docker Compose {#self-hosted-docker}

Smort publishes multi-stage, non-root OCI images built from the repository `Dockerfile`:

- **`ghcr.io/smolboon/smort-code-review:latest`** — runs `smort-server` on port `8080` with `/healthz` health checks.
- **`ghcr.io/smolboon/smort-code-review:worker`** — runs `smort-worker` as an ephemeral one-shot container consuming `SMORT_JOB_JSON`.

### Quick start with Docker Compose

`deploy/docker-compose.yml` launches `smort-server` alongside PostgreSQL 16 with `pgvector` (`pgvector/pgvector:pg16`) for persistent team learnings and review checkpoints:

```bash
cp deploy/.env.example deploy/.env
# Edit deploy/.env and set SMORT_WEBHOOK_SECRET, GitHub credentials, and SMORT_WORKER_DRIVER

docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d
curl -s http://localhost:8080/healthz
```

To run an ad-hoc worker container manually:

```bash
docker run --rm \
  -e SMORT_JOB_JSON='{"id":"local-1","kind":"review","owner":"org","repo":"app","pr_number":42}' \
  -e GITHUB_TOKEN="$GITHUB_TOKEN" \
  ghcr.io/smolboon/smort-code-review:worker
```

## Kubernetes Helm Chart (`deploy/helm/smort`) {#kubernetes-helm-chart}

Deploy `smort-server` onto Kubernetes using the chart in `deploy/helm/smort`. Pods run hardened by default (`runAsNonRoot: true`, UID `10001`, `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, all Linux capabilities dropped).

```bash
kubectl create secret generic smort-secrets \
  --from-literal=SMORT_WEBHOOK_SECRET="$(openssl rand -hex 32)" \
  --from-literal=SMORT_GITHUB_DISPATCH_TOKEN="$SMORT_GITHUB_DISPATCH_TOKEN"

helm upgrade --install smort ./deploy/helm/smort \
  --set existingSecret=smort-secrets \
  --set replicaCount=2 \
  --set image.repository=ghcr.io/smolboon/smort-code-review \
  --set image.tag=latest \
  --set env.SMORT_WORKER_DRIVER=fly \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=smort.internal.example.com
```

Key `values.yaml` settings:

- `existingSecret` — mounts an existing Kubernetes Secret instead of embedding credentials in Helm values.
- `env.SMORT_WORKER_DRIVER` / `env.SMORT_WORKER_IMAGE` — configures compute dispatch (`github-actions`, `fly`, `cloudrun`, or `local`).
- `env.SMORT_LLM_MODE` — switches between `byok` (tenant-encrypted keys via `SMORT_LLM_ENCRYPTION_KEY`) and `managed` pools.

## `.smort.yaml` v2 Configuration {#smort-yaml-v2}

Drop a `.smort.yaml` file in your repository root to customize review profile, effort, path-scoped rules, pre-merge checks, finishing touches, static analyzers, and knowledge-base settings.

```yaml
# yaml-language-server: $schema=https://smort-code-review.vercel.app/schema/smort.v2.json
language: en-US
tone_instructions: "Be direct, concrete, and concise. Prioritize correctness and security."

reviews:
  profile: assertive          # assertive | chill
  effort: medium              # low | medium | high
  high_level_summary: true
  sequence_diagrams: true
  ai_agent_prompts: true
  ai_slop_detection: true
  auto_resolve_outdated: true

  auto_review:
    enabled: true
    drafts: false
    incremental: true
    base_branches: ["main"]
    ignore_title_keywords: ["WIP", "DO NOT MERGE"]

  path_filters:
    - "!**/node_modules/**"
    - "!dist/**"

  path_instructions:
    - path: "internal/auth/**/*.go"
      instructions: "Verify constant-time secret comparisons and strict error handling."
      merge_system_rule: true

  pre_merge_checks:
    title_check: true
    description_check: true
    issue_assessment: true

  finishing_touches:
    docstrings:
      enabled: true
    unit_tests:
      enabled: true

  tools:
    ast_grep: { enabled: true, essentials: true }
    gitleaks: { enabled: true }
    semgrep: { enabled: true }
    golangci_lint: { enabled: true }
    ruff: { enabled: true }
    eslint: { enabled: true }
    biome: { enabled: true }
    shellcheck: { enabled: true }
    actionlint: { enabled: true }
    hadolint: { enabled: true }

chat:
  auto_reply: true

knowledge_base:
  opt_out: false
  learnings:
    scope: auto               # auto | local | global
  code_guidelines:
    enabled: true
    auto_detect: true
    file_patterns: []
```

Validate your `.smort.yaml` before committing using the **`.smort.yaml` Studio** tab in the [Smort Dashboard](https://smort-code-review.vercel.app/app) or via `POST /api/v1/validate`:

```bash
curl -sX POST https://smort-code-review.vercel.app/api/v1/validate \
  -H "Content-Type: text/yaml" \
  --data-binary @.smort.yaml
```

## SARIF 2.1.0 Code Scanning Export {#sarif-code-scanning}

Pass `--format sarif --audience agent` to `smort review` or `smort scan` to emit a standards-compliant [SARIF 2.1.0](https://docs.oasis-open.org/sarif/sarif/v2.1.0/sarif-v2.1.0.html) document suitable for GitHub **Security → Code scanning**:

```yaml
- name: Run Smort review (SARIF)
  env:
    BASE_REF: ${{ github.base_ref }}
    HEAD_REF: ${{ github.head_ref }}
  run: |
    smort review \
      --from "origin/$BASE_REF" \
      --to "origin/$HEAD_REF" \
      --format sarif \
      --audience agent > results.sarif

- name: Upload SARIF to GitHub Code Scanning
  uses: github/codeql-action/upload-sarif@v3
  with:
    sarif_file: results.sarif
```

## Interactive `@smort` PR Commands {#pr-commands}

Mention `@smort` (or `@smort-review`) in any pull request comment or inline review thread. Mentions inside fenced code blocks or blockquotes (`> ...`) are automatically ignored.

| Command | Action |
|---|---|
| `@smort review` | Trigger an incremental review on new commits |
| `@smort full review` | Re-review the entire pull request from scratch |
| `@smort summary` | Regenerate the sticky PR walkthrough summary |
| `@smort describe` / `@smort generate description` | Generate or refresh the PR title and description |
| `@smort generate sequence diagram` | Refresh the Mermaid architecture / flow diagram |
| `@smort generate docstrings` | Suggest docstrings for changed symbols |
| `@smort generate unit tests` | Suggest targeted unit tests for changed code |
| `@smort remember <rule>` | Save a persistent repository convention to Learnings |
| `@smort configuration` | Display the effective `.smort.yaml` configuration |
| `@smort resolve` | Resolve all open Smort review threads on the PR |
| `@smort pause` / `@smort resume` | Pause or resume automatic reviews on the PR |
| `@smort help` | Post the interactive command cheatsheet |
| `@smort <question>` | Ask a context-aware question about the diff or inline thread |

Reviewers can also tick the **Finishing Touches** checkboxes (`- [x] Generate docstrings` or `- [x] Generate unit tests`) directly inside Smort's sticky walkthrough comment to dispatch those actions without posting a new comment.

## See Also

[CI/CD](../cicd/) · [Model Configuration](../configuration/) · [CLI Reference](../cli-reference/) · [Advanced Configuration](../advanced-configuration/)
