// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { fitMiddle } from './fit';

const byChars = (s: string) => s.length * 10;

it('keeps a name that fits', () => expect(fitMiddle('gold.revenue', 200, byChars)).toBe('gold.revenue'));

it('shortens in the middle, keeping both ends', () => {
  const out = fitMiddle('sales.events_raw', 130, byChars);
  expect(byChars(out)).toBeLessThanOrEqual(130);
  expect(out).toBe('sales.…ts_raw');
  expect(out.startsWith('sales.')).toBe(true);
  expect(out.endsWith('_raw')).toBe(true);
});

it('uses the room it has', () => {
  const out = fitMiddle('silver.customer_profiles_with_sessions', 200, byChars);
  expect(byChars(out)).toBe(200);
});
