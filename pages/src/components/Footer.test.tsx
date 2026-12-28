// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors
// Copyright 2026 smolboon / smort-code-review Contributors

import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import githubIcon from '../assets/icons/icon-github.svg';
import { LanguageProvider } from '../i18n';
import { en } from '../i18n/en';
import Footer from './Footer';

function renderFooter() {
  return render(
    <LanguageProvider>
      <Footer />
    </LanguageProvider>,
  );
}

afterEach(() => {
  cleanup();
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe.each([375, 1440])('Footer at %dpx', (width) => {
  it('links to the contact profile in English', () => {
    vi.stubGlobal('innerWidth', width);
    localStorage.setItem('smort-lang', 'en');
    renderFooter();

    const footer = within(screen.getByRole('contentinfo'));
    const contact = footer.getByRole('link', { name: en['footer.contact'] });
    expect(contact).toBeVisible();
    expect(contact).toHaveAttribute('href', 'https://github.com/smolboon');
    expect(contact).toHaveAttribute('target', '_blank');
    expect(contact).toHaveAttribute('rel', 'noopener noreferrer');
    expect(within(contact).getByRole('presentation')).toHaveAttribute('src', githubIcon);
    expect(footer.getByRole('link', { name: en['footer.brand'] }))
      .toHaveAttribute('href', 'https://github.com/smolboon/smort-code-review');
  });
});

it('keeps the contact link keyboard accessible', async () => {
  localStorage.setItem('smort-lang', 'en');
  const user = userEvent.setup();
  renderFooter();

  await user.tab();
  await user.tab();
  expect(screen.getByRole('link', { name: 'Contact us' })).toHaveFocus();
  await user.tab();
  expect(screen.getByRole('button', { name: 'English' })).toHaveFocus();
});
