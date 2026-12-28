// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

const MAX_YAML_BYTES = 64 * 1024;

const ALLOWED_TOP_KEYS = new Set([
  "language",
  "tone_instructions",
  "early_access",
  "reviews",
  "chat",
  "knowledge_base",
]);

const ALLOWED_REVIEWS_KEYS = new Set([
  "profile",
  "high_level_summary",
  "sequence_diagrams",
  "collapse_walkthrough",
  "review_status",
  "commit_status",
  "auto_resolve_outdated",
  "ai_agent_prompts",
  "ai_slop_detection",
  "effort",
  "max_tokens_budget",
  "path_filters",
  "path_instructions",
  "auto_review",
  "finishing_touches",
  "pre_merge_checks",
  "tools",
]);

const ALLOWED_TOOLS = new Set([
  "ast_grep",
  "gitleaks",
  "semgrep",
  "golangci_lint",
  "ruff",
  "eslint",
  "biome",
  "shellcheck",
  "actionlint",
  "hadolint",
]);

const ALLOWED_PROFILES = new Set(["chill", "assertive"]);
const ALLOWED_EFFORTS = new Set(["low", "medium", "high"]);
const ALLOWED_SCOPES = new Set(["auto", "local", "global"]);

function stripQuotes(val) {
  const s = val.trim();
  if ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))) {
    return s.slice(1, -1);
  }
  return s;
}

function stripInlineComment(val) {
  let inSingle = false;
  let inDouble = false;
  for (let i = 0; i < val.length; i++) {
    const ch = val[i];
    if (ch === "'" && !inDouble) inSingle = !inSingle;
    else if (ch === '"' && !inSingle && val[i - 1] !== "\\") inDouble = !inDouble;
    else if (ch === "#" && !inSingle && !inDouble && (i === 0 || /\s/.test(val[i - 1]))) {
      return val.slice(0, i).trim();
    }
  }
  return val.trim();
}

