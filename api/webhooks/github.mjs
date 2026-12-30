// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import crypto from "node:crypto";

const SUMMARY_MARKER = "<!-- smort-summary -->";
const MENTION_HANDLES = ["@smort-review", "@smort"];

const HELP_CHEATSHEET = [
  "### Smort Code Review Commands",
  "",
  "- `@smort review` — Run an incremental review on new commits",
  "- `@smort full review` — Run a full review across the PR",
  "- `@smort summary` — Regenerate the PR walkthrough summary",
  "- `@smort describe` — Generate or refresh the PR title and description",
  "- `@smort generate sequence diagram` — Refresh the Mermaid architecture diagram",
  "- `@smort generate docstrings` — Suggest docstrings for changed code",
  "- `@smort generate unit tests` — Suggest targeted unit tests",
  "- `@smort remember <rule>` — Save a persistent repository convention",
  "- `@smort resolve` — Resolve all open Smort review threads",
  "- `@smort <question>` — Ask about this diff or inline thread",
].join("\n");

const COMMAND_RULES = [
  ["full review", "full_review"],
  ["generate sequence diagram", "generate_sequence_diagram"],
  ["generate diagram", "generate_sequence_diagram"],
  ["generate docstrings", "generate_docstrings"],
  ["generate unit tests", "generate_unit_tests"],
  ["generate tests", "generate_unit_tests"],
  ["generate description", "describe"],
  ["configuration", "configuration"],
  ["config", "configuration"],
  ["summary", "summary"],
  ["describe", "describe"],
  ["review", "review"],
  ["pause", "pause"],
  ["resume", "resume"],
  ["resolve", "resolve"],
  ["remember", "remember"],
  ["help", "help"],
];

export function signPayload(secret, rawBody) {
  const hmac = crypto.createHmac("sha256", secret);
  hmac.update(rawBody);
  return `sha256=${hmac.digest("hex")}`;
}

export function verifySignature(secret, rawBody, signatureHeader) {
  if (!secret || typeof signatureHeader !== "string") return false;
  const trimmed = signatureHeader.trim();
  if (!trimmed.startsWith("sha256=")) return false;
  const providedHex = trimmed.slice("sha256=".length);
  if (providedHex.length !== 64 || !/^[0-9a-fA-F]{64}$/.test(providedHex)) return false;

  const expected = crypto.createHmac("sha256", secret).update(rawBody).digest();
  const provided = Buffer.from(providedHex, "hex");
  return expected.length === provided.length && crypto.timingSafeEqual(expected, provided);
}

function isBotUser(user) {
  if (!user) return false;
  const type = String(user.type || "").toLowerCase();
  const login = String(user.login || "").toLowerCase();
  return type === "bot" || login.endsWith("[bot]");
}

function isMentionBoundary(ch, before) {
  if (!ch) return true;
  if (ch === " " || ch === "\t" || ch === "(" || ch === "[") return true;
  if (!before && [":", ",", ".", "?", "!", ")", "]"].includes(ch)) return true;
  return false;
}

