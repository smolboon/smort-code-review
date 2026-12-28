# Coding agent plugins

Smort Code Review ships platform-specific integrations for Claude Code,
GitHub Copilot CLI, Codex, Cursor, Google Antigravity, Kimi Code, MiniMax Code,
OpenCode, and QCA Forward. Choose your platform below instead of adapting installation
instructions written for a different agent.

All integrations require Git 2.41 or later. Install the `smort` CLI first:

```bash
npm install -g @smolboon/smort-code-review
```

Configure and test an Smort LLM before running a review, unless you plan to use
[Delegation Mode](https://smort-code-review.vercel.app/docs/delegate):

```bash
smort config provider
smort config model
ocr llm test
```

## Claude Code

Run these commands inside Claude Code:

```text
/plugin marketplace add smolboon/smort-code-review
/plugin install smort-code-review@smort-code-review
```

This installs the `/smort-code-review:review` and
`/smort-code-review:delegate-review` slash commands. See the
[Claude Code guide](https://smort-code-review.vercel.app/docs/claude-code) for manual
installation, usage, and behavior.

## Copilot CLI

Install the plugin, which adds the two Agent Skills `smort-code-review` and
`smort-code-review-delegate`. Mention `/smort-code-review` or just describe the
task; Copilot picks the skill.

```bash
copilot plugin install smolboon/smort-code-review:plugins/smort-code-review
```

Copilot CLI's installer warns that direct installs (repo/path/URL) are
deprecated in favor of `plugin@marketplace`; once this repository's marketplace
index points at the plugin root, `copilot plugin install <name>@smort-code-review`
becomes the recommended form.
Remove it with `copilot plugin uninstall smort-code-review`. See the
[Copilot CLI guide](https://smort-code-review.vercel.app/docs/copilot-cli) for usage and
manual installation.

## Codex

The marketplace installs the self-contained `codex/` directory, not the parent
directory whose `plugin.json` belongs to Copilot CLI. Both packages bundle a
copy of the repository's `skills/` tree so each can be installed on its own.
Update skills at the repository root and copy them into both packages; CI checks
that the bundled files match, including the PR review helper.

Add this repository as a Codex marketplace, then start Codex:

```bash
codex plugin marketplace add smolboon/smort-code-review
codex
```

Open `/plugins`, install and enable **Smort Code Review**, then start a new task.
The plugin exposes callable review skills backed by the local `smort` CLI. For
example:

```text
@Smort Code Review review my current changes
@Smort Code Review review this branch against main
@Smort Code Review review and fix high-confidence issues
```

The default review skill runs `smort review`, which calls the LLM configured for
`smort`, not the Codex session. To review with your existing Codex quota and no
Smort LLM setup, use the delegate skill. It runs `smort delegate preview` and
`smort delegate rule` for file selection and rules, and Codex itself performs the
review:

```text
@Smort Code Review delegate review my current changes
```

## Cursor

This repository includes a Cursor plugin manifest at
[`.cursor-plugin/plugin.json`](.cursor-plugin/plugin.json). For a local manual
installation, copy the entire `plugins/smort-code-review/` directory to:

```text
~/.cursor/plugins/local/smort-code-review/
```

Verify that the manifest is located at
`~/.cursor/plugins/local/smort-code-review/.cursor-plugin/plugin.json`, then
restart Cursor or run **Developer: Reload Window**. The plugin provides the
portable Smort review skills from the bundled `skills/` directory.

See the [Cursor plugin documentation](https://cursor.com/docs/plugins) for
plugin loading and management details.

## Google Antigravity

[简体中文安装说明](../../pages/src/content/docs/zh/integrations/agent-skill.md#google-antigravity)

Install the plugin from the repository with the Antigravity CLI:

```bash
agy plugin install https://github.com/smolboon/smort-code-review
```

To install from a local checkout, run the script below from the Smort repository
root using Bash (Git Bash on Windows). It extracts the manifest, skills, logo
and license from `HEAD` into a temporary directory and installs the plugin from there.

```bash
bash .antigravity-plugin/install-local.sh
```

Run `agy plugin list --json` to check that both skills are installed. Start `agy`
in the project you want to review. If the commands are missing in an existing
CLI session, run `/skills reload`.

- `/smort-code-review` runs the review with the model configured in Smort.
- `/smort-code-review-delegate` uses the Antigravity session's model to review
  changes and report findings. In
  [delegation mode](https://smort-code-review.vercel.app/docs/delegate), the local `smort`
  CLI selects files and supplies the review rules.

## Kimi Code

This repository is itself a Kimi Code plugin. The manifest lives at the
repository root ([`.kimi-plugin/plugin.json`](../../.kimi-plugin/plugin.json))
because Kimi Code treats the repository root as the plugin root when installing
from GitHub; its `skills` and `commands` paths point down into this directory.

Run this inside Kimi Code:

```text
/plugins install https://github.com/smolboon/smort-code-review
```

Then run `/reload` (or start a new session) to activate the plugin. It
provides the `/smort-code-review:review` and `/smort-code-review:delegate-review`
slash commands plus the portable Smort review skills, backed by the local `smort`
CLI.

Plugins are installed per-user and apply to every project. Manage the
installation with `/plugins list`, `/plugins info smort-code-review`,
`/plugins disable smort-code-review`, and `/plugins remove smort-code-review`.
See the
[Kimi Code plugin documentation](https://www.kimi.com/code/docs/en/kimi-code-cli/customization/plugins.html)
for details.

## MiniMax Code

MiniMax Code (`mcode`) loads Agent Skills from `~/.minimax/skills`, or from
`$MINIMAX_DATA_DIR/skills` when `MINIMAX_DATA_DIR` is set, and from
`.minimax/skills` in the project. The
[skills CLI](https://github.com/vercel-labs/skills) supports MiniMax Code as
the `minimax-code` agent.

Install the skills for your user:

```bash
npx skills add smolboon/smort-code-review -a minimax-code -g
```

Or omit `-g` to install them into `.minimax/skills` in the current project.
When `MINIMAX_DATA_DIR` is set, copy the skill folders from [`skills/`](../../skills/)
into `$MINIMAX_DATA_DIR/skills` instead.
Start `mcode` in the project you want to review and ask it to use the skill:

- `smort-code-review` runs the review with the model configured in Smort.
- `smort-code-review-delegate` uses the MiniMax Code session's model to review
  changes and report findings. In
  [delegation mode](https://smort-code-review.vercel.app/docs/delegate), the local `smort`
  CLI selects files and supplies the review rules.

## OpenCode

OpenCode supports both direct review and delegated review using the host model's
subscription quota via the dual-form plugin (OpenCode 1.x and 2.x).

It provides native tools (`ocr_review`, `ocr_health`, `ocr_delegate_preview`,
`ocr_delegate_rule`) and slash commands (`/smort-review`, `/ocr-health`,
`/ocr-delegate-review`, `/ocr-delegate`).

See the [OpenCode integration guide](opencode/README.md) for installation,
configuration, and usage details.

## QCA Forward

QCA Forward uses the host model through Smort delegation mode. Publish the
`smort-code-review-delegate` Skill, preinstall Smort in the referenced QCA
environment, and create a Forward Template from the bundled example. No OCR
LLM endpoint is required.

See the [QCA Forward integration guide](qca/README.md) and
[template example](qca/template.example.json).
