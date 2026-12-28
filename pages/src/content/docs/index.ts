// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors
// Copyright 2026 smolboon / smort-code-review Contributors

import { docOrder } from './navigation';
import { splitQuickStart } from './quickstart';
import type { Language } from '../../i18n/types';
import type { DocSlug, DocSearchResult, LocalizedDocs } from './types';

export type { DocSlug, DocSearchResult, LocalizedDocs };

const availableTranslations: Record<Language, readonly DocSlug[]> = {
  en: docOrder,
};

export function hasTranslation(slug: DocSlug, language: Language): boolean {
  return availableTranslations[language].includes(slug);
}

export function isPartialLocale(language: Language): boolean {
  return availableTranslations[language].length !== docOrder.length;
}

const languageLoaders: Record<Language, () => Promise<{ default: LocalizedDocs }>> = {
  en: () => import('./en'),
};

const languageContentCache = new Map<Language, Promise<LocalizedDocs>>();

export function loadLanguageContent(language: Language): Promise<LocalizedDocs> {
  const cached = languageContentCache.get(language);
  if (cached) return cached;
  const pending = languageLoaders[language]().then(mod => mod.default);
  languageContentCache.set(language, pending);
  pending.catch(() => languageContentCache.delete(language));
  return pending;
}

export interface LoadedDocContent {
  language: Language;
  docs: LocalizedDocs;
  english?: LocalizedDocs;
}

function rawFor(slug: DocSlug, loaded: LoadedDocContent): string {
  return loaded.docs[slug] ?? loaded.english?.[slug] ?? '';
}

function stripFrontmatter(md: string): string {
  if (md.startsWith('---')) {
    const end = md.indexOf('---', 3);
    if (end !== -1) {
      return md.slice(end + 3).trim();
    }
  }
  return md;
}

export function getDocContent(slug: DocSlug, loaded: LoadedDocContent): string {
  return stripFrontmatter(rawFor(slug, loaded));
}

export function getDocTitle(slug: DocSlug, loaded: LoadedDocContent): string {
  const raw = rawFor(slug, loaded);
  if (raw.startsWith('---')) {
    const end = raw.indexOf('---', 3);
    if (end !== -1) {
      const fm = raw.slice(3, end);
      const match = fm.match(/title:\s*(.+)/);
      if (match) return match[1].trim();
    }
  }
  return slug;
}

export function searchDocs(query: string, loaded: LoadedDocContent): DocSearchResult[] {
  if (!query.trim()) return [];
  const results: DocSearchResult[] = [];
  const lowerQuery = query.toLowerCase();
  for (const slug of docOrder) {
    const raw = rawFor(slug, loaded);
    if (!raw) continue;
    const body = stripFrontmatter(raw);
    const panels = slug === 'quickstart' ? splitQuickStart(body) : null;
    const sections = panels
      ? [{ text: panels.intro }, { text: panels.agent }, { text: panels.cli, mode: 'cli' as const }]
      : [{ text: body }];
    for (const { text: section, mode } of sections) {
      const idx = section.toLowerCase().indexOf(lowerQuery);
      if (idx !== -1) {
        const start = Math.max(0, idx - 30);
        const end = Math.min(section.length, idx + query.length + 60);
        let snippet = section.slice(start, end).replace(/[#*_`[\]()]/g, '').replace(/\n/g, ' ').trim();
        if (start > 0) snippet = '...' + snippet;
        if (end < section.length) snippet = snippet + '...';
        const title = getDocTitle(slug, loaded);
        results.push({ slug, title, snippet, ...(mode && { mode }) });
        break;
      }
    }
  }
  return results;
}
