// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import test from "node:test";
import assert from "node:assert/strict";
import {
  parseUnifiedDiff,
  computeReviewEffort,
  buildComponentFlowDiagram,
  buildWalkthroughPreview,
  POST,
} from "./preview-walkthrough.mjs";

const SAMPLE_DIFF = [
  "diff --git a/internal/auth/token.go b/internal/auth/token.go",
  "index 1111111..2222222 100644",
  "--- a/internal/auth/token.go",
  "+++ b/internal/auth/token.go",
  "@@ -10,4 +10,7 @@ func Verify(expected, got string) bool {",
  "-  return expected == got",
  "+  if len(expected) != len(got) {",
  "+    return false",
  "+  }",
  "+  return subtle.ConstantTimeCompare([]byte(expected), []byte(got)) == 1",
  " }",
  "diff --git a/internal/auth/token_test.go b/internal/auth/token_test.go",
  "new file mode 100644",
  "index 0000000..3333333",
  "--- /dev/null",
  "+++ b/internal/auth/token_test.go",
  "@@ -0,0 +1,6 @@",
  "+package auth",
  "+",
  "+import \"testing\"",
  "+",
  "+func TestVerify(t *testing.T) {}",
  "+",
  "diff --git a/docs/old.md b/docs/old.md",
  "deleted file mode 100644",
  "--- a/docs/old.md",
  "+++ /dev/null",
  "@@ -1,2 +0,0 @@",
  "-legacy doc",
  "-line two",
  "diff --git a/api/v1/old_name.mjs b/api/v1/new_name.mjs",
  "similarity index 90%",
  "rename from api/v1/old_name.mjs",
  "rename to api/v1/new_name.mjs",
  "--- a/api/v1/old_name.mjs",
  "+++ b/api/v1/new_name.mjs",
  "@@ -1,2 +1,2 @@",
  "-export const version = 1;",
  "+export const version = 2;",
].join("\n");

test("parseUnifiedDiff parses added, modified, deleted, and renamed files without counting +++ / ---", () => {
  const files = parseUnifiedDiff(SAMPLE_DIFF);
  assert.equal(files.length, 4);

  assert.deepEqual(files[0], {
    path: "internal/auth/token.go",
    status: "modified",
    insertions: 4,
    deletions: 1,
  });
  assert.deepEqual(files[1], {
    path: "internal/auth/token_test.go",
    status: "added",
    insertions: 6,
    deletions: 0,
  });
  assert.deepEqual(files[2], {
    path: "docs/old.md",
    status: "deleted",
    insertions: 0,
    deletions: 2,
  });
  assert.deepEqual(files[3], {
    path: "api/v1/new_name.mjs",
    old_path: "api/v1/old_name.mjs",
    status: "renamed",
    insertions: 1,
    deletions: 1,
  });
});

test("computeReviewEffort scales 1 to 5 based on files, directories, and churn", () => {
  const trivial = computeReviewEffort([{ path: "README.md", status: "modified", insertions: 3, deletions: 1 }]);
  assert.equal(trivial.score, 1);
  assert.equal(trivial.label, "Trivial");

  const simple = computeReviewEffort([
    { path: "api/health.mjs", status: "modified", insertions: 20, deletions: 15 },
  ]);
  assert.equal(simple.score, 2);
  assert.equal(simple.label, "Simple");

  const moderate = computeReviewEffort([
    { path: "api/v1/a.mjs", status: "modified", insertions: 60, deletions: 65 },
  ]);
  assert.equal(moderate.score, 3);
  assert.equal(moderate.label, "Moderate");

  const complex = computeReviewEffort([
    { path: "internal/a/x.go", status: "modified", insertions: 360, deletions: 0 },
  ]);
  assert.equal(complex.score, 4);
  assert.equal(complex.label, "Complex");

  const highRisk = computeReviewEffort([
    { path: "internal/a/x.go", status: "modified", insertions: 850, deletions: 0 },
  ]);
  assert.equal(highRisk.score, 5);
  assert.equal(highRisk.label, "High Risk");
});

test("buildComponentFlowDiagram emits deterministic flowchart LR flowing into PR Review", () => {
  const files = parseUnifiedDiff(SAMPLE_DIFF);
  const diagram = buildComponentFlowDiagram(files);
  assert.ok(diagram.startsWith("flowchart LR\n"));
  assert.ok(diagram.includes('Review["PR Review"]'));
  assert.ok(diagram.includes("internal/auth (2 file(s), +10/-1)"));
  assert.ok(diagram.includes("--> Review"));
});

test("buildWalkthroughPreview runs pre-merge checks and renders full CodeRabbit-style markdown", () => {
  const res = buildWalkthroughPreview({
    diff: SAMPLE_DIFF,
    title: "feat(auth): constant-time token verification",
    body: "Switches bearer token verification to ConstantTimeCompare and adds unit test coverage.",
    profile: "assertive",
  });

  assert.equal(res.effort.score, 3);
  assert.equal(res.files.length, 4);
  const byName = Object.fromEntries(res.checks.map((c) => [c.name, c]));
  assert.equal(byName["PR Title"].status, "pass");
  assert.equal(byName["PR Description"].status, "pass");
  assert.equal(byName["Test Coverage"].status, "pass");
  assert.equal(byName["Diff Size"].status, "pass");
  assert.equal(byName["Secret Pattern Scan"].status, "pass");

  assert.ok(res.markdown.includes("<!-- smort-summary -->"));
  assert.ok(res.markdown.includes("## Walkthrough by Smort"));
  assert.ok(res.markdown.includes("```mermaid"));
  assert.ok(res.markdown.includes("### Changes (4 file(s))"));
  assert.ok(res.markdown.includes("### Pre-Merge Checks"));
  assert.ok(res.markdown.includes("### ✨ Finishing Touches"));
  assert.ok(res.markdown.includes("@smort describe"));
});

