---
title: Agent Skills
---

Choose your platform, then decide which model will review the code. Both modes use Git 2.41+ and the `smort` CLI. [Coding Agents](../integrations/coding-agents/)

## Install

Run from inside the project where you want the skill available:

```bash
npx skills add smolboon/smort-code-review --skill smort-code-review
```

This installs the skill directory from the
[skills registry](https://github.com/smolboon/smort-code-review/blob/main/skills/smort-code-review/SKILL.md)
and drops it into the project so any coding agent that respects the
skills convention picks it up on the next invocation. Re-run the
command to update the skill to the latest version.

> **Prerequisites:** native mode needs an Smort model provider configured
> locally; do not paste credentials into the conversation. If `smort` is
> missing, the skill's troubleshooting instructions cover installation via
> `npm install -g @smolboon/smort-code-review`. Only GitHub PR mode also
> needs Python 3 and authenticated `gh`. See [Configuration](../../configuration/).

## Run a review {#usage}

```text
Use smort-code-review to review my local changes.
```

To use your agent’s subscription, ask for `smort-code-review-delegate`. Your agent’s usage limits and fees still apply.

```bash
npx skills add smolboon/smort-code-review --skill smort-code-review-delegate
```

```text
Use smort-code-review-delegate to review my local changes.
```

[GitHub PR](https://github.com/smolboon/smort-code-review/blob/main/skills/smort-code-review/SKILL.md) · [FAQ](../faq/)

<details>
<summary>Install manually</summary>

If you'd rather install the skill globally instead of per-project, copy
the folder into your skills directory:

```bash
mkdir -p ~/.claude/skills
cp -R /path/to/smort-code-review/skills/smort-code-review ~/.claude/skills/
```

This makes the skill available to every project on the machine.

</details>

### Google Antigravity

Both skills require Git 2.41 or later and the `smort` CLI.

```bash
agy plugin install https://github.com/smolboon/smort-code-review
```

To install from a local checkout, run `bash .antigravity-plugin/install-local.sh` from the Smort repository root (Git Bash on Windows). The script extracts the plugin files from `HEAD` and installs them.

Run `agy plugin list --json` to check that both skills are installed. Start `agy` in the project you want to review. If the commands are missing in an existing CLI session, run `/skills reload`.

- `/smort-code-review` runs the review with the model configured in Smort.
- `/smort-code-review-delegate` uses the Antigravity session's model to review changes and report findings. In [delegation mode](https://smort-code-review.vercel.app/docs/delegate), the local `smort` CLI selects files and supplies the review rules.

[Coding Agents](../integrations/coding-agents/) · [Delegation Mode](../integrations/delegate/)
