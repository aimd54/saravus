// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, expect, it } from 'vitest';
import { applyTheme, initialTheme } from './theme';

// A store holding v under saravus.theme only, so a theme read from any
// other key reads as nothing.
const store = (v: string | null) =>
  ({ getItem: (k: string) => (k === 'saravus.theme' ? v : null), setItem() {} }) as unknown as Storage;

afterEach(() => localStorage.clear());

it('defaults to dark', () => {
  expect(initialTheme(store(null))).toBe('dark');
  expect(initialTheme(store('purple'))).toBe('dark');
  expect(initialTheme(undefined)).toBe('dark');
});

it('remembers light', () => expect(initialTheme(store('light'))).toBe('light'));

it('applies to the page and stores the choice', () => {
  applyTheme('light');
  expect(document.documentElement.dataset.theme).toBe('light');
  expect(localStorage.getItem('saravus.theme')).toBe('light');
  expect(initialTheme()).toBe('light');
  applyTheme('dark');
  expect(document.documentElement.dataset.theme).toBe('dark');
  expect(localStorage.getItem('saravus.theme')).toBe('dark');
});
