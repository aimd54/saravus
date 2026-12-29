// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { State } from '../api/types';

/** Each state's glyph as drawn, element by element and attribute by
 *  attribute. Glyph.test.tsx pins it; the card's
 *  tests use it to check that a glyph is the right one, not only labelled
 *  so, and visible (a circle of radius 0 differs). */
export const GLYPH_DRAWINGS: Record<State, string> = {
  ok: '<circle cx="6" cy="6" r="4.3" class="sv-g-fill"></circle>',
  late:
    '<path d="M6 0.9 L11.3 10.6 H0.7 Z" class="sv-g-fill" stroke-linejoin="round"></path>' +
    '<rect x="5.35" y="4" width="1.3" height="3.6" rx=".5" class="sv-g-cut"></rect>' +
    '<rect x="5.35" y="8.3" width="1.3" height="1.3" rx=".5" class="sv-g-cut"></rect>',
  failed: '<path d="M6 0.3 L11.7 6 L6 11.7 L0.3 6 Z" class="sv-g-fill"></path>',
  unknown: '<circle cx="6" cy="6" r="4" class="sv-g-ring" stroke-width="1.6"></circle>',
};

/** The box every drawing above is made in. */
export const GLYPH_VIEWBOX = '0 0 12 12';

/** True when el is the glyph of state, labelled so and drawn so, at size
 *  pixels square over the whole of its drawing's box. */
export function isGlyph(el: Element | null, state: State, size: number): boolean {
  return (
    el?.getAttribute('data-glyph') === state &&
    el.innerHTML === GLYPH_DRAWINGS[state] &&
    el.getAttribute('viewBox') === GLYPH_VIEWBOX &&
    el.getAttribute('width') === String(size) &&
    el.getAttribute('height') === String(size)
  );
}
