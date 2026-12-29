// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, it } from 'vitest';
import { fitAmong, fitMiddle } from './fit';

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

const append = 'daily_revenue.append_data.lake_gold_revenue';
const create = 'daily_revenue.create_table.gold_revenue';

it('shows where two names differ when both shorten alike', () => {
  expect(fitMiddle(append, 200, byChars)).toBe(fitMiddle(create, 200, byChars));
  expect(fitAmong(append, 200, byChars, [append, create])).toBe('…append_da…d_revenue');
  expect(fitAmong(create, 200, byChars, [append, create])).toBe('…create_ta…d_revenue');
});

it('leaves a name alone that no other looks like', () => {
  expect(fitAmong(append, 200, byChars, [append, 'gold.revenue'])).toBe(fitMiddle(append, 200, byChars));
  expect(fitAmong('gold.revenue', 200, byChars, ['gold.revenue', append])).toBe('gold.revenue');
});

it.each([
  ['far into a long word', 'team.aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1bbbbbbbbbbbbbbbbbbbbbbbb', 'team.aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa2bbbbbbbbbbbbbbbbbbbbbbbb'],
  ['where one goes on', 'team.orders_of_the_day_and_night_x_orders', 'team.orders_of_the_day_and_night_x_x_orders'],
])('tells apart names that differ %s', (_, a, b) => {
  const [x, y] = [fitAmong(a, 200, byChars, [a, b]), fitAmong(b, 200, byChars, [a, b])];
  expect(x).not.toBe(y);
  expect(byChars(x)).toBeLessThanOrEqual(200);
  expect(byChars(y)).toBeLessThanOrEqual(200);
});
