// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

export function buildGitHubAppManifest(env = process.env) {
  const publicUrl = (env.SMORT_PUBLIC_URL || "https://smort-code-review.vercel.app").replace(/\/+$/, "");
  return {
    name: "Smort Code Review",
    url: publicUrl,
    hook_attributes: {
      url: `${publicUrl}/api/webhooks/github`,
      active: true,
    },
    redirect_url: `${publicUrl}/app`,
    public: true,
    default_permissions: {
      pull_requests: "write",
      checks: "write",
      contents: "read",
      issues: "write",
      metadata: "read",
    },
    default_events: [
      "pull_request",
      "issue_comment",
      "pull_request_review_comment",
    ],
  };
}

export function GET() {
  return new Response(JSON.stringify(buildGitHubAppManifest(), null, 2), {
    status: 200,
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": "public, max-age=300",
    },
  });
}
