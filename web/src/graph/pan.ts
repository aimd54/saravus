// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Box } from './layout';

export interface View { x: number; y: number; zoom: number }
export interface Size { width: number; height: number }

/** How far from the canvas's edges a card counts as in view. */
export const MARGIN = 16;

const screen = (b: Box, v: View) => ({
  left: b.x * v.zoom + v.x, top: b.y * v.zoom + v.y,
  right: (b.x + b.width) * v.zoom + v.x, bottom: (b.y + b.height) * v.zoom + v.y,
});

/** Whether the box lies wholly inside the canvas, MARGIN from its edges. */
export function inView(b: Box, v: View, s: Size): boolean {
  const r = screen(b, v);
  return r.left >= MARGIN && r.top >= MARGIN && r.right <= s.width - MARGIN && r.bottom <= s.height - MARGIN;
}

// The smallest shift along one axis that brings [lo, hi] inside the canvas,
// held to the shifts that keep [keepLo, keepHi] inside when it fits.
function shift(lo: number, hi: number, keepLo: number, keepHi: number, size: number): number {
  let d = 0;
  if (hi > size - MARGIN) d = size - MARGIN - hi;
  if (lo + d < MARGIN) d = MARGIN - lo;
  const min = MARGIN - keepLo;
  const max = size - MARGIN - keepHi;
  return min <= max ? Math.min(max, Math.max(min, d)) : d;
}

/** The view that brings target into the canvas by the smallest pan, never
 *  pushing keep out of it: the card a person opened stays in view first,
 *  and the target comes as far into view as that allows. The zoom stays. */
export function panToShow(target: Box, keep: Box, v: View, s: Size): View {
  const t = screen(target, v);
  const k = screen(keep, v);
  return {
    x: v.x + shift(t.left, t.right, k.left, k.right, s.width),
    y: v.y + shift(t.top, t.bottom, k.top, k.bottom, s.height),
    zoom: v.zoom,
  };
}
