# Agent Guidelines for smort-code-review

This file provides instructions for AI coding assistants working on this project.

## Project Overview

Smort Code Review (`smort`) is an AI-powered code review CLI and platform written in Go (module: `github.com/smolboon/smort-code-review`).

## Git Commit Notes

- Before committing, run a local review when a provider is configured:

  ```bash
  smort review --audience agent --background "briefly summarize the background requirements"
  ```

- Commit messages must be written in English.
- Verify line endings are LF, not CRLF. Run `git add --renormalize .` if needed.

## License Headers & Attribution

- Every source file (`.go`, `.js`, `.mjs`, `.ts`, `.tsx`, `.kt`, `.kts`, `.sh`, `.py`, `.css`) must have an SPDX license header.
- Retain upstream `Copyright 2026 alibaba/open-code-review Contributors` lines on derived files in accordance with Apache-2.0 Section 4(c), alongside `Copyright 2026 smolboon / smort-code-review Contributors` and root [NOTICE](NOTICE).
- After creating new files, run `make license-add` to add the SPDX header automatically.

## Code Style

- **Comment sparingly, and only to explain "why".** Capture intent, invariants, or non-obvious constraints rather than restating what the code already expresses.
- After writing code, run `make check`. It checks licenses, English-only rules, formatting, tidying, and `go vet`.
- **Source files are written in English** — comments, identifiers, and strings alike. `make english-check` enforces this in CI. Use `allow-non-english: <reason>` only for intentional encoding fixtures or localized UI tables listed in `allowedPrefixes` in `scripts/verify-english-only.go`.

## Provider Presets

When changing built-in provider metadata or model lists in
`internal/llm/providers.go`, run `go generate ./internal/llm` from the
repository root. Commit both generated files with the registry change;
do not edit them by hand:

- `extensions/frontend/src/shared/providers.generated.ts`
- `extensions/idea/src/main/kotlin/io/github/smolboon/smort/idea/services/ProviderNames.generated.kt`

## Testing

- Run unit tests with `make test`, not `go test` directly (`make test` sets `LC_ALL=C` and isolates `SMORT_HOME`).
- Maintain at least 90% Go coverage via `make coverage`.
- Run Node/Action contract tests with `npm run test:launcher && npm run test:update && npm run test:github-actions`.
