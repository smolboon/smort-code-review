// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors
// Copyright 2026 smolboon / smort-code-review Contributors

import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act, waitFor, cleanup } from '@testing-library/react';
import { MemoryRouter, Routes, Route, useNavigate, useLocation } from 'react-router-dom';
import { LanguageProvider } from '../i18n';
import { en } from '../i18n/en';
import type { Language } from '../i18n/types';
import DocsPage from './DocsPage';

const h = vi.hoisted(() => ({
  mobile: false,
  pending: {} as Record<string, { resolve: (docs: Record<string, string>) => void; reject: (err: unknown) => void }[]>,
  loadCalls: [] as string[],
  cache: {} as Record<string, Record<string, string>>,
  inFlight: {} as Record<string, Promise<Record<string, string>> | undefined>,
  available: {} as Record<string, string[]>,
}));

vi.mock('../content/docs', () => ({
  loadLanguageContent: (lang: string) => {
    if (h.cache[lang]) return Promise.resolve(h.cache[lang]);
    if (h.inFlight[lang]) return h.inFlight[lang];
    h.loadCalls.push(lang);
    const promise = new Promise<Record<string, string>>((resolve, reject) => {
      (h.pending[lang] ??= []).push({
        resolve: (docs: Record<string, string>) => {
          h.cache[lang] = docs;
          h.inFlight[lang] = undefined;
          resolve(docs);
        },
        reject: (error: unknown) => {
          h.inFlight[lang] = undefined;
          reject(error);
        },
      });
    });
    h.inFlight[lang] = promise;
    return promise;
  },
  hasTranslation: (slug: string, lang: string) => (h.available[lang] ?? []).includes(slug),
  isPartialLocale: (lang: string) => (h.available[lang] ?? []).length < (h.available.en ?? []).length,
  getDocContent: (slug: string, loaded: { docs: Record<string, string>; english?: Record<string, string> }) =>
    loaded.docs[slug] ?? loaded.english?.[slug] ?? '',
  getDocTitle: (slug: string, loaded: { docs: Record<string, string>; english?: Record<string, string> }) => {
    const body = loaded.docs[slug] ?? loaded.english?.[slug] ?? '';
    return body ? `Title: ${body}` : slug;
  },
  searchDocs: (query: string, loaded: { docs: Record<string, string>; english?: Record<string, string> }) => {
    const q = query.trim().toLowerCase();
    if (!q) return [];
    const out: { slug: string; title: string; snippet: string }[] = [];
    const seen = new Set<string>();
    for (const source of [loaded.docs, loaded.english]) {
      if (!source) continue;
      for (const slug of Object.keys(source)) {
        if (seen.has(slug)) continue;
        seen.add(slug);
        if ((source[slug] ?? '').toLowerCase().includes(q)) {
          out.push({ slug, title: slug, snippet: '...' });
        }
      }
    }
    return out;
  },
}));

vi.mock('../components/Navbar', () => ({ default: () => <nav data-testid="navbar" /> }));
vi.mock('../components/Footer', () => ({ default: () => <footer data-testid="footer" /> }));
vi.mock('../components/MarkdownRenderer', () => ({
  default: ({ content }: { content: string }) => {
    const lines = content.split('\n');
    return (
      <div data-testid="markdown" data-content={content}>
        {lines
          .filter(line => line.startsWith('## '))
          .map(line => {
            const text = line.slice(3).trim();
            return <h2 key={text} id={text.toLowerCase().replace(/[^a-z0-9]+/g, '-')}>{text}</h2>;
          })}
        {lines
          .filter(line => line.startsWith('['))
          .map(line => {
            const match = line.match(/^\[([^\]]+)\]\(([^)]+)\)$/);
            if (!match) return null;
            return <a key={line} href={match[2]}>{match[1]}</a>;
          })}
      </div>
    );
  },
}));
vi.mock('../hooks/useResponsive', () => ({ useResponsive: () => ({ isMobile: h.mobile }) }));

const ALL_TEST_SLUGS = ['quickstart', 'installation'];

