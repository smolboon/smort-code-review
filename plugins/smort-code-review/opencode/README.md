# OpenCode integration

This integration exposes SmortCodeReview as native tools and slash commands in
[OpenCode](https://opencode.ai/).

It registers:

- `ocr_review` — review workspace changes, one commit, or a ref range and
  return structured JSON findings.
- `ocr_health` — show the installed Smort version and test its configured LLM
  connection.
- `ocr_delegate_preview` — determine reviewable files, mode, and ref metadata for
  delegated review without calling an LLM.
- `ocr_delegate_rule` — retrieve resolved review rules grouped by content for
  specified file paths without calling an LLM.
- `/smort-review` and `/ocr-health` — convenient prompts that invoke the tools.
- `/ocr-delegate-review` and `/ocr-delegate` — prompts that drive the 4-step
  delegated review workflow using OpenCode's current model.

Existing user commands with any registered name are preserved.

## Prerequisites

Both review modes require Git 2.41 or later and the `smort` CLI. Install the CLI
with npm.

```bash
npm install -g @smolboon/smort-code-review
```

Configure the provider and model for Smort-managed reviews, then test the
connection.

```bash
smort config provider
smort config model
ocr llm test
```

Delegated reviews use the model configured in OpenCode and require no separate
Smort LLM provider or API key.

The single plugin file (`smort-code-review.ts`) serves both OpenCode versions:
V1 reads its `server`
entrypoint, V2 reads its `id` + `setup` entrypoint
([dual plugin form](https://opencode.ai/v2/docs/build/plugins#support-v1)).
Both versions use `@opencode-ai/plugin`. OpenCode 2.x supplies its plugin
context directly; no separate `@opencode/plugin` installation is needed.

## Install globally

```bash
mkdir -p ~/.config/opencode/plugins
curl -fsSL \
  https://raw.githubusercontent.com/smolboon/smort-code-review/main/plugins/smort-code-review/opencode/smort-code-review.ts \
  -o ~/.config/opencode/plugins/smort-code-review.ts
```

Then install the runtime dependency (otherwise the
server log shows `Cannot find package ...` and the plugin fails to load):

```bash
cd ~/.config/opencode
npm init -y # skip if package.json already exists
npm install @opencode-ai/plugin
```

Restart OpenCode after installation.

## Install for one project

Run this from the project root:

```bash
mkdir -p .opencode/plugins
curl -fsSL \
  https://raw.githubusercontent.com/smolboon/smort-code-review/main/plugins/smort-code-review/opencode/smort-code-review.ts \
  -o .opencode/plugins/smort-code-review.ts
```

Then add the runtime dependency to the project's
`.opencode/package.json` as above. Commit the plugin file if the
integration should be shared with the project.

## Usage

Use the registered commands:

```text
/smort-review current workspace; focus on authentication regressions
/smort-review compare main to feature/auth-refresh
/ocr-health
```

Or ask OpenCode naturally:

```text
Use ocr_review to review my current changes. The goal is to add rate limiting
without changing the public API.
```

Set `preview` to `true` to inspect which files would be reviewed without making
an LLM request.

When the review context is too long to pass inline, write it to a Markdown file
and set `backgroundFile` to its path; a relative path resolves against the
repository root. It cannot be combined with `background`.

### Delegated Review (using OpenCode's model)

When you want OpenCode's current model to perform the review reasoning using your
existing OpenCode subscription quota without configuring an Smort model endpoint:

```text
/ocr-delegate-review
/ocr-delegate-review compare main to feature/auth-refresh
```

Or ask OpenCode naturally:

```text
Use ocr_delegate_preview and ocr_delegate_rule to review my changes with your own model.
```

The delegated workflow separates into four distinct steps:
1. **File selection** (`ocr_delegate_preview`) — Smort discovers changed files and ref metadata.
2. **Rule review** (`ocr_delegate_rule`) — Smort fetches checklist rules for those files.
3. **LLM review** — OpenCode's current model inspects diffs and evaluates the code.
4. **Result summarization** — OpenCode reports structured findings by severity with line references.

## Behavior and safety

- Reviews use `--audience agent` and JSON output.
- The process is launched with an argument array and `shell: false`.
- Background context uses Smort's sanitised 8,000-character file input through a
  private temporary file, removed after success, failure, cancellation, or timeout.
- Tool-driven reviews default to a 30-minute overall timeout and a 10 MiB output limit.
- Cancelling the OpenCode tool terminates the Smort process (1.x; on 2.x
  the tool API has no abort signal, so cancellation relies on the overall
  timeout).
- Smort credentials remain in the existing Smort configuration or environment.
- Workspace mode includes staged, unstaged, and untracked files.

## Development

```bash
cd plugins/smort-code-review/opencode
npm install
npm run check
```
