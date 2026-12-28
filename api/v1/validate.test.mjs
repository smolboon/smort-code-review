// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { validateSmortYaml, POST as validatePOST } from "./validate.mjs";
import { buildGitHubAppManifest, GET as manifestGET } from "../app-manifest.mjs";

test("validateSmortYaml accepts repository root .smort.yaml", () => {
  const rootYaml = fs.readFileSync(path.resolve(".smort.yaml"), "utf8");
  const res = validateSmortYaml(rootYaml);
  assert.equal(res.valid, true, `unexpected errors: ${res.errors.join("; ")}`);
  assert.equal(res.summary.profile, "assertive");
  assert.ok(res.summary.enabled_tools.includes("gitleaks"));
});

test("validateSmortYaml rejects unknown keys, invalid enums, and tabs", () => {
  const bad = [
    "unknown_root: true",
    "reviews:",
    "  profile: aggressive",
    "  effort: turbo",
    "\tai_slop_detection: maybe",
    "  tools:",
    "    not_a_tool:",
    "      enabled: nope",
  ].join("\n");
  const res = validateSmortYaml(bad);
  assert.equal(res.valid, false);
  assert.ok(res.errors.some((e) => e.includes("unknown top-level key")));
  assert.ok(res.errors.some((e) => e.includes("reviews.profile")));
  assert.ok(res.errors.some((e) => e.includes("reviews.effort")));
  assert.ok(res.errors.some((e) => e.includes("tabs are not allowed")));
  assert.ok(res.errors.some((e) => e.includes("unknown analyzer tool")));
});

test("POST /api/v1/validate handles JSON and raw YAML payloads", async () => {
  const okRes = await validatePOST(
    new Request("https://smort-code-review.vercel.app/api/v1/validate", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ yaml: "language: en-US\nreviews:\n  profile: chill\n  effort: low\n" }),
    })
  );
  assert.equal(okRes.status, 200);
  const okBody = await okRes.json();
  assert.equal(okBody.valid, true);
  assert.equal(okBody.summary.profile, "chill");

  const rawRes = await validatePOST(
    new Request("https://smort-code-review.vercel.app/api/v1/validate", {
      method: "POST",
      headers: { "Content-Type": "text/yaml" },
      body: "reviews:\n  profile: bogus\n",
    })
  );
  assert.equal(rawRes.status, 200);
  const rawBody = await rawRes.json();
  assert.equal(rawBody.valid, false);

  const badJson = await validatePOST(
    new Request("https://smort-code-review.vercel.app/api/v1/validate", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{bad",
    })
  );
  assert.equal(badJson.status, 400);
});

test("GET /api/app-manifest returns pre-wired GitHub App manifest", async () => {
  const manifest = buildGitHubAppManifest({ SMORT_PUBLIC_URL: "https://smort-code-review.vercel.app/" });
  assert.equal(manifest.hook_attributes.url, "https://smort-code-review.vercel.app/api/webhooks/github");
  assert.equal(manifest.default_permissions.pull_requests, "write");
  assert.ok(manifest.default_events.includes("pull_request_review_comment"));

  const res = manifestGET();
  assert.equal(res.status, 200);
  const body = await res.json();
  assert.equal(body.name, "Smort Code Review");
});