function resetFixtures() {
  h.mobile = false;
  h.loadCalls.length = 0;
  h.cache = {};
  h.inFlight = {};
  h.available = { en: [...ALL_TEST_SLUGS] };
  for (const key of Object.keys(h.pending)) delete h.pending[key];
}

function NavHistoryButtons() {
  const navigate = useNavigate();
  return (
    <>
      <button data-testid="go-back" onClick={() => navigate(-1)} />
      <button data-testid="go-forward" onClick={() => navigate(1)} />
    </>
  );
}

function CurrentLocation() {
  const { pathname, search, hash } = useLocation();
  return <div data-testid="location">{pathname}{search}{hash}</div>;
}

function renderDocsPage(initialLang: Language = 'en', initialEntry: string | string[] = '/docs/quickstart') {
  window.localStorage.setItem('smort-lang', initialLang);
  return render(
    <MemoryRouter initialEntries={typeof initialEntry === 'string' ? [initialEntry] : initialEntry}>
      <LanguageProvider>
        <NavHistoryButtons />
        <CurrentLocation />
        <Routes>
          <Route path="/docs/:slug" element={<DocsPage />} />
        </Routes>
      </LanguageProvider>
    </MemoryRouter>,
  );
}

function openSearch() {
  fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
}

function typeQuery(value: string) {
  fireEvent.change(screen.getByRole('textbox'), { target: { value } });
}

function mockReload(): ReturnType<typeof vi.fn> {
  const reloadSpy = vi.fn();
  vi.spyOn(window, 'location', 'get').mockReturnValue({
    reload: reloadSpy,
    href: 'http://localhost/',
  } as unknown as Location);
  return reloadSpy;
}

const scrollIntoView = vi.fn();

beforeEach(() => {
  window.localStorage.clear();
  window.scrollTo = () => {};
  resetFixtures();
  if (!window.requestAnimationFrame) {
    window.requestAnimationFrame = ((cb: FrameRequestCallback) =>
      setTimeout(() => cb(performance.now()), 0)) as unknown as typeof requestAnimationFrame;
    window.cancelAnimationFrame = clearTimeout as unknown as typeof cancelAnimationFrame;
  }
  Element.prototype.scrollIntoView = scrollIntoView;
  class IntersectionObserverStub {
    observe() {}
    unobserve() {}
    disconnect() {}
    takeRecords() { return []; }
  }
  (window as unknown as { IntersectionObserver: unknown }).IntersectionObserver = IntersectionObserverStub;
  scrollIntoView.mockClear();
});

afterEach(() => {
  cleanup();
});

