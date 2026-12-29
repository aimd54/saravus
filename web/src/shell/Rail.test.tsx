// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { browser } from '../api/session';
import { Rail } from './Rail';

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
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

it('links to the source code, with a login and without', () => {
  const { rerender } = render(<Rail route={{ name: 'home' }} />);
  expect(screen.getByRole('link', { name: 'Source code' })).toHaveAttribute('href', '/source');
  rerender(<Rail route={{ name: 'home' }} me={{ name: 'alice', teams: [], admin: false }} />);
  expect(screen.getByRole('link', { name: 'Source code' })).toHaveAttribute('href', '/source');
});

it('shows nobody and no logout without a login', () => {
  render(<Rail route={{ name: 'home' }} />);
  expect(screen.queryByRole('button', { name: /Log out/ })).toBeNull();
});

it('names who is logged in on the logout button', () => {
  const { rerender } = render(<Rail route={{ name: 'home' }} me={{ name: 'alice', teams: ['team-care', 'team-sales'], admin: false }} />);
  expect(screen.getByRole('button', { name: 'Log out alice, team-care, team-sales' })).toBeEnabled();
  rerender(<Rail route={{ name: 'home' }} me={{ name: 'alice', teams: [], admin: true }} />);
  expect(screen.getByRole('button', { name: 'Log out alice, admin' })).toBeEnabled();
  rerender(<Rail route={{ name: 'home' }} me={{ name: 'alice', teams: [], admin: false }} />);
  expect(screen.getByRole('button', { name: 'Log out alice, in no team' })).toBeEnabled();
});

it('logs out, and says when that fails', async () => {
  const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
  const f = vi.fn<typeof fetch>().mockResolvedValueOnce(new Response('', { status: 403 })).mockResolvedValueOnce(new Response('{"next":"/auth/logged-out"}'));
  vi.stubGlobal('fetch', f);
  render(<Rail route={{ name: 'home' }} me={{ name: 'alice', teams: [], admin: true }} />);
  const button = screen.getByRole('button', { name: /Log out/ });
  await userEvent.click(button);
  expect(await screen.findByRole('alert')).toHaveTextContent('The logout failed; try again');
  expect(go).not.toHaveBeenCalled();
  await userEvent.click(button);
  await vi.waitFor(() => expect(go).toHaveBeenCalledWith('/auth/logged-out'));
});
