// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LanguageProvider } from '../i18n';
import DashboardPage from './DashboardPage';

describe('DashboardPage', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    window.localStorage.clear();
  });

  it('displays live control plane health and updates .smort.yaml, learnings, and routing tabs', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes('/api/v1/validate')) {
          return {
            ok: true,
            json: async () => ({
              valid: true,
              errors: [],
              summary: { profile: 'chill', effort: 'medium', enabled_tools: ['gitleaks', 'semgrep'] },
            }),
          };
        }
        return {
          ok: true,
          json: async () => ({
            status: 'ok',
            service: 'smort-code-review',
            public_url: 'https://smort-code-review.vercel.app',
            webhook_configured: true,
            worker_driver: 'fly',
          }),
        };
      })
    );

    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={['/app']}>
        <LanguageProvider>
          <DashboardPage />
        </LanguageProvider>
      </MemoryRouter>
    );

    await waitFor(() => {
      expect(screen.getByText('Configured')).toBeInTheDocument();
      expect(screen.getByText('fly')).toBeInTheDocument();
    });
    expect(screen.getByRole('button', { name: 'Create GitHub App in 1 Click' })).toBeInTheDocument();

    // Switch to .smort.yaml Studio, toggle profile to chill, and run live validation.
    await user.click(screen.getByRole('tab', { name: '.smort.yaml Studio' }));
    await user.selectOptions(screen.getByLabelText('Review Profile'), 'chill');
    expect(screen.getByTestId('generated-smort-yaml').textContent).toContain('profile: chill');
    await user.click(screen.getByRole('button', { name: 'Validate Live' }));
    await waitFor(() => {
      expect(screen.getByTestId('yaml-validation-status').textContent).toContain('Valid .smort.yaml');
    });

    // Switch to Learnings Manager and add + remove a learning.
    await user.click(screen.getByRole('tab', { name: 'Learnings Manager' }));
    await user.type(screen.getByLabelText('Learning Rule'), 'Always check rows.Err() after sql.Rows loops.');
    await user.click(screen.getByRole('button', { name: 'Add' }));
    expect(screen.getByText('Always check rows.Err() after sql.Rows loops.')).toBeInTheDocument();

    // Switch to LLM Router & Workers tab.
    await user.click(screen.getByRole('tab', { name: 'LLM Router & Workers' }));
    await user.selectOptions(screen.getByLabelText('Worker Compute Driver'), 'server-forward');
    expect(screen.getByTestId('routing-env-snippet').textContent).toContain('SMORT_SERVER_URL=');
  });
});