export function parseBotCommand(body) {
  if (typeof body !== "string" || !body.trim()) return null;
  let inFence = false;
  let fenceChar = "";

  for (const rawLine of body.replace(/\r\n/g, "\n").split("\n")) {
    const trimmed = rawLine.trim();
    if (!trimmed) continue;
    if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
      const ch = trimmed[0];
      if (!inFence) {
        inFence = true;
        fenceChar = ch;
      } else if (ch === fenceChar) {
        inFence = false;
        fenceChar = "";
      }
      continue;
    }
    if (inFence || trimmed.startsWith(">")) continue;

    const lower = trimmed.toLowerCase();
    let bestIdx = -1;
    let bestHandle = "";
    for (const handle of MENTION_HANDLES) {
      let from = 0;
      while (from < lower.length) {
        const idx = lower.indexOf(handle, from);
        if (idx < 0) break;
        const beforeOK = idx === 0 || isMentionBoundary(lower[idx - 1], true);
        const afterPos = idx + handle.length;
        const afterOK = afterPos === lower.length || isMentionBoundary(lower[afterPos], false);
        if (beforeOK && afterOK) {
          if (bestIdx < 0 || idx < bestIdx || (idx === bestIdx && handle.length > bestHandle.length)) {
            bestIdx = idx;
            bestHandle = handle;
          }
          break;
        }
        from = idx + handle.length;
      }
    }
    if (bestIdx < 0) continue;

    const rest = trimmed
      .slice(bestIdx + bestHandle.length)
      .trim()
      .replace(/^[:,]+\s*/, "")
      .trim();
    if (!rest) return { kind: "help", arguments: "" };

    const restLower = rest.toLowerCase();
    for (const [prefix, kind] of COMMAND_RULES) {
      if (restLower === prefix) return { kind, arguments: "" };
      if (restLower.startsWith(`${prefix} `) || restLower.startsWith(`${prefix}\t`)) {
        return { kind, arguments: rest.slice(prefix.length).trim() };
      }
    }
    return { kind: "chat", arguments: rest };
  }
  return null;
}

export function detectFinishingTouchTriggers(beforeBody, afterBody) {
  const before = String(beforeBody || "").toLowerCase();
  const after = String(afterBody || "").toLowerCase();
  const triggers = [];
  if (!before.includes("[x] generate docstrings") && after.includes("[x] generate docstrings")) {
    triggers.push("generate_docstrings");
  }
  if (!before.includes("[x] generate unit tests") && after.includes("[x] generate unit tests")) {
    triggers.push("generate_unit_tests");
  }
  return triggers;
}

export function routeWebhookEvent(eventType, deliveryId, payload) {
  if (eventType === "ping") {
    return { status: 200, body: { status: "pong" }, jobs: [] };
  }

  const owner = payload?.repository?.owner?.login || "";
  const repo = payload?.repository?.name || "";
  const installationId = payload?.installation?.id || 0;

  if (eventType === "pull_request") {
    const action = payload?.action || "";
    const pr = payload?.pull_request;
    if (!pr) return { status: 400, body: { error: "missing pull_request" }, jobs: [] };
    if (!["opened", "synchronize", "reopened", "ready_for_review"].includes(action)) {
      return { status: 200, body: { status: "ignored_action", action }, jobs: [] };
    }
    if (pr.draft) {
      return { status: 200, body: { status: "skipped", reason: "draft" }, jobs: [] };
    }
    return {
      status: 202,
      body: { status: "dispatched" },
      jobs: [
        {
          id: crypto.randomUUID(),
          kind: "review",
          delivery_id: deliveryId,
          installation_id: installationId,
          owner,
          repo,
          pr_number: pr.number,
          base_ref: pr.base?.ref || "",
          base_sha: pr.base?.sha || "",
          head_ref: pr.head?.ref || "",
          head_sha: pr.head?.sha || "",
          pr_title: pr.title || "",
          pr_body: pr.body || "",
        },
      ],
    };
  }

  if (eventType === "issue_comment") {
    if (!payload?.issue?.pull_request) {
      return { status: 200, body: { status: "ignored_non_pr" }, jobs: [] };
    }
    const comment = payload.comment || {};
    if (
      payload.action === "edited" &&
      String(comment.body || "").includes(SUMMARY_MARKER) &&
      payload.changes?.body?.from
    ) {
      const triggers = detectFinishingTouchTriggers(payload.changes.body.from, comment.body);
      if (triggers.length === 0) {
        return { status: 200, body: { status: "no_checkbox_trigger" }, jobs: [] };
      }
      return {
        status: 202,
        body: { status: "dispatched" },
        jobs: triggers.map((kind) => ({
          id: crypto.randomUUID(),
          kind,
          delivery_id: deliveryId,
          installation_id: installationId,
          owner,
          repo,
          pr_number: payload.issue.number,
          pr_title: payload.issue.title || "",
          pr_body: payload.issue.body || "",
          comment_id: comment.id || 0,
          comment_author: payload.sender?.login || "",
        })),
      };
    }

    if (payload.action !== "created" || isBotUser(comment.user)) {
      return { status: 200, body: { status: "ignored" }, jobs: [] };
    }
    const parsed = parseBotCommand(comment.body);
    if (!parsed) return { status: 200, body: { status: "no_mention" }, jobs: [] };
    return {
      status: 202,
      body: { status: "dispatched" },
      jobs: [
        {
          id: crypto.randomUUID(),
          kind: parsed.kind,
          delivery_id: deliveryId,
          installation_id: installationId,
          owner,
          repo,
          pr_number: payload.issue.number,
          pr_title: payload.issue.title || "",
          pr_body: payload.issue.body || "",
          comment_id: comment.id || 0,
          comment_author: comment.user?.login || "",
          prompt: parsed.arguments,
        },
      ],
    };
  }

  if (eventType === "pull_request_review_comment") {
    const comment = payload?.comment || {};
    if (payload?.action !== "created" || isBotUser(comment.user)) {
      return { status: 200, body: { status: "ignored" }, jobs: [] };
    }
    const parsed = parseBotCommand(comment.body);
    if (!parsed) return { status: 200, body: { status: "no_mention" }, jobs: [] };
    const pr = payload.pull_request || {};
    return {
      status: 202,
      body: { status: "dispatched" },
      jobs: [
        {
          id: crypto.randomUUID(),
          kind: parsed.kind,
          delivery_id: deliveryId,
          installation_id: installationId,
          owner,
          repo,
          pr_number: pr.number || 0,
          base_ref: pr.base?.ref || "",
          base_sha: pr.base?.sha || "",
          head_sha: pr.head?.sha || "",
          pr_title: pr.title || "",
          pr_body: pr.body || "",
          comment_id: comment.id || 0,
          comment_author: comment.user?.login || "",
          comment_path: comment.path || "",
          diff_hunk: comment.diff_hunk || "",
          prompt: parsed.arguments,
        },
      ],
    };
  }

  return { status: 200, body: { status: "ignored", event: eventType }, jobs: [] };
}

