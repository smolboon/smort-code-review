// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

const MAX_DIFF_BYTES = 256 * 1024;
const SUMMARY_MARKER = "<!-- smort-summary -->";
const ALLOWED_PROFILES = new Set(["assertive", "chill"]);

const GENERIC_TITLES = new Set([
  "wip",
  "tbd",
  "fix",
  "update",
  "changes",
  "test",
  "misc",
  "asdf",
  "tmp",
]);

const EFFORT_LABELS = {
  1: "Trivial",
  2: "Simple",
  3: "Moderate",
  4: "Complex",
  5: "High Risk",
};

const EFFORT_MINUTES = {
  1: 2,
  2: 5,
  3: 12,
  4: 25,
  5: 45,
};

const SECRET_RULES = [
  { label: "AWS Access Key", pattern: /\bAKIA[0-9A-Z]{12,}\b/ },
  { label: "GitHub Token", pattern: /\b(?:gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,})\b/ },
  { label: "API Secret Key (sk-)", pattern: /\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{12,}\b/ },
  { label: "Private Key Block", pattern: /-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----/ },
  { label: "Slack Token", pattern: /\bxox[baprs]-[A-Za-z0-9-]{10,}\b/ },
];

const TEST_FILE_RE =
  /(^|\/)(__tests__|tests?|specs?)\/|(_test\.go|\.(test|spec)\.[a-z0-9]+|Test\.(java|kt|scala|cs)|_spec\.rb|(^|\/)test_[^/]+\.py|_test\.py)$/i;

const SOURCE_FILE_RE =
  /\.(go|ts|tsx|js|jsx|mjs|cjs|py|rs|java|kt|kts|rb|php|c|cc|cpp|h|hpp|cs|swift|sh)$/i;

function stripQuotes(s) {
  const trimmed = String(s || "").trim();
  if (trimmed.startsWith('"') && trimmed.endsWith('"') && trimmed.length >= 2) {
    return trimmed.slice(1, -1);
  }
  return trimmed;
}

function stripHeaderPath(raw, prefix) {
  const withoutTab = String(raw || "").split("\t")[0].trim();
  const unquoted = stripQuotes(withoutTab);
  if (unquoted === "/dev/null") return "/dev/null";
  if (prefix && unquoted.startsWith(prefix)) {
    return unquoted.slice(prefix.length);
  }
  return unquoted;
}

function parseDiffGitHeader(line) {
  const rest = line.slice("diff --git ".length).trim();
  const quotedOrSimple = /^(?:"a\/([^"]+)"|a\/(\S+))\s+(?:"b\/([^"]+)"|b\/(\S+))$/.exec(rest);
  if (quotedOrSimple) {
    return {
      aPath: quotedOrSimple[1] || quotedOrSimple[2] || "",
      bPath: quotedOrSimple[3] || quotedOrSimple[4] || "",
    };
  }
  const splitIdx = rest.indexOf(" b/");
  if (rest.startsWith("a/") && splitIdx > 2) {
    return {
      aPath: rest.slice(2, splitIdx),
      bPath: rest.slice(splitIdx + 3),
    };
  }
  return { aPath: "", bPath: "" };
}

function scanAddedLineForSecrets(content, hitSet) {
  for (const rule of SECRET_RULES) {
    if (rule.pattern.test(content)) {
      hitSet.add(rule.label);
    }
  }
}

