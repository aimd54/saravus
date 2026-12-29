// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import { easeIn, easeOut } from './easing';

describe.each([['easeOut', easeOut], ['easeIn', easeIn]] as const)('%s', (_, ease) => {
  it('runs from 0 to 1 and never back', () => {
    expect(ease(0)).toBe(0);
    expect(ease(1)).toBe(1);
    let last = 0;
    for (let x = 0.05; x <= 1; x += 0.05) {
      const y = ease(x);
      expect(y).toBeGreaterThanOrEqual(last);
      last = y;
    }
  });
});

it('ease-out is front-loaded and ease-in back-loaded', () => {
  expect(easeOut(0.3)).toBeGreaterThan(0.6);
  expect(easeIn(0.3)).toBeLessThan(0.15);
});