export async function dispatchJob(job, env = process.env, fetchImpl = globalThis.fetch) {
  const driver = String(env.SMORT_WORKER_DRIVER || "github-actions").toLowerCase();

  if (driver === "fly") {
    const app = env.FLY_WORKER_APP;
    const token = env.FLY_API_TOKEN;
    if (!app || !token) throw new Error("FLY_WORKER_APP and FLY_API_TOKEN are required");
    const base = (env.FLY_API_BASE_URL || "https://api.machines.dev").replace(/\/+$/, "");
    const res = await fetchImpl(`${base}/v1/apps/${app}/machines`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${token}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        name: `smort-${job.id}`,
        region: env.FLY_REGION || undefined,
        config: {
          image: env.SMORT_WORKER_IMAGE || "ghcr.io/smolboon/smort-code-review:worker",
          auto_destroy: true,
          restart: { policy: "no" },
          env: { SMORT_JOB_JSON: JSON.stringify(job) },
        },
      }),
    });
    if (!res.ok) throw new Error(`fly dispatch HTTP ${res.status}`);
    const data = await res.json().catch(() => ({}));
    return { driver: "fly", receipt_id: data.id || job.id };
  }

  if (driver === "cloudrun") {
    const runUrl = env.CLOUDRUN_JOB_RUN_URL;
    if (!runUrl) throw new Error("CLOUDRUN_JOB_RUN_URL is required");
    const res = await fetchImpl(runUrl, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${env.CLOUDRUN_AUTH_TOKEN || ""}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        overrides: {
          containerOverrides: [
            { env: [{ name: "SMORT_JOB_JSON", value: JSON.stringify(job) }] },
          ],
        },
      }),
    });
    if (!res.ok) throw new Error(`cloudrun dispatch HTTP ${res.status}`);
    const data = await res.json().catch(() => ({}));
    return { driver: "cloudrun", receipt_id: data.name || job.id };
  }

  if (driver === "server-forward") {
    const serverUrl = (env.SMORT_SERVER_URL || "").replace(/\/+$/, "");
    if (!serverUrl) throw new Error("SMORT_SERVER_URL is required for server-forward driver");
    const headers = { "Content-Type": "application/json" };
    if (env.SMORT_SERVER_TOKEN) {
      headers.Authorization = `Bearer ${env.SMORT_SERVER_TOKEN}`;
    }
    const res = await fetchImpl(`${serverUrl}/api/jobs`, {
      method: "POST",
      headers,
      body: JSON.stringify(job),
    });
    if (!res.ok) throw new Error(`server-forward dispatch HTTP ${res.status}`);
    const data = await res.json().catch(() => ({}));
    return { driver: "server-forward", receipt_id: data.id || job.id, queued: true };
  }

  if (driver === "github-actions") {
    const token = env.SMORT_GITHUB_DISPATCH_TOKEN || env.GITHUB_TOKEN;
    if (job.kind === "help" && token) {
      const base = (env.SMORT_GITHUB_API_URL || "https://api.github.com").replace(/\/+$/, "");
      const res = await fetchImpl(`${base}/repos/${job.owner}/${job.repo}/issues/${job.pr_number}/comments`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${token}`,
          Accept: "application/vnd.github+json",
          "X-GitHub-Api-Version": "2022-11-28",
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ body: HELP_CHEATSHEET }),
      });
      if (!res.ok) throw new Error(`github help reply HTTP ${res.status}`);
      return { driver: "vercel-inline", receipt_id: job.id, queued: false };
    }
    if (!token) {
      return { driver: "github-actions", receipt_id: job.id, queued: false, note: "dispatch token not configured" };
    }
    const base = (env.SMORT_GITHUB_API_URL || "https://api.github.com").replace(/\/+$/, "");
    const res = await fetchImpl(`${base}/repos/${job.owner}/${job.repo}/dispatches`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${token}`,
        Accept: "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28",
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        event_type: env.SMORT_GITHUB_DISPATCH_EVENT || "smort_review_job",
        client_payload: job,
      }),
    });
    if (!res.ok) throw new Error(`github-actions dispatch HTTP ${res.status}`);
    return { driver: "github-actions", receipt_id: job.id, queued: true };
  }

  throw new Error(`unsupported SMORT_WORKER_DRIVER: ${driver}`);
}