function parseDiffInternal(diffText) {
  const lines = String(diffText || "").replace(/\r\n/g, "\n").split("\n");
  const entries = [];
  let current = null;
  let inHunk = false;
  let oldRem = 0;
  let newRem = 0;
  let hasHunkCounts = false;

  for (const line of lines) {
    if (line.startsWith("diff --git ")) {
      const { aPath, bPath } = parseDiffGitHeader(line);
      current = {
        path: bPath || aPath,
        oldPath: aPath && bPath && aPath !== bPath ? aPath : "",
        status: "modified",
        insertions: 0,
        deletions: 0,
        secretHits: new Set(),
      };
      entries.push(current);
      inHunk = false;
      oldRem = 0;
      newRem = 0;
      hasHunkCounts = false;
      continue;
    }

    if (line.startsWith("@@ ")) {
      inHunk = true;
      const m = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(line);
      if (m) {
        oldRem = m[2] !== undefined ? Number(m[2]) : 1;
        newRem = m[4] !== undefined ? Number(m[4]) : 1;
        hasHunkCounts = true;
      } else {
        hasHunkCounts = false;
      }
      continue;
    }

    if (!inHunk) {
      if (current && line.startsWith("new file mode ")) {
        current.status = "added";
        continue;
      }
      if (current && line.startsWith("deleted file mode ")) {
        current.status = "deleted";
        continue;
      }
      if (current && line.startsWith("rename from ")) {
        current.oldPath = stripQuotes(line.slice("rename from ".length));
        current.status = "renamed";
        continue;
      }
      if (current && line.startsWith("rename to ")) {
        current.path = stripQuotes(line.slice("rename to ".length));
        current.status = "renamed";
        continue;
      }
      if (line.startsWith("--- ")) {
        const p = stripHeaderPath(line.slice(4), "a/");
        if (!current) {
          current = {
            path: p === "/dev/null" ? "" : p,
            oldPath: "",
            status: p === "/dev/null" ? "added" : "modified",
            insertions: 0,
            deletions: 0,
            secretHits: new Set(),
          };
          entries.push(current);
        } else if (p === "/dev/null") {
          current.status = "added";
        } else if (!current.path) {
          current.path = p;
        }
        continue;
      }
      if (line.startsWith("+++ ")) {
        const p = stripHeaderPath(line.slice(4), "b/");
        if (!current) {
          current = {
            path: p === "/dev/null" ? "" : p,
            oldPath: "",
            status: p === "/dev/null" ? "deleted" : "modified",
            insertions: 0,
            deletions: 0,
            secretHits: new Set(),
          };
          entries.push(current);
        } else if (p === "/dev/null") {
          current.status = "deleted";
        } else {
          if (current.status === "modified" && current.path && current.path !== p && !current.oldPath) {
            current.oldPath = current.path;
            current.status = "renamed";
          }
          current.path = p;
        }
        continue;
      }
      if (
        line.startsWith("index ") ||
        line.startsWith("old mode ") ||
        line.startsWith("new mode ") ||
        line.startsWith("similarity index ") ||
        line.startsWith("dissimilarity index ") ||
        line.startsWith("Binary files ") ||
        line.startsWith("GIT binary patch") ||
        line.startsWith("\\ No newline at end of file")
      ) {
        continue;
      }
      // Support simplified pasted diffs that omit @@ hunk headers.
      if (current && line.startsWith("+") && !line.startsWith("+++")) {
        current.insertions += 1;
        scanAddedLineForSecrets(line.slice(1), current.secretHits);
      } else if (current && line.startsWith("-") && !line.startsWith("---")) {
        current.deletions += 1;
      }
      continue;
    }

    if (line.startsWith("\\ No newline at end of file")) {
      continue;
    }
    if (line.startsWith("+")) {
      if (current) {
        current.insertions += 1;
        scanAddedLineForSecrets(line.slice(1), current.secretHits);
      }
      if (hasHunkCounts) newRem -= 1;
    } else if (line.startsWith("-")) {
      if (current) current.deletions += 1;
      if (hasHunkCounts) oldRem -= 1;
    } else if (line.startsWith(" ") || line === "") {
      if (hasHunkCounts) {
        oldRem -= 1;
        newRem -= 1;
      }
    }

    if (hasHunkCounts && oldRem <= 0 && newRem <= 0) {
      inHunk = false;
    }
  }

  const files = [];
  const secretFindings = [];
  for (const entry of entries) {
    const cleanPath = entry.path || entry.oldPath;
    if (!cleanPath) continue;
    const fileObj = {
      path: cleanPath,
      status: entry.status,
      insertions: entry.insertions,
      deletions: entry.deletions,
    };
    if (entry.oldPath && entry.oldPath !== cleanPath) {
      fileObj.old_path = entry.oldPath;
    }
    files.push(fileObj);
    for (const label of entry.secretHits) {
      secretFindings.push({ file: cleanPath, pattern: label });
    }
  }
  return { files, secretFindings };
}

export function parseUnifiedDiff(diffText) {
  return parseDiffInternal(diffText).files;
}

