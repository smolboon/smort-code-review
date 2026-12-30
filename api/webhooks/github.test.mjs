// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import test from "node:test";
import assert from "node:assert/strict";
import { GET as healthGET } from "../health.mjs";
import {
  signPayload,
  verifySignature,
  parseBotCommand,
  detectFinishingTouchTriggers,
  routeWebhookEvent,
  dispatchJob,
  POST,
} from "./github.mjs";

test("health endpoint returns service metadata", async () => {
  const res = healthGET();
  assert.equal(res.status, 200);
  const body = await res.json();
  assert.equal(body.status, "ok");
  assert.equal(body.service, "smort-code-review");
});

test("HMAC signature verification accepts valid and rejects invalid", () => {
  const body = Buffer.from('{"zen":"smort"}');
  const sig = signPayload("my-secret", body);
  assert.equal(verifySignature("my-secret", body, sig), true);
  assert.equal(verifySignature("wrong", body, sig), false);
  assert.equal(verifySignature("my-secret", body, "sha256=short"), false);
  assert.equal(verifySignature("", body, sig), false);
});

test("parseBotCommand handles commands, chat, code fences, and blockquotes", () => {
  assert.deepEqual(parseBotCommand("@smort full review"), { kind: "full_review", arguments: "" });
  assert.deepEqual(parseBotCommand("@smort describe"), { kind: "describe", arguments: "" });
  assert.deepEqual(parseBotCommand("@smort generate description focus on breaking changes"), {
    kind: "describe",
    arguments: "focus on breaking changes",
  });
  assert.deepEqual(parseBotCommand("@smort-review: remember Prefer table tests"), {
    kind: "remember",
    arguments: "Prefer table tests",
  });
  assert.deepEqual(parseBotCommand("@smort why is this racy?"), {
    kind: "chat",
    arguments: "why is this racy?",
  });
  assert.equal(parseBotCommand("```\n@smort review\n```"), null);
  assert.equal(parseBotCommand("> @smort pause"), null);
  assert.equal(parseBotCommand("email dev@smort.dev"), null);
});

test("detectFinishingTouchTriggers only fires on newly checked boxes", () => {
  const before = "- [ ] Generate docstrings\n- [ ] Generate unit tests";
  const after = "- [x] Generate docstrings\n- [x] Generate unit tests";
  assert.deepEqual(detectFinishingTouchTriggers(before, after), [
    "generate_docstrings",
    "generate_unit_tests",
  ]);
  assert.deepEqual(detectFinishingTouchTriggers(after, after), []);
});

test("routeWebhookEvent routes PR, comments, checkboxes, and ignores bots", () => {
  const ping = routeWebhookEvent("ping", "d1", { zen: "ok" });
  assert.equal(ping.status, 200);

  const prOpened = routeWebhookEvent("pull_request", "d2", {
    action: "opened",
    installation: { id: 10 },
    repository: { name: "smort-code-review", owner: { login: "smolboon" } },
    pull_request: {
      number: 5,
      title: "feat: webhook",
      draft: false,
      head: { sha: "abc", ref: "feat" },
      base: { sha: "def", ref: "main" },
    },
  });
  assert.equal(prOpened.status, 202);
  assert.equal(prOpened.jobs.length, 1);
  assert.equal(prOpened.jobs[0].kind, "review");

  const botComment = routeWebhookEvent("issue_comment", "d3", {
    action: "created",
    issue: { number: 5, pull_request: { url: "u" } },
    comment: { id: 1, body: "@smort review", user: { login: "smort[bot]", type: "Bot" } },
  });
  assert.equal(botComment.jobs.length, 0);

  const checkboxEdit = routeWebhookEvent("issue_comment", "d4", {
    action: "edited",
    repository: { name: "smort-code-review", owner: { login: "smolboon" } },
    issue: { number: 5, title: "feat", pull_request: { url: "u" } },
    comment: { id: 2, body: "<!-- smort-summary -->\n- [x] Generate unit tests" },
    changes: { body: { from: "<!-- smort-summary -->\n- [ ] Generate unit tests" } },
    sender: { login: "alice" },
  });
  assert.equal(checkboxEdit.jobs.length, 1);
  assert.equal(checkboxEdit.jobs[0].kind, "generate_unit_tests");

  const describeComment = routeWebhookEvent("issue_comment", "d5", {
    action: "created",
    repository: { name: "smort-code-review", owner: { login: "smolboon" } },
    issue: { number: 5, title: "feat", pull_request: { url: "u" } },
    comment: { id: 3, body: "@smort describe", user: { login: "alice", type: "User" } },
  });
  assert.equal(describeComment.status, 202);
  assert.equal(describeComment.jobs.length, 1);
  assert.equal(describeComment.jobs[0].kind, "describe");
});