function jsonResponse(status, body) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json; charset=utf-8" },
  });
}

export async function POST(request) {
  const secret = process.env.SMORT_WEBHOOK_SECRET || "";
  if (!secret) {
    return jsonResponse(503, { error: "webhook secret not configured" });
  }

  const rawBody = Buffer.from(await request.arrayBuffer());
  const sig = request.headers.get("x-hub-signature-256") || "";
  if (!verifySignature(secret, rawBody, sig)) {
    return jsonResponse(401, { error: "invalid webhook signature" });
  }

  let payload;
  try {
    payload = JSON.parse(rawBody.toString("utf8"));
  } catch {
    return jsonResponse(400, { error: "invalid JSON payload" });
  }

  const eventType = request.headers.get("x-github-event") || "";
  const deliveryId = request.headers.get("x-github-delivery") || "";
  const routed = routeWebhookEvent(eventType, deliveryId, payload);

  if (routed.jobs.length === 0) {
    return jsonResponse(routed.status, routed.body);
  }

  try {
    const receipts = [];
    for (const job of routed.jobs) {
      receipts.push(await dispatchJob(job));
    }
    return jsonResponse(202, {
      status: "dispatched",
      jobs: routed.jobs.map((j) => ({ id: j.id, kind: j.kind })),
      receipts,
    });
  } catch (err) {
    return jsonResponse(502, { error: err instanceof Error ? err.message : String(err) });
  }
}
