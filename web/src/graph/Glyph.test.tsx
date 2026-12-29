// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { STATES, type State } from '../api/types';
import { GLYPH_DRAWINGS, isGlyph } from '../test/shapes';
import { Glyph } from './Glyph';

const drawn = (state: State, size?: number) => render(<Glyph state={state} size={size} />).container.querySelector('svg');

describe('Glyph', () => {
  it.each(STATES)('draws %s in its own shape', (state) => {
    expect(drawn(state)!.innerHTML).toBe(GLYPH_DRAWINGS[state]);
    expect(isGlyph(drawn(state), state, 11)).toBe(true);
  });

  it.each(STATES)('draws %s at the size it is given', (state) => {
    expect(isGlyph(drawn(state, 8), state, 8)).toBe(true);
    expect(isGlyph(drawn(state, 8), state, 11)).toBe(false);
  });

  it('no two states share a drawing', () => {
    const drawings = STATES.map((s) => drawn(s)!.innerHTML);
    expect(drawings.every((d) => d.length > 0)).toBe(true);
    expect(new Set(drawings).size).toBe(STATES.length);
  });
});
