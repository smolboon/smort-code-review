---
title: Coding Agents
---

Smort Code Review integrates with coding agents through platform-specific plugins and portable Agent Skills.

Choose your platform, then decide which model will review the code. Both modes use Git 2.41+ and the `smort` CLI.

## Choose your agent

| Agent | Integration | Setup |
| --- | --- | --- |
| Claude Code | Slash commands | [Claude Code guide](../claude-code/) |
| GitHub Copilot CLI | Agent Skills | [Copilot CLI guide](../copilot-cli/) |
| Codex | Agent Skills | [Codex setup](https://github.com/smolboon/smort-code-review/blob/main/plugins/smort-code-review/README.md#codex) |
| Cursor | Agent Skills | [Cursor setup](https://github.com/smolboon/smort-code-review/blob/main/plugins/smort-code-review/README.md#cursor) |
| Google Antigravity | Agent Skills | [Antigravity setup](../agent-skill/#google-antigravity) |
| OpenCode | Native tools | [OpenCode guide](https://github.com/smolboon/smort-code-review/blob/main/plugins/smort-code-review/opencode/README.md) |

## Choose a review mode

- **Smort-managed review.** Smort performs the review using its [configured LLM](../../configuration/).
- **Delegated review.** The host agent reviews with its own model. Smort selects files and supplies review rules. See [Delegation Mode](../delegate/).

Every integration in the table supports both modes.

## Other coding agents

For coding agent integrations on other platforms, follow the [Agent Skill guide](../agent-skill/) if your agent can load Agent Skills and run local commands.
