// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import { buildAgentPrompt } from '../agentPrompt';

describe('buildAgentPrompt', () => {
  it('formats a full prompt with line range, existing code, and suggestion', () => {
    const out = buildAgentPrompt({
      path: 'internal/worker/runner.go',
      startLine: 42,
      endLine: 48,
      content: 'Check for nil GitHub client before invoking API.',
      existingCode: 'client.Publish(ctx)',
      suggestionCode: 'if client == nil { return errors.New("nil client") }\nclient.Publish(ctx)',
    });
    expect(out).toContain('In internal/worker/runner.go around lines 42-48:');
    expect(out).toContain('Check for nil GitHub client before invoking API.');
    expect(out).toContain('Current code:');
    expect(out).toContain('Suggested fix:');
    expect(out).toContain('run the relevant unit tests');
  });

  it('formats a concise prompt when only single line and content exist', () => {
    const out = buildAgentPrompt({
      path: 'app.ts',
      startLine: 10,
      endLine: 10,
      content: 'Avoid mutating input array in place.',
    });
    expect(out).toContain('In app.ts around line 10:');
    expect(out).not.toContain('Current code:');
    expect(out).not.toContain('Suggested fix:');
  });
});
