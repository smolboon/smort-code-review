---
title: Claude Code
---

Install the bundled command so Smort runs end-to-end inside
[Claude Code](https://docs.anthropic.com/en/docs/claude-code) — review
the diff, classify findings, and automatically apply fixes for the
ones worth adopting.

## Install

Run these two commands **inside Claude Code**:

```bash
/plugin marketplace add smolboon/smort-code-review
/plugin install smort-code-review@smort-code-review
```

This registers the `/smort-code-review:review` slash command and keeps
it updateable through `/plugin`.

## Run a review {#usage}

`/smort-code-review:review` → [Model Configuration](../configuration/)

`/smort-code-review:delegate-review` → [Delegation Mode](../integrations/delegate/)

```
/smort-code-review:review
/smort-code-review:review review this PR against main
/smort-code-review:review focus on race conditions in commit abc123
```

<details>
<summary>What the command does</summary>

The command prompt is short — three steps:

1. **Run the review.** Invoke `smort review --audience agent` with the
   flags inferred from your request (plus an optional `--background`
   when you've described requirement context). Output is captured with
   a 5-minute timeout.
2. **Filter and evaluate.** Classify each comment as **High** /
   **Medium** / **Low**. Low-confidence comments (likely false
   positives, nitpicks, lacking context) are dropped silently; the
   rest are displayed.
3. **Fix.** Automatically apply fixes for the High/Medium items worth
   adopting. Unlike the [Agent Skill](../agent-skill/), this command
   **auto-fixes by default** — it's the right surface for a "review
   and clean up" workflow, not a "show me a diff" workflow.

If you want the command to ask before touching code, or to tighten the
triage rubric, edit your local copy of the prompt. Claude Code
re-reads commands on every invocation, so no restart is needed.

</details>

<details>
<summary>Install a command file manually</summary>

If you'd rather skip the plugin marketplace, drop the command file
straight into `.claude/commands/`. This registers as `/smort-code-review`
(without the `:review` suffix).

**Project-level** (commit alongside the repo so the team shares it):

```bash
mkdir -p .claude/commands
curl -o .claude/commands/smort-code-review.md \
  https://raw.githubusercontent.com/smolboon/smort-code-review/main/plugins/smort-code-review/claude-code/commands/review.md
```

**User-level** (available in every project on the machine):

```bash
mkdir -p ~/.claude/commands
curl -o ~/.claude/commands/smort-code-review.md \
  https://raw.githubusercontent.com/smolboon/smort-code-review/main/plugins/smort-code-review/claude-code/commands/review.md
```

</details>

[FAQ](../faq/)
