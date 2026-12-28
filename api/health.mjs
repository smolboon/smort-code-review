// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

export function GET() {
  const payload = {
    status: "ok",
    service: "smort-code-review",
    public_url: process.env.SMORT_PUBLIC_URL || "https://smort-code-review.vercel.app",
    webhook_configured: Boolean(process.env.SMORT_WEBHOOK_SECRET),
    worker_driver: process.env.SMORT_WORKER_DRIVER || "github-actions",
  };
  return new Response(JSON.stringify(payload), {
    status: 200,
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": "no-store",
    },
  });
}