test("Test Coverage check warns when source files change without tests", () => {
  const diffNoTests = [
    "diff --git a/internal/auth/token.go b/internal/auth/token.go",
    "--- a/internal/auth/token.go",
    "+++ b/internal/auth/token.go",
    "@@ -1,2 +1,3 @@",
    " package auth",
    "+var strict = true",
  ].join("\n");

  const res = buildWalkthroughPreview({
    diff: diffNoTests,
    title: "fix",
    body: "",
    profile: "assertive",
  });
  const byName = Object.fromEntries(res.checks.map((c) => [c.name, c]));
  assert.equal(byName["PR Title"].status, "warn");
  assert.equal(byName["Test Coverage"].status, "warn");
});

test("Secret Pattern Scan flags added secret patterns without ever echoing secret values", () => {
  const awsFake = "AKIA" + "IOSFODNN7EXAMPLE";
  const ghpFake = "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz123456";
  const skFake = "sk-" + "proj-SecretTokenValue1234567890";
  const pemFake = "-----BEGIN RSA PRIVATE KEY-----";
  const secretDiff = [
    "diff --git a/config/secrets.env b/config/secrets.env",
    "new file mode 100644",
    "--- /dev/null",
    "+++ b/config/secrets.env",
    "@@ -0,0 +1,4 @@",
    `+AWS_KEY=${awsFake}`,
    `+GH_TOKEN=${ghpFake}`,
    `+OPENAI_KEY=${skFake}`,
    `+${pemFake}`,
  ].join("\n");

  const res = buildWalkthroughPreview({
    diff: secretDiff,
    title: "chore: add local configuration template",
    body: "Adds configuration entries for local development environment testing.",
  });

  const secretCheck = res.checks.find((c) => c.name === "Secret Pattern Scan");
  assert.equal(secretCheck.status, "fail");
  assert.equal(secretCheck.mode, "error");
  assert.ok(secretCheck.summary.includes("AWS Access Key"));
  assert.ok(secretCheck.summary.includes("GitHub Token"));
  assert.ok(secretCheck.summary.includes("API Secret Key (sk-)"));
  assert.ok(secretCheck.summary.includes("Private Key Block"));

  const serialized = JSON.stringify(res);
  assert.equal(serialized.includes(awsFake), false);
  assert.equal(serialized.includes(ghpFake), false);
  assert.equal(serialized.includes(skFake), false);
  assert.equal(serialized.includes(pemFake), false);
});

test("Secret Pattern Scan ignores removed (-) lines", () => {
  const removedOnlyDiff = [
    "diff --git a/config/old.env b/config/old.env",
    "--- a/config/old.env",
    "+++ b/config/old.env",
    "@@ -1,2 +1,1 @@",
    "-TOKEN=ghp_OldRevokedToken1234567890",
    " OK=true",
  ].join("\n");
  const res = buildWalkthroughPreview({
    diff: removedOnlyDiff,
    title: "chore: remove old hardcoded token",
    body: "Removes previously committed token from configuration file.",
  });
  const secretCheck = res.checks.find((c) => c.name === "Secret Pattern Scan");
  assert.equal(secretCheck.status, "pass");
});

test("POST /api/v1/preview-walkthrough handles JSON, text/plain, validation errors, and 256 KiB cap", async () => {
  const jsonRes = await POST(
    new Request("https://smort-code-review.vercel.app/api/v1/preview-walkthrough", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        diff: SAMPLE_DIFF,
        title: "feat(auth): constant-time token compare",
        body: "Uses subtle.ConstantTimeCompare and adds unit tests.",
        profile: "chill",
      }),
    })
  );
  assert.equal(jsonRes.status, 200);
  const jsonData = await jsonRes.json();
  assert.equal(jsonData.files.length, 4);
  assert.ok(jsonData.markdown.includes("Profile: `chill`"));

  const plainRes = await POST(
    new Request("https://smort-code-review.vercel.app/api/v1/preview-walkthrough", {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: SAMPLE_DIFF,
    })
  );
  assert.equal(plainRes.status, 200);
  const plainData = await plainRes.json();
  assert.equal(plainData.files.length, 4);

  const emptyRes = await POST(
    new Request("https://smort-code-review.vercel.app/api/v1/preview-walkthrough", {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: "   ",
    })
  );
  assert.equal(emptyRes.status, 400);

  const badJsonRes = await POST(
    new Request("https://smort-code-review.vercel.app/api/v1/preview-walkthrough", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{not-json",
    })
  );
  assert.equal(badJsonRes.status, 400);

  const badProfileRes = await POST(
    new Request("https://smort-code-review.vercel.app/api/v1/preview-walkthrough", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ diff: SAMPLE_DIFF, profile: "turbo" }),
    })
  );
  assert.equal(badProfileRes.status, 400);

  const oversizedRes = await POST(
    new Request("https://smort-code-review.vercel.app/api/v1/preview-walkthrough", {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: "a".repeat(256 * 1024 + 1),
    })
  );
  assert.equal(oversizedRes.status, 413);
});