export function validateSmortYaml(rawYaml) {
  const errors = [];
  const summary = {
    language: "en-US",
    profile: "assertive",
    effort: "medium",
    enabled_tools: [],
  };

  if (typeof rawYaml !== "string" || !rawYaml.trim()) {
    return { valid: false, errors: ["YAML content is empty"], summary };
  }
  if (Buffer.byteLength(rawYaml, "utf8") > MAX_YAML_BYTES) {
    return { valid: false, errors: [`YAML exceeds maximum size of ${MAX_YAML_BYTES} bytes`], summary };
  }

  const lines = rawYaml.replace(/\r\n/g, "\n").split("\n");
  // Stack of { indent, key } representing nested mapping paths.
  const stack = [];
  let inBlockScalarIndent = -1;
  const toolEnabled = new Map();

  for (let idx = 0; idx < lines.length; idx++) {
    const lineNo = idx + 1;
    const raw = lines[idx];
    if (!raw.trim() || raw.trim().startsWith("#")) continue;

    if (/^\t/.test(raw)) {
      errors.push(`line ${lineNo}: tabs are not allowed for YAML indentation`);
      continue;
    }

    const indent = raw.length - raw.trimStart().length;
    const trimmed = raw.trim();

    if (inBlockScalarIndent >= 0) {
      if (indent > inBlockScalarIndent) continue;
      inBlockScalarIndent = -1;
    }

    if (trimmed === "---" || trimmed === "...") continue;
    if (trimmed.startsWith("- ") || trimmed === "-") {
      continue;
    }

    const colonIdx = trimmed.indexOf(":");
    if (colonIdx <= 0) {
      errors.push(`line ${lineNo}: expected 'key: value' mapping entry`);
      continue;
    }

    const key = trimmed.slice(0, colonIdx).trim();
    const rawVal = stripInlineComment(trimmed.slice(colonIdx + 1));

    while (stack.length > 0 && stack[stack.length - 1].indent >= indent) {
      stack.pop();
    }

    const parentPath = stack.map((s) => s.key).join(".");
    const fullPath = parentPath ? `${parentPath}.${key}` : key;

    if (!parentPath && !ALLOWED_TOP_KEYS.has(key)) {
      errors.push(`line ${lineNo}: unknown top-level key '${key}'`);
    } else if (parentPath === "reviews" && !ALLOWED_REVIEWS_KEYS.has(key)) {
      errors.push(`line ${lineNo}: unknown reviews key '${key}'`);
    } else if (parentPath === "reviews.tools" && !ALLOWED_TOOLS.has(key)) {
      errors.push(`line ${lineNo}: unknown analyzer tool '${key}'`);
    }

    if (rawVal === "|" || rawVal === ">" || rawVal === "|-" || rawVal === ">-") {
      inBlockScalarIndent = indent;
      stack.push({ indent, key });
      continue;
    }

    if (rawVal === "") {
      stack.push({ indent, key });
      continue;
    }

    const val = stripQuotes(rawVal);

    if (fullPath === "language") {
      summary.language = val;
    } else if (fullPath === "reviews.profile") {
      if (!ALLOWED_PROFILES.has(val)) {
        errors.push(`line ${lineNo}: reviews.profile must be 'chill' or 'assertive', got '${val}'`);
      } else {
        summary.profile = val;
      }
    } else if (fullPath === "reviews.effort") {
      if (!ALLOWED_EFFORTS.has(val)) {
        errors.push(`line ${lineNo}: reviews.effort must be 'low', 'medium', or 'high', got '${val}'`);
      } else {
        summary.effort = val;
      }
    } else if (fullPath === "reviews.max_tokens_budget") {
      if (!/^\d+$/.test(val)) {
        errors.push(`line ${lineNo}: reviews.max_tokens_budget must be a non-negative integer`);
      }
    } else if (fullPath === "knowledge_base.learnings.scope") {
      if (!ALLOWED_SCOPES.has(val)) {
        errors.push(`line ${lineNo}: knowledge_base.learnings.scope must be 'auto', 'local', or 'global', got '${val}'`);
      }
    } else if (
      [
        "early_access",
        "reviews.high_level_summary",
        "reviews.sequence_diagrams",
        "reviews.collapse_walkthrough",
        "reviews.review_status",
        "reviews.commit_status",
        "reviews.auto_resolve_outdated",
        "reviews.ai_agent_prompts",
        "reviews.ai_slop_detection",
        "reviews.auto_review.enabled",
        "reviews.auto_review.drafts",
        "reviews.auto_review.incremental",
        "reviews.finishing_touches.docstrings.enabled",
        "reviews.finishing_touches.unit_tests.enabled",
        "chat.auto_reply",
        "knowledge_base.opt_out",
        "knowledge_base.code_guidelines.enabled",
        "knowledge_base.code_guidelines.auto_detect",
      ].includes(fullPath)
    ) {
      if (val !== "true" && val !== "false") {
        errors.push(`line ${lineNo}: ${fullPath} must be boolean ('true' or 'false'), got '${val}'`);
      }
    } else if (parentPath.startsWith("reviews.tools.") && key === "enabled") {
      const toolName = parentPath.slice("reviews.tools.".length);
      if (val !== "true" && val !== "false") {
        errors.push(`line ${lineNo}: ${fullPath} must be boolean ('true' or 'false')`);
      } else {
        toolEnabled.set(toolName, val === "true");
      }
    }
  }

  for (const [tool, enabled] of toolEnabled.entries()) {
    if (enabled) summary.enabled_tools.push(tool);
  }
  summary.enabled_tools.sort();

  return {
    valid: errors.length === 0,
    errors,
    summary,
  };
}

function json(status, body) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json; charset=utf-8" },
  });
}

export async function POST(request) {
  const contentType = (request.headers.get("content-type") || "").toLowerCase();
  const rawBody = await request.text();
  if (!rawBody.trim()) {
    return json(400, { valid: false, errors: ["request body is empty"] });
  }

  let yamlText = rawBody;
  if (contentType.includes("application/json")) {
    try {
      const parsed = JSON.parse(rawBody);
      if (typeof parsed?.yaml !== "string") {
        return json(400, { valid: false, errors: ["JSON body must include a string 'yaml' field"] });
      }
      yamlText = parsed.yaml;
    } catch {
      return json(400, { valid: false, errors: ["invalid JSON request body"] });
    }
  }

  const result = validateSmortYaml(yamlText);
  return json(200, result);
}
