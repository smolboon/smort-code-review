// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors
// Copyright 2026 smolboon / smort-code-review Contributors

import { describe, it, expect, vi, beforeEach } from 'vitest';

const state = vi.hoisted(() => ({
  loads: {} as Record<string, number>,
  failEn: false,
}));

vi.mock('./en', () => {
  state.loads.en = (state.loads.en ?? 0) + 1;
  if (state.failEn) throw new Error('en chunk unavailable');
  return { default: { quickstart: 'en-quickstart' } };
});

import { loadLanguageContent } from './index';

beforeEach(() => {
  state.failEn = false;
  state.loads.en = 0;
});

describe('loadLanguageContent', () => {
  it('does not cache a failed load, so a retry starts a fresh import, then caches success', async () => {
    state.failEn = true;
    const failed = loadLanguageContent('en');
    await expect(failed).rejects.toThrow();
    expect(state.loads.en).toBe(1);

    state.failEn = false;
    vi.resetModules();
    const first = loadLanguageContent('en');
    const second = loadLanguageContent('en');
    expect(second).toBe(first);
    await expect(first).resolves.toEqual({ quickstart: 'en-quickstart' });
    expect(state.loads.en).toBe(2);
  });
});