export function componentBucket(filePath) {
  const normalized = String(filePath || "")
    .trim()
    .replace(/\\/g, "/")
    .replace(/^\.\//, "");
  const parts = normalized.split("/").filter(Boolean);
  if (parts.length <= 1) return "root";
  if (parts.length === 2) return parts[0];
  return `${parts[0]}/${parts[1]}`;
}

export function computeReviewEffort(files) {
  let totalInsertions = 0;
  let totalDeletions = 0;
  const dirs = new Set();

  for (const f of files) {
    totalInsertions += f.insertions || 0;
    totalDeletions += f.deletions || 0;
    dirs.add(componentBucket(f.path));
  }

  const totalChurn = totalInsertions + totalDeletions;
  let score = 1;
  if (totalChurn >= 800 || files.length >= 25) {
    score = 5;
  } else if (totalChurn >= 350 || files.length >= 12 || dirs.size >= 6) {
    score = 4;
  } else if (totalChurn >= 120 || files.length >= 5 || dirs.size >= 3) {
    score = 3;
  } else if (totalChurn >= 30 || files.length >= 2) {
    score = 2;
  }

  return {
    score,
    label: EFFORT_LABELS[score],
    estimated_minutes: EFFORT_MINUTES[score],
    visual: "🔵".repeat(score) + "⚪".repeat(5 - score),
    total_files: files.length,
    total_insertions: totalInsertions,
    total_deletions: totalDeletions,
    total_churn: totalChurn,
  };
}

function sanitizeMermaidLabel(text) {
  return String(text || "")
    .replace(/"/g, "'")
    .replace(/[\r\n]+/g, " ")
    .replace(/[<>]/g, "");
}

export function buildComponentFlowDiagram(files) {
  const buckets = new Map();
  for (const f of files) {
    const key = componentBucket(f.path);
    const stats = buckets.get(key) || { files: 0, insertions: 0, deletions: 0 };
    stats.files += 1;
    stats.insertions += f.insertions || 0;
    stats.deletions += f.deletions || 0;
    buckets.set(key, stats);
  }

  if (buckets.size === 0) {
    return 'flowchart LR\n  Empty["No changed files"] --> Review["PR Review"]';
  }

  const sorted = [...buckets.entries()]
    .sort((a, b) => {
      const churnDiff = b[1].insertions + b[1].deletions - (a[1].insertions + a[1].deletions);
      if (churnDiff !== 0) return churnDiff;
      return a[0].localeCompare(b[0]);
    })
    .slice(0, 8);

  const lines = ["flowchart LR", '  Review["PR Review"]'];
  sorted.forEach(([key, st], idx) => {
    const label = sanitizeMermaidLabel(
      `${key} (${st.files} file(s), +${st.insertions}/-${st.deletions})`
    );
    lines.push(`  C${idx}["${label}"]`);
    lines.push(`  C${idx} --> Review`);
  });
  return lines.join("\n");
}

function evaluateTitle(raw) {
  const title = String(raw || "").trim();
  if (!title) {
    return {
      name: "PR Title",
      status: "fail",
      mode: "warning",
      summary: "PR title is empty.",
    };
  }
  if (title.length < 8 || GENERIC_TITLES.has(title.toLowerCase())) {
    return {
      name: "PR Title",
      status: "warn",
      mode: "warning",
      summary: `PR title "${title}" is too brief or generic; summarize the user-facing change.`,
    };
  }
  if (title.length > 120) {
    return {
      name: "PR Title",
      status: "warn",
      mode: "warning",
      summary: `PR title is ${title.length} characters (recommended <= 120).`,
    };
  }
  return {
    name: "PR Title",
    status: "pass",
    mode: "warning",
    summary: "Title clearly summarizes the change.",
  };
}

function evaluateDescription(raw, totalChurn) {
  const cleaned = String(raw || "")
    .replace(/<!--[\s\S]*?-->/g, "")
    .trim();
  if (cleaned.length >= 20) {
    return {
      name: "PR Description",
      status: "pass",
      mode: "warning",
      summary: "PR description provides change context.",
    };
  }
  if (totalChurn <= 20) {
    return {
      name: "PR Description",
      status: "pass",
      mode: "warning",
      summary: "Small change; short description is acceptable.",
    };
  }
  return {
    name: "PR Description",
    status: "warn",
    mode: "warning",
    summary: "Add a brief description explaining motivation, behavioral impact, and verification.",
  };
}

function evaluateTestCoverage(files) {
  const testFiles = [];
  const sourceFiles = [];
  for (const f of files) {
    if (TEST_FILE_RE.test(f.path)) {
      testFiles.push(f.path);
    } else if (f.status !== "deleted" && SOURCE_FILE_RE.test(f.path)) {
      sourceFiles.push(f.path);
    }
  }
  if (sourceFiles.length === 0) {
    return {
      name: "Test Coverage",
      status: "pass",
      mode: "warning",
      summary: "No production source files added or modified; test updates not required.",
    };
  }
  if (testFiles.length > 0) {
    return {
      name: "Test Coverage",
      status: "pass",
      mode: "warning",
      summary: `Found ${testFiles.length} test file(s) updated alongside ${sourceFiles.length} source file(s).`,
    };
  }
  return {
    name: "Test Coverage",
    status: "warn",
    mode: "warning",
    summary: `${sourceFiles.length} source file(s) changed without accompanying test updates.`,
  };
}

function evaluateDiffSize(files, totalChurn, profile) {
  const maxChurn = profile === "chill" ? 800 : 400;
  const maxFiles = profile === "chill" ? 25 : 15;
  if (totalChurn > maxChurn || files.length > maxFiles) {
    return {
      name: "Diff Size",
      status: "warn",
      mode: "warning",
      summary: `Large diff (${files.length} file(s), ${totalChurn} changed lines); consider splitting into smaller PRs.`,
    };
  }
  return {
    name: "Diff Size",
    status: "pass",
    mode: "warning",
    summary: `Diff size is manageable (${files.length} file(s), ${totalChurn} changed lines).`,
  };
}

function evaluateSecretPatterns(secretFindings) {
  if (secretFindings.length === 0) {
    return {
      name: "Secret Pattern Scan",
      status: "pass",
      mode: "error",
      summary: "No common secret patterns detected in added lines.",
    };
  }
  const labels = [...new Set(secretFindings.map((s) => s.pattern))].sort();
  const affectedFiles = [...new Set(secretFindings.map((s) => s.file))].sort();
  return {
    name: "Secret Pattern Scan",
    status: "fail",
    mode: "error",
    summary: `Potential secret pattern detected (${labels.join(", ")}) in ${affectedFiles
      .map((p) => `\`${p}\``)
      .join(", ")}. Rotate and remove before merging.`,
  };
}

export function evaluatePreMergeChecks({ title = "", body = "", files = [], secretFindings = [], profile = "assertive" }) {
  const totalChurn = files.reduce((sum, f) => sum + (f.insertions || 0) + (f.deletions || 0), 0);
  return [
    evaluateTitle(title),
    evaluateDescription(body, totalChurn),
    evaluateTestCoverage(files),
    evaluateDiffSize(files, totalChurn, profile),
    evaluateSecretPatterns(secretFindings),
  ];
}

function defaultFileSummary(f) {
  switch (f.status) {
    case "added":
      return `Added file (${f.insertions} line(s)).`;
    case "deleted":
      return `Deleted file (${f.deletions} line(s) removed).`;
    case "renamed":
      return `Renamed file (+${f.insertions}/-${f.deletions}).`;
    default:
      return `Modified (${f.insertions} addition(s), ${f.deletions} deletion(s)).`;
  }
}

function renderChangesTable(files) {
  const sorted = [...files].sort((a, b) => a.path.localeCompare(b.path));
  const rows = [
    "| File | Status | Lines | Summary |",
    "|---|---|---|---|",
  ];
  for (const f of sorted) {
    const pathLabel =
      f.old_path && f.old_path !== f.path ? `\`${f.old_path}\` -> \`${f.path}\`` : `\`${f.path}\``;
    const summary = defaultFileSummary(f).replace(/\|/g, "\\|");
    rows.push(`| ${pathLabel} | ${f.status} | \`+${f.insertions}/-${f.deletions}\` | ${summary} |`);
  }
  return rows.join("\n");
}

