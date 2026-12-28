<div align="center">
  <a href="https://smort-code-review.vercel.app">
    <img src="imgs/logo-core.svg" alt="Smort Code Review logo" width="180" />
  </a>
  <h1>Smort Code Review</h1>
  <p>AI-powered code review across GitHub pull requests, terminal CLI, IDEs, and coding agents.</p>
</div>

<p align="center">
  <a href="https://github.com/smolboon/smort-code-review/actions/workflows/ci.yml"><img alt="CI status" src="https://img.shields.io/github/actions/workflow/status/smolboon/smort-code-review/ci.yml?style=flat-square" /></a>
  <a href="https://github.com/smolboon/smort-code-review/blob/main/LICENSE"><img alt="License" src="https://img.shields.io/github/license/smolboon/smort-code-review?style=flat-square" /></a>
</p>
<p align="center">
  <a href="#supported-platforms"><img alt="Windows" src="https://img.shields.io/badge/Windows-supported-blue.svg" /></a>
  <a href="#supported-platforms"><img alt="macOS" src="https://img.shields.io/badge/macOS-supported-blue.svg" /></a>
  <a href="#supported-platforms"><img alt="Linux" src="https://img.shields.io/badge/Linux-supported-blue.svg" /></a>
  <a href="#supported-agents"><img alt="Claude Code" src="https://img.shields.io/badge/Claude_Code-supported-blueviolet.svg" /></a>
  <a href="#supported-agents"><img alt="Codex" src="https://img.shields.io/badge/Codex-supported-blueviolet.svg" /></a>
  <a href="#supported-agents"><img alt="Copilot CLI" src="https://img.shields.io/badge/Copilot_CLI-supported-blueviolet.svg" /></a>
  <a href="#supported-agents"><img alt="Cursor" src="https://img.shields.io/badge/Cursor-supported-blueviolet.svg" /></a>
  <a href="#supported-agents"><img alt="Antigravity" src="https://img.shields.io/badge/Antigravity-supported-blueviolet.svg" /></a>
</p>

---

## What is Smort Code Review?

Smort Code Review (`smort`) combines a **deterministic engineering pipeline** with a **tool-using LLM review agent** to catch real bugs, security flaws, and regressions with line-level precision.

It inspects Git diffs or full files, bundles related changes, reads full surrounding source and callers, positions findings accurately, and produces structured review comments and behavior/impact analyses — in your terminal, in VS Code / Cursor / Windsurf and JetBrains IDEs, inside coding agents, and on GitHub pull requests.

Visit [smort-code-review.vercel.app](https://smort-code-review.vercel.app) for documentation.

### Core Design: Deterministic Engineering x Agent Hybrid

- **Precise file selection & bundling** — Deterministically selects reviewable files and groups related files into isolated concurrent review subtasks that scale cleanly on large changesets.
- **Fine-grained path rules** — Applies language and path-matched rules so model attention stays sharp.
- **External positioning & reflection** — Dedicated re-location and reflection passes verify line numbers and filter noise before reporting findings.
- **Behavior & impact analysis (`--analysis`)** — Runs alongside line-level review to summarize before/after behavior changes and pre-merge decisions.

## How to Use

<a id="supported-platforms"></a>

### Prerequisites

- **Operating system:** Windows, macOS, or Linux.
- **Git >= 2.41** — Required for diff generation, code search, and repository operations.

<a id="supported-agents"></a>

### Agent Skills

Use Smort inside Claude Code, Codex, Copilot CLI, Cursor, Google Antigravity, or OpenCode:

```bash
npx skills add smolboon/smort-code-review
```

| | Native mode | Delegation mode |
|---|---|---|
| Skill | [`smort-code-review`](skills/smort-code-review/SKILL.md) | [`smort-code-review-delegate`](skills/smort-code-review-delegate/SKILL.md) |
| Who reviews? | Smort's specialized review agent and pipeline | Your host coding agent following Smort's pipeline and guardrails |
| Model & auth | Smort's own provider configuration | Your host agent's existing model and authentication |

See the [agent setup guide](plugins/smort-code-review/README.md) for host-specific plugin instructions.

### CLI

#### Install

```bash
npm install -g @smolboon/smort-code-review
```

Or install the standalone binary directly:

```bash
curl -fsSL https://smort-code-review.vercel.app/install.sh | sh
```

#### Quick Start

```bash
# Configure an LLM provider and model
smort config provider
smort config model

# Review staged, unstaged, and untracked workspace changes
smort review

# Review current branch against main
smort review --from main

# Review a single commit with behavior & impact analysis
smort review --commit abc123 --analysis

# Full-file scan (no diff required)
smort scan --path internal/agent

# Delegation mode (uses your host coding agent's model)
smort delegate preview
smort delegate rule src/main.go
```

### GitHub Pull Request Reviews

Add Smort to any GitHub repository using the reusable action (`smolboon/smort-code-review@v1`) — see [examples/github_actions/README.md](examples/github_actions/README.md) for sticky summaries, incremental deduplication, commitable inline suggestions, and range checkpoints.

## Documentation

Documentation lives in [`pages/src/content/docs/en/`](pages/src/content/docs/en/) and is deployed to **[smort-code-review.vercel.app/docs](https://smort-code-review.vercel.app/docs)**:

- [Quickstart](https://smort-code-review.vercel.app/docs/quickstart)
- [Installation](https://smort-code-review.vercel.app/docs/installation)
- [CLI Reference](https://smort-code-review.vercel.app/docs/cli-reference)
- [Review Rules](https://smort-code-review.vercel.app/docs/review-rules)
- [Configuration](https://smort-code-review.vercel.app/docs/configuration)
- [CI/CD Integration](https://smort-code-review.vercel.app/docs/cicd)
- [Session Viewer](https://smort-code-review.vercel.app/docs/viewer)
- [IDE Extensions — VS Code](extensions/vscode/README.md) and [IntelliJ IDEA](extensions/idea/README.md)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) for development setup, coding guidelines, and testing commands.

## License & Attribution

Licensed under [Apache-2.0](LICENSE). Copyright 2026 smolboon / smort-code-review Contributors.

Derived from `alibaba/open-code-review` (Apache-2.0) — see [NOTICE](NOTICE) for full attribution details.
