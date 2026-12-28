// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import { ReviewComment } from '@shared/types';

/** Build a self-contained handoff prompt for coding agents (Claude Code, Cursor, Codex, Copilot). */
export function buildAgentPrompt(c: ReviewComment): string {
  const lineRange = c.startLine > 0
    ? (c.endLine > c.startLine ? `lines ${c.startLine}-${c.endLine}` : `line ${c.startLine}`)
    : 'the relevant section';

  const parts: string[] = [
    `In ${c.path} around ${lineRange}:`,
    '',
    c.content.trim(),
  ];

  if (c.existingCode && c.existingCode.trim()) {
    parts.push('', 'Current code:', '```', c.existingCode.trimEnd(), '```');
  }

  if (c.suggestionCode && c.suggestionCode.trim()) {
    parts.push('', 'Suggested fix:', '```', c.suggestionCode.trimEnd(), '```');
  }

  parts.push(
    '',
    'Please verify this finding against the surrounding code, apply a clean fix, and run the relevant unit tests.',
  );

  return parts.join('\n');
}
