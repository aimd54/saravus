// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { STATES, type State } from '../api/types';
import { GLYPH_SHAPES, shapeOf } from '../test/shapes';
import { Glyph } from './Glyph';

const drawn = (state: State) => render(<Glyph state={state} />).container.querySelector('svg');

describe('Glyph', () => {
  it.each(STATES)('draws %s with its own shape', (state) => {
    expect(shapeOf(drawn(state))).toBe(GLYPH_SHAPES[state]);
  });

  it('no two states share a drawing', () => {
    const drawings = STATES.map((s) => drawn(s)!.innerHTML);
    expect(drawings.every((d) => d.length > 0)).toBe(true);
    expect(new Set(drawings).size).toBe(STATES.length);
  });

  it('the diamond and the triangle point the right way', () => {
    expect(drawn('failed')!.querySelector('path')!.getAttribute('d')).toBe('M6 0.3 L11.7 6 L6 11.7 L0.3 6 Z');
    expect(drawn('late')!.querySelector('path')!.getAttribute('d')).toBe('M6 0.9 L11.3 10.6 H0.7 Z');
  });
});