describe('DocsPage', () => {
  it('redirects an unknown doc slug to the canonical quickstart URL', async () => {
    renderDocsPage('en', '/docs/troubleshooting/?source=missing#timeout-errorsuttggggg');

    await waitFor(() => {
      expect(screen.getByTestId('location').textContent).toBe('/docs/quickstart');
    });

    await act(async () => {
      h.pending.en[0].resolve({ quickstart: 'quickstart body' });
    });
    expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('quickstart body');
  });

  it('keeps a known doc slug and its fragment on their own URL', async () => {
    renderDocsPage('en', '/docs/installation#intro');

    await act(async () => {
      h.pending.en[0].resolve({ installation: '## Intro\n\ninstallation body' });
    });

    expect(screen.getByTestId('location').textContent).toBe('/docs/installation#intro');
    expect(screen.getByTestId('markdown').getAttribute('data-content')).toContain('installation body');
  });

  it('opens the coding agent overview directly and places it first in Integrations', async () => {
    renderDocsPage('en', '/docs/coding-agents');

    await act(async () => {
      h.pending.en[0].resolve({
        'coding-agents': 'coding agent overview',
        telemetry: 'telemetry body',
        'agent-skill': 'agent skill body',
      });
    });

    expect(screen.getByTestId('location').textContent).toBe('/docs/coding-agents');
    expect(screen.getByTestId('markdown')).toHaveAttribute('data-content', 'coding agent overview');
    const integrations = screen.getByText(en['docs.sidebar.integrations']).closest('section');
    expect(integrations?.querySelector('a')).toHaveAttribute('href', '/docs/coding-agents');
    expect(screen.queryByRole('button', { name: /Telemetry/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^Agent Skills\s*›$/ }));
    expect(screen.getByTestId('location').textContent).toBe('/docs/agent-skill');
  });

  it('lets readers open a parent guide or expand its children independently', () => {
    renderDocsPage();
    expect(screen.queryByRole('link', { name: /ChatGPT/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Model Configuration' }));
    expect(screen.getByRole('link', { name: /ChatGPT/ })).toHaveAttribute('href', '/docs/chatgpt-preview');
    expect(screen.getByTestId('location')).toHaveTextContent('/docs/quickstart');
    fireEvent.click(screen.getByRole('link', { name: 'Model Configuration' }));
    expect(screen.getByTestId('location')).toHaveTextContent('/docs/configuration');
  });

  it('opens the right group for deep links and exposes navigation and search on mobile', () => {
    h.mobile = true;
    renderDocsPage('en', '/docs/tools');
    fireEvent.click(screen.getByRole('button', { name: 'Docs' }));
    expect(screen.getByRole('link', { name: 'Built-in Tools' })).toHaveAttribute('aria-current', 'page');
    expect(screen.queryByRole('link', { name: 'Telemetry' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('link', { name: 'Code Scan' }));
    expect(screen.getByTestId('location')).toHaveTextContent('/docs/scan');
    expect(screen.getByRole('button', { name: 'Docs' })).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(screen.getByRole('button', { name: en['docs.search.placeholder'] }));
    expect(screen.getByRole('textbox')).toBeInTheDocument();
  });

  it('defaults to agents and keeps the CLI tab in the URL, history, and TOC', async () => {
    renderDocsPage();
    const quickstart = 'Intro\n<!-- agent -->\n## Agents\n<!-- cli -->\n## Terminal';
    await act(async () => { h.pending.en[0].resolve({ quickstart }); });
    expect(screen.getByRole('tab', { name: 'Coding Agents' })).toHaveAttribute('aria-selected', 'true');
    fireEvent.keyDown(screen.getByRole('tab', { name: 'Coding Agents' }), { key: 'ArrowRight' });
    expect(screen.getByTestId('location')).toHaveTextContent('/docs/quickstart?mode=cli');
    expect(screen.getByRole('button', { name: 'Terminal' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Agents' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId('go-back'));
    expect(screen.getByRole('tabpanel')).toHaveTextContent('Agents');
  });

  it('opens the CLI panel for a previously shared install heading', async () => {
    renderDocsPage('en', '/docs/quickstart#step-1-install-the-cli');
    const quickstart = 'Intro\n<!-- agent -->\n## Agents\n<!-- cli -->\n## Step 1 Install the CLI';
    await act(async () => { h.pending.en[0].resolve({ quickstart }); });
    expect(screen.getByRole('tab', { name: 'CLI' })).toHaveAttribute('aria-selected', 'true');
    await waitFor(() => expect(scrollIntoView).toHaveBeenCalled());
  });

  it('redirects a moved configuration bookmark to the same advanced heading', async () => {
    h.available.en.push('configuration', 'advanced-configuration');
    renderDocsPage('en', '/docs/configuration#timeouts');
    await act(async () => {
      h.pending.en[0].resolve({ configuration: '## Models', 'advanced-configuration': '## Timeouts' });
    });
    expect(screen.getByTestId('location')).toHaveTextContent('/docs/advanced-configuration#timeouts');
    expect(screen.getByRole('link', { name: 'Advanced Configuration' })).toHaveAttribute('aria-current', 'page');
    await waitFor(() => expect(scrollIntoView).toHaveBeenCalled());
  });

  it('replaces the unknown URL so Back returns to the previous document', async () => {
    renderDocsPage('en', ['/docs/installation', '/docs/unknown#missing']);

    await waitFor(() => {
      expect(screen.getByTestId('location').textContent).toBe('/docs/quickstart');
    });

    fireEvent.click(screen.getByTestId('go-back'));
    await waitFor(() => {
      expect(screen.getByTestId('location').textContent).toBe('/docs/installation');
    });
  });

  it('shows a loading state, then renders the loaded content', async () => {
    renderDocsPage('en');

    expect(screen.getByRole('status').textContent).toBe('Loading documentation...');
    expect(screen.queryByTestId('markdown')).toBeNull();

    await act(async () => {
      h.pending.en[0].resolve({ quickstart: 'quickstart body' });
    });

    expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('quickstart body');
    expect(screen.getByText('Title: quickstart body')).toBeTruthy();
  });

  it('shows an error with a retry action and recovers without a reload', async () => {
    renderDocsPage('en');

    await act(async () => {
      h.pending.en[0].reject(new Error('chunk load failed'));
    });

    expect(screen.getByRole('alert').textContent).toContain('Failed to load documentation content.');

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(h.loadCalls.filter(c => c === 'en').length).toBe(2);

    await act(async () => {
      h.pending.en[1].resolve({ quickstart: 'recovered body' });
    });

    expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('recovered body');
  });

  it('offers guarded page reload after repeated stale chunk failures', async () => {
    const reloadSpy = mockReload();
    renderDocsPage('en');

    await act(async () => {
      h.pending.en[0].reject(new Error('Loading chunk 7 failed.'));
    });
    expect(screen.queryByRole('button', { name: en['error.reload'] })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: en['docs.content.retry'] }));
    await act(async () => {
      h.pending.en[1].reject(new Error('Loading chunk 7 failed.'));
    });

    expect(screen.getByRole('button', { name: en['error.reload'] })).toBeTruthy();
    sessionStorage.setItem('ocr-chunk-reload-attempted', 'true');
    fireEvent.click(screen.getByRole('button', { name: en['error.reload'] }));
    expect(sessionStorage.getItem('ocr-chunk-reload-attempted')).toBeNull();
    expect(reloadSpy).toHaveBeenCalledTimes(1);
  });

  it('navigating to another article reuses the loaded content', async () => {
    renderDocsPage('en');

    await act(async () => {
      h.pending.en[0].resolve({ quickstart: 'quickstart body', installation: 'installation body' });
    });

    fireEvent.click(screen.getAllByText('Installation')[0]);

    await waitFor(() => {
      expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('installation body');
    });
    expect(h.loadCalls.filter(c => c === 'en').length).toBe(1);
  });

  it('searches loaded English docs via keyboard shortcut', async () => {
    renderDocsPage('en');
    await act(async () => {
      h.pending.en[0].resolve({ quickstart: 'quickstart searchable body' });
    });

    openSearch();
    typeQuery('searchable');
    expect(screen.getByText('quickstart')).toBeTruthy();
  });

  it('scrolls to the URL fragment only after the content renders', async () => {
    renderDocsPage('en', '/docs/quickstart#intro');

    expect(scrollIntoView).not.toHaveBeenCalled();

    await act(async () => {
      h.pending.en[0].resolve({ quickstart: '## Intro\n\nintro body' });
    });

    await waitFor(() => {
      expect(scrollIntoView).toHaveBeenCalledTimes(1);
    });
  });

  it('updates the page TOC after the content renders', async () => {
    renderDocsPage('en');

    await act(async () => {
      h.pending.en[0].resolve({ quickstart: '## Intro\n\nintro body\n\n## Details\n\ndetails body' });
    });

    expect(screen.getByRole('button', { name: 'Intro' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Details' })).toBeTruthy();
  });

  it('browser back and forward re-render content without reloading', async () => {
    renderDocsPage('en');

    await act(async () => {
      h.pending.en[0].resolve({ quickstart: 'quickstart body', installation: 'installation body' });
    });
    expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('quickstart body');

    fireEvent.click(screen.getAllByText('Installation')[0]);
    await waitFor(() => {
      expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('installation body');
    });

    fireEvent.click(screen.getByTestId('go-back'));
    await waitFor(() => {
      expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('quickstart body');
    });

    fireEvent.click(screen.getByTestId('go-forward'));
    await waitFor(() => {
      expect(screen.getByTestId('markdown').getAttribute('data-content')).toBe('installation body');
    });

    expect(h.loadCalls.filter(c => c === 'en').length).toBe(1);
  });
});