function renderChecksTable(checks) {
  const rows = [
    "| Check | Status | Details |",
    "|---|---|---|",
  ];
  for (const item of checks) {
    let badge = "⏭️ Skipped";
    if (item.status === "pass") badge = "✅ Passed";
    else if (item.status === "warn") badge = "⚠️ Warning";
    else if (item.status === "fail") badge = "❌ Failed";
    const details = String(item.summary || "").replace(/\|/g, "\\|").replace(/\n/g, " ");
    rows.push(`| ${item.name} | ${badge} | ${details} |`);
  }
  return rows.join("\n");
}

function renderHighLevelSummary(files, title) {
  if (files.length === 0) {
    return "No reviewable file changes were detected in the submitted diff.";
  }
  let ins = 0;
  let del = 0;
  const buckets = new Set();
  for (const f of files) {
    ins += f.insertions;
    del += f.deletions;
    buckets.add(componentBucket(f.path));
  }
  const sortedBuckets = [...buckets].sort().map((b) => `\`${b}\``);
  const bucketSummary =
    sortedBuckets.length > 6
      ? `${sortedBuckets.slice(0, 6).join(", ")}, and ${sortedBuckets.length - 6} more`
      : sortedBuckets.join(", ");
  const cleanTitle = String(title || "").trim();
  const lead = cleanTitle ? `**${cleanTitle}** — ` : "";
  return `${lead}Updates **${files.length} file(s)** (+${ins} / -${del} lines) across ${bucketSummary}.`;
}

