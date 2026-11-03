// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it } from 'vitest';
import { Rail } from './Rail';

afterEach(() => {
  sessionStorage.clear();
  localStorage.clear();
  delete document.documentElement.dataset.theme;
  history.replaceState(null, '', '/');
});

const current = () => screen.getByRole('button', { name: 'Current journey' });

it('offers the journey on screen before the view has stored it', async () => {
  history.replaceState(null, '', '/journey/daily-revenue?depth=5');
  render(<Rail route={{ name: 'journey', id: 'daily-revenue' }} />);
  expect(current()).toBeEnabled();
  expect(current()).toHaveAttribute('aria-current', 'page');
  await userEvent.click(current());
  expect(location.pathname + location.search).toBe('/journey/daily-revenue?depth=5');
});

it('returns to the last journey from another page', async () => {
  sessionStorage.setItem('saravus.lastJourney', '/journey/weekly-churn?depth=3');
  render(<Rail route={{ name: 'home' }} />);
  expect(current()).toBeEnabled();
  expect(current()).not.toHaveAttribute('aria-current');
  await userEvent.click(current());
  expect(location.pathname + location.search).toBe('/journey/weekly-churn?depth=3');
});

it('has no journey to return to before one is opened', () => {
  render(<Rail route={{ name: 'home' }} />);
  expect(current()).toBeDisabled();
});

it('switches the theme and keeps the choice', async () => {
  render(<Rail route={{ name: 'home' }} />);
  await userEvent.click(screen.getByRole('button', { name: 'Light theme' }));
  expect(document.documentElement.dataset.theme).toBe('light');
  expect(localStorage.getItem('saravus.theme')).toBe('light');
  await userEvent.click(screen.getByRole('button', { name: 'Dark theme' }));
  expect(document.documentElement.dataset.theme).toBe('dark');
  expect(localStorage.getItem('saravus.theme')).toBe('dark');
  expect(screen.getByRole('button', { name: 'Light theme' })).toBeInTheDocument();
});
