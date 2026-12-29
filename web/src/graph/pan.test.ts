// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import { inView, panToShow } from './pan';

// The margin is 16 pixels; the numbers below are written out.

const size = { width: 1000, height: 600 };
const at = (x: number, y: number, width = 148, height = 64) => ({ x, y, width, height });
const still = { x: 0, y: 0, zoom: 1 };

describe('panToShow', () => {
  it('leaves the view alone when the target is in view', () => {
    expect(panToShow(at(500, 200), at(100, 100, 420, 448), still, size)).toEqual(still);
  });

  it('pans by the overflow only, to the margin', () => {
    const v = panToShow(at(900, 200), at(300, 76, 420, 448), still, size);
    expect(v).toEqual({ x: -64, y: 0, zoom: 1 });
    expect(inView(at(900, 200), v, size)).toBe(true);
    expect(inView(at(300, 76, 420, 448), v, size)).toBe(true);
  });

  it('never pushes the opened card out, bringing the target as far as that allows', () => {
    const keep = at(300, 76, 420, 448);
    const v = panToShow(at(1500, 200), keep, still, size);
    expect(v.x).toBe(-284);
    expect(inView(keep, v, size)).toBe(true);
    expect(inView(at(1500, 200), v, size)).toBe(false);
  });

  it('pans up and left as well as right and down, keeping the zoom', () => {
    const view = { x: 100, y: 50, zoom: 0.5 };
    const v = panToShow(at(-400, -200), at(0, 0), view, size);
    // On screen the target starts at (-100, -50).
    expect(v).toEqual({ x: 216, y: 116, zoom: 0.5 });
    expect(inView(at(-400, -200), v, size)).toBe(true);
  });
});

describe('inView', () => {
  it('counts a box inside the margins only', () => {
    expect(inView(at(16, 16), still, size)).toBe(true);
    expect(inView(at(15, 16), still, size)).toBe(false);
    expect(inView(at(836, 520), still, size)).toBe(true);
    expect(inView(at(837, 100), still, size)).toBe(false);
  });
});