test("dispatchJob supports fly, cloudrun, and github-actions drivers", async () => {
  const seen = [];
  const mockFetch = async (url, init) => {
    seen.push({ url, method: init.method, body: JSON.parse(init.body) });
    return new Response(JSON.stringify({ id: "rec-1", name: "exec-1" }), { status: 200 });
  };
  const job = { id: "j1", kind: "review", owner: "smolboon", repo: "smort-code-review", pr_number: 5 };

  const flyRec = await dispatchJob(
    job,
    { SMORT_WORKER_DRIVER: "fly", FLY_WORKER_APP: "smort-w", FLY_API_TOKEN: "tok" },
    mockFetch
  );
  assert.equal(flyRec.driver, "fly");
  assert.equal(flyRec.receipt_id, "rec-1");

  const crRec = await dispatchJob(
    job,
    { SMORT_WORKER_DRIVER: "cloudrun", CLOUDRUN_JOB_RUN_URL: "https://run.example/jobs/w:run" },
    mockFetch
  );
  assert.equal(crRec.driver, "cloudrun");
  assert.equal(crRec.receipt_id, "exec-1");

  const ghaRec = await dispatchJob(
    job,
    { SMORT_WORKER_DRIVER: "github-actions", GITHUB_TOKEN: "ghp" },
    mockFetch
  );
  assert.equal(ghaRec.driver, "github-actions");
  assert.equal(ghaRec.queued, true);

  const fwdRec = await dispatchJob(
    job,
    { SMORT_WORKER_DRIVER: "server-forward", SMORT_SERVER_URL: "https://smort.internal", SMORT_SERVER_TOKEN: "tok" },
    mockFetch
  );
  assert.equal(fwdRec.driver, "server-forward");
  assert.equal(fwdRec.queued, true);

  const helpRec = await dispatchJob(
    { ...job, kind: "help" },
    { SMORT_WORKER_DRIVER: "github-actions", GITHUB_TOKEN: "ghp" },
    mockFetch
  );
  assert.equal(helpRec.driver, "vercel-inline");
  assert.equal(seen.length, 5);
  assert.ok(seen[4].body.body.includes("@smort describe"));
});

test("POST handler fails closed when unconfigured and rejects invalid signature", async () => {
  const prevSecret = process.env.SMORT_WEBHOOK_SECRET;
  delete process.env.SMORT_WEBHOOK_SECRET;
  try {
    const unconf = await POST(new Request("https://smort-code-review.vercel.app/api/webhooks/github", { method: "POST", body: "{}" }));
    assert.equal(unconf.status, 503);

    process.env.SMORT_WEBHOOK_SECRET = "s3cr3t";
    const badSig = await POST(
      new Request("https://smort-code-review.vercel.app/api/webhooks/github", {
        method: "POST",
        headers: { "x-hub-signature-256": "sha256=deadbeef" },
        body: "{}",
      })
    );
    assert.equal(badSig.status, 401);

    const payload = JSON.stringify({ zen: "ok" });
    const ping = await POST(
      new Request("https://smort-code-review.vercel.app/api/webhooks/github", {
        method: "POST",
        headers: {
          "x-github-event": "ping",
          "x-github-delivery": "deliv-1",
          "x-hub-signature-256": signPayload("s3cr3t", Buffer.from(payload)),
        },
        body: payload,
      })
    );
    assert.equal(ping.status, 200);
    assert.deepEqual(await ping.json(), { status: "pong" });
  } finally {
    if (prevSecret === undefined) delete process.env.SMORT_WEBHOOK_SECRET;
    else process.env.SMORT_WEBHOOK_SECRET = prevSecret;
  }
});
