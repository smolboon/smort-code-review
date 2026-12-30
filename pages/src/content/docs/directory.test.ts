// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors
// Copyright 2026 smolboon / smort-code-review Contributors

import { describe, it, expect } from 'vitest';
import {
  getDocContent,
  getDocTitle,
  hasTranslation,
  isPartialLocale,
  loadLanguageContent,
  searchDocs,
} from './index';
import { splitQuickStart } from './quickstart';
import { adjacentDocs } from './navigation';
import type { LoadedDocContent } from './index';
import type { DocSlug, LocalizedDocs } from './types';

const LANGUAGES = ['en'] as const;

const EXPECTED_SLUG_ORDER: readonly DocSlug[] = [
  'quickstart',
  'installation',
  'configuration',
  'chatgpt-preview',
  'review',
  'scan',
  'review-rules',
  'reviewing-requirements',
  'viewer',
  'coding-agents',
  'agent-skill',
  'claude-code',
  'copilot-cli',
  'delegate',
  'cicd',
  'self-hosting',
  'mcp',
  'acp',
  'cli-reference',
  'advanced-configuration',
  'telemetry',
  'faq',
  'contributing',
  'architecture',
  'tools',
];

describe('docs directory', () => {
  it('serves quick start and agent setup for en', async () => {
    const docs = await loadLanguageContent('en');
    for (const slug of ['quickstart', 'agent-skill'] as const) {
      expect(getDocContent(slug, { language: 'en', docs }).trim()).not.toBe('');
    }
  });

  it('searches both quick start panels in en', async () => {
    const docs = await loadLanguageContent('en');
    const loaded = { language: 'en' as const, docs };
    const panels = splitQuickStart(getDocContent('quickstart', loaded));
    expect(panels?.agent).toContain('smort-code-review-delegate');
    expect(panels?.cli).toContain('smort review --preview');
    expect(searchDocs('npx skills add', loaded)[0]).toMatchObject({ slug: 'quickstart' });
    expect(searchDocs('smort review --preview', loaded)[0]).toMatchObject({ slug: 'quickstart', mode: 'cli' });
  });

  it('follows the guide without paging into setup, integrations or contributor material', () => {
    expect(adjacentDocs('quickstart').nextDoc.slug).toBe('review');
    expect(adjacentDocs('review').prevDoc.slug).toBe('quickstart');
    expect(adjacentDocs('review').nextDoc.slug).toBe('scan');
    expect(adjacentDocs('viewer').nextDoc).toBeUndefined();
    expect(adjacentDocs('faq').nextDoc).toBeUndefined();
    expect(adjacentDocs('contributing').prevDoc).toBeUndefined();
    expect(adjacentDocs('contributing').nextDoc.slug).toBe('architecture');
  });

  it('availability matches the real language bundles', async () => {
    for (const lang of LANGUAGES) {
      const docs = await loadLanguageContent(lang);
      const bundledSlugs = Object.keys(docs) as DocSlug[];
      for (const slug of bundledSlugs) {
        expect(EXPECTED_SLUG_ORDER).toContain(slug);
      }
      for (const slug of EXPECTED_SLUG_ORDER) {
        expect(hasTranslation(slug, lang)).toBe(slug in docs);
      }
    }
  });

  it('reports the current locales as complete', () => {
    for (const lang of LANGUAGES) {
      expect(isPartialLocale(lang)).toBe(false);
    }
  });

  it('search results follow the canonical slug order', () => {
    const docs = Object.fromEntries(
      EXPECTED_SLUG_ORDER.map(slug => [slug, `body of ${slug} mentions shared-token`]),
    ) as LocalizedDocs;
    const results = searchDocs('shared-token', { language: 'en', docs });
    expect(results.map(r => r.slug)).toEqual([...EXPECTED_SLUG_ORDER]);
  });

  it('loads and searches the English coding agent overview', async () => {
    const docs = await loadLanguageContent('en');
    const loaded = { language: 'en' as const, docs };

    expect(hasTranslation('coding-agents', 'en')).toBe(true);
    expect(searchDocs('Coding Agent Integrations', loaded)).toContainEqual({
      slug: 'coding-agents',
      title: 'Coding Agents',
      snippet: expect.stringContaining('coding agent integrations'),
    });
  });

  it('search skips empty entries and matches English fallbacks', () => {
    const docs: LocalizedDocs = { quickstart: 'alpha-token only in the locale' };
    const english: LocalizedDocs = { faq: 'beta-token only in english' };
    const loaded: LoadedDocContent = { language: 'en', docs, english };

    expect(searchDocs('alpha-token', loaded).map(r => r.slug)).toEqual(['quickstart']);
    expect(searchDocs('beta-token', loaded).map(r => r.slug)).toEqual(['faq']);
    expect(searchDocs('not-in-any-bundle', loaded)).toEqual([]);
    expect(searchDocs('   ', loaded)).toEqual([]);
  });

  it('content and title come from the loaded language with frontmatter stripped', async () => {
    const docs = await loadLanguageContent('en');
    const loaded: LoadedDocContent = { language: 'en', docs };

    const content = getDocContent('quickstart', loaded);
    expect(content.startsWith('---')).toBe(false);
    expect(content).toContain('code review');
    expect(getDocTitle('quickstart', loaded)).toBe('Quick Start');
  });

  it('title falls back to the slug when the body has no frontmatter', () => {
    const loaded: LoadedDocContent = { language: 'en', docs: { faq: 'plain body without frontmatter' } };
    expect(getDocTitle('faq', loaded)).toBe('faq');
    expect(getDocContent('faq', loaded)).toBe('plain body without frontmatter');
  });

  it('search over real English content returns contextual snippets', async () => {
    const docs = await loadLanguageContent('en');
    const results = searchDocs('Prerequisites', { language: 'en', docs });

    expect(results.length).toBeGreaterThan(0);
    for (const result of results) {
      expect(result.snippet.length).toBeGreaterThan(0);
      expect(EXPECTED_SLUG_ORDER).toContain(result.slug);
    }
    expect(results.map(r => r.slug)).toEqual(
      [...EXPECTED_SLUG_ORDER].filter(slug => results.some(r => r.slug === slug)),
    );
  });
});
