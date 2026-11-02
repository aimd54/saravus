// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { CARD, chevron, silhouette, UNFOLDED } from './geometry';

describe('silhouettes', () => {
  it('a compact job is exactly a chevron', () => {
    expect(chevron(0, 0, CARD.width, CARD.height)).toBe('M0,0 H136 V0 L148,32 L136,64 V64 H0 V64 L9,32 L0,0 Z');
  });
  it('an unfolded job keeps its notch and point on the middle 64 pixels', () => {
    expect(chevron(0, 0, UNFOLDED.width, UNFOLDED.height)).toBe('M0,0 H408 V184 L420,216 L408,248 V432 H0 V248 L9,216 L0,184 Z');
  });
  it('each role has its own shape', () => {
    const shapes = (['dataset', 'job', 'dashboard', 'collapsed'] as const).map((r) => silhouette(r, 0, 0, 148, 64));
    expect(new Set(shapes).size).toBe(4);
    expect(shapes[0]).toContain('A9,9');
    expect(shapes[3]).toContain('A2,2');
  });
});
