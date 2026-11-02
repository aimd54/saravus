// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import type { State } from '../api/types';

/** What a state's glyph is drawn with, element by element: "circle.sv-g-fill"
 *  and so on. Glyph.test.tsx pins one per state; the card's tests use it to
 *  check that a glyph is the right one, not only labelled so. */
export const GLYPH_SHAPES: Record<State, string> = {
  ok: 'circle.sv-g-fill',
  late: 'path.sv-g-fill rect.sv-g-cut rect.sv-g-cut',
  failed: 'path.sv-g-fill',
  unknown: 'circle.sv-g-ring',
};

export function shapeOf(svg: Element | null): string {
  if (!svg) return '';
  return [...svg.children].map((c) => `${c.tagName.toLowerCase()}.${c.getAttribute('class') ?? ''}`).join(' ');
}

/** True when el is the glyph of state: labelled so and drawn so. */
export function isGlyph(el: Element | null, state: State): boolean {
  return el?.getAttribute('data-glyph') === state && shapeOf(el) === GLYPH_SHAPES[state];
}
