// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, it } from 'vitest';
import { ago, figureText, isOld } from './time';

const now = new Date('2026-10-16T02:40:00Z');
const before = (s: number) => new Date(now.getTime() - s * 1000);

it.each([
  [9, '9 s ago'], [59, '59 s ago'], [60, '1 min ago'], [3599, '59 min ago'],
  [3600, '1 h ago'], [47 * 3600, '47 h ago'], [50 * 3600, '2 d ago'], [-5, '0 s ago'],
])('%i seconds read %s', (s, want) => expect(ago(before(s), now)).toBe(want));

it('a figure with a time appends it', () => {
  expect(figureText({ text: 'written', since: before(9) }, now)).toBe('written 9 s ago');
  expect(figureText({ text: '', since: before(9) }, now)).toBe('9 s ago');
  expect(figureText({ text: 'lag 120' }, now)).toBe('lag 120');
  expect(figureText(undefined, now)).toBe('');
});

it('data is old once it is more than five minutes behind', () => {
  expect(isOld(before(300), now)).toBe(false);
  expect(isOld(before(301), now)).toBe(true);
  expect(isOld(before(-301), now)).toBe(false);
});
