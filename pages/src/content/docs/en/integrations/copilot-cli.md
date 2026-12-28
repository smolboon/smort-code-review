---
title: GitHub Copilot CLI
---

Run Smort end-to-end inside
[GitHub Copilot CLI](https://docs.github.com/en/copilot/concepts/agents/about-copilot-cli)
through the same portable [Agent Skill](../agent-skill/) used by other
coding agents: review the diff, classify findings, and fix the ones
worth adopting. The integration is a copy-and-go skill — it installs no
hooks, adds no required instructions, and changes no repository
behavior.

## Install

Install the plugin (recommended):

```bash
copilot plugin install smolboon/smort-code-review:plugins/smort-code-review
```

This installs the `smort-code-review` and `smort-code-review-delegate` skills.
Remove it with `copilot plugin uninstall smort-code-review`.

Copilot CLI's installer currently warns that direct plugin installs
(repo/path/URL) are deprecated in favor of marketplace installs; a marketplace
entry may make `plugin@smort-code-review` the recommended form later.

## Use

Mention the skill explicitly with `/smort-code-review`, or just describe
the task — Copilot picks the skill from its description:

```
/smort-code-review
/smort-code-review 42
/smort-code-review focus on race conditions in commit abc123
```

| You say | What the skill runs |
| --- | --- |
| "review my changes" | `smort review --audience agent --analysis --format json` (staged, unstaged, untracked) |
| `42` | `python3 "$SKILL_DIR/scripts/review_pr.py" 42` |
| "review commit abc123" | `smort review --audience agent --commit abc123 --analysis --format json` |

The skill drives `smort` with its own configured model and reports
findings grouped by severity. If you would rather not configure a
separate LLM for `smort`, try [Delegation Mode](../delegate/) — the host
agent (Copilot) supplies the model and `smort` only selects files and
resolves rules.

To use your agent’s subscription, ask for `smort-code-review-delegate`. Your agent’s usage limits and fees still apply.

```text
Use smort-code-review-delegate to review my local changes.
```

<details>
<summary>Manual alternative: copy the skill</summary>

Copy the skill into a directory Copilot CLI discovers. **Project-level**
(commit it so the team shares it):

```bash
mkdir -p .github/skills
curl -fsSL https://github.com/smolboon/smort-code-review/archive/refs/heads/main.tar.gz |
  tar -xz -C .github/skills --strip-components=2 smort-code-review-main/skills/smort-code-review
```

**User-level** (available in every project on the machine):

```bash
mkdir -p ~/.copilot/skills
curl -fsSL https://github.com/smolboon/smort-code-review/archive/refs/heads/main.tar.gz |
  tar -xz -C ~/.copilot/skills --strip-components=2 smort-code-review-main/skills/smort-code-review
```

Copilot CLI also discovers `.agents/skills/` and `.claude/skills/` in
the project; project skills win over personal ones with the same name.
Check what is loaded with `/skills list` inside a session (or
`copilot skill list` outside one). Manually copied skills take effect
after `/skills reload` or a new session; installed plugins are updated by
reinstalling (`copilot plugin install` again) or `copilot plugin update`.

</details>

## Headless runs

```bash
copilot -p "Review the current branch with /smort-code-review and report the findings." \
  --allow-tool='shell(ocr:*)'
```

- `--allow-tool='shell(ocr:*)'` pre-approves `smort` shell commands only — it
  does not authorize file edits. In non-interactive (`-p`) sessions, actions
  that would need approval are denied rather than paused; interactive
  sessions pause for approval instead. To have Copilot apply fixes, run
  interactively (or deliberately extend the allowlist to editing tools).
- Project-level skills (`.github/skills/`) may be skipped in non-interactive
  sessions in untrusted folders; Copilot CLI v1.0.107+ offers
  `--trust-folder` to trust the folder for a single session.
- With the Copilot sandbox enabled, `smort` needs network access to your
  LLM endpoint and both read and write access to `~/.smort/`
  (it stores session state).
- `--output-format json` emits Copilot's JSONL session events; the review
  result itself is `smort`'s JSON, obtained by explicitly running
  `smort review --format json --audience agent`.

For deterministic CI gates, skip the agent and invoke `smort` directly —
see [CI/CD](../cicd/).

## Troubleshooting

- **Skill not listed** — confirm the path (`~/.copilot/skills/` or
  `<repo>/.github/skills/`), then run `/skills reload` or start a new
  session.
- **`ocr: command not found`** — install with
  `npm i -g @smolboon/smort-code-review`.
- **Review fails with an LLM error** — configure a provider and test it
  with `smort llm test`; see [Configuration](../configuration/).
- **Copilot keeps asking to approve `smort`** — allow
  `shell(ocr:*)` via `--allow-tool` or approve it permanently at the
  prompt.

[Coding Agents](../integrations/coding-agents/)