export function buildWalkthroughPreview({ diff, title = "", body = "", profile = "assertive" }) {
  const normalizedProfile = ALLOWED_PROFILES.has(profile) ? profile : "assertive";
  const { files, secretFindings } = parseDiffInternal(diff);
  const effort = computeReviewEffort(files);
  const mermaid = buildComponentFlowDiagram(files);
  const checks = evaluatePreMergeChecks({
    title,
    body,
    files,
    secretFindings,
    profile: normalizedProfile,
  });

  const sections = [
    SUMMARY_MARKER,
    [
      "## Walkthrough by Smort",
      "",
      `🎯 **Estimated review effort:** ${effort.visual} \`${effort.score}/5\` (${effort.label}) · ~${effort.estimated_minutes} min · Profile: \`${normalizedProfile}\``,
    ].join("\n"),
    `### Summary\n\n${renderHighLevelSummary(files, title)}`,
    `### Architecture & Change Flow\n\n\`\`\`mermaid\n${mermaid}\n\`\`\``,
  ];

  if (files.length > 0) {
    sections.push(`### Changes (${files.length} file(s))\n\n${renderChangesTable(files)}`);
  }

  sections.push(`### Pre-Merge Checks\n\n${renderChecksTable(checks)}`);

  sections.push(
    [
      "### ✨ Finishing Touches",
      "",
      "- [ ] Generate docstrings (`@smort generate docstrings`)",
      "- [ ] Generate unit tests (`@smort generate unit tests`)",
    ].join("\n")
  );

  sections.push(
    [
      "<details>",
      "<summary>💡 Smort Commands</summary>",
      "",
      "- `@smort review` — Trigger an incremental review",
      "- `@smort full review` — Re-review the entire pull request from scratch",
      "- `@smort summary` — Regenerate this walkthrough summary",
      "- `@smort describe` — Generate or refresh the PR title and description",
      "- `@smort generate sequence diagram` — Regenerate the Mermaid diagram",
      "- `@smort resolve` — Resolve all Smort review comments",
      "- `@smort pause` / `@smort resume` — Pause or resume automatic reviews on this PR",
      "- `@smort help` — Show all commands",
      "</details>",
    ].join("\n")
  );

  return {
    effort,
    files,
    checks,
    mermaid,
    markdown: sections.join("\n\n"),
  };
}

function json(status, payload) {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json; charset=utf-8" },
  });
}

export async function POST(request) {
  const contentType = (request.headers.get("content-type") || "").toLowerCase();
  const rawBody = await request.text();

  if (Buffer.byteLength(rawBody, "utf8") > MAX_DIFF_BYTES) {
    return json(413, { error: `input exceeds maximum size of ${MAX_DIFF_BYTES} bytes (256 KiB)` });
  }
  if (!rawBody.trim()) {
    return json(400, { error: "diff input is empty" });
  }

  let diff = rawBody;
  let title = "";
  let body = "";
  let profile = "assertive";

  if (contentType.includes("application/json")) {
    let parsed;
    try {
      parsed = JSON.parse(rawBody);
    } catch {
      return json(400, { error: "invalid JSON request body" });
    }
    if (typeof parsed?.diff !== "string" || !parsed.diff.trim()) {
      return json(400, { error: "JSON body must include a non-empty string 'diff' field" });
    }
    if (parsed.profile !== undefined && parsed.profile !== "") {
      if (typeof parsed.profile !== "string" || !ALLOWED_PROFILES.has(parsed.profile)) {
        return json(400, { error: "profile must be 'assertive' or 'chill'" });
      }
      profile = parsed.profile;
    }
    diff = parsed.diff;
    title = typeof parsed.title === "string" ? parsed.title : "";
    body = typeof parsed.body === "string" ? parsed.body : "";
  }

  if (Buffer.byteLength(diff, "utf8") > MAX_DIFF_BYTES) {
    return json(413, { error: `diff exceeds maximum size of ${MAX_DIFF_BYTES} bytes (256 KiB)` });
  }

  const preview = buildWalkthroughPreview({ diff, title, body, profile });
  return json(200, preview);
}
