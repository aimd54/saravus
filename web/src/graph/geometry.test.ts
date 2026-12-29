// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import { CARD, chevron, entryInset, flatness, silhouette, UNFOLDED } from './geometry';

describe('silhouettes', () => {
  it('a compact job is exactly a chevron', () => {
    expect(chevron(0, 0, CARD.width, CARD.height)).toBe('M0,0 H136 V0 L148,32 L136,64 V64 H0 V64 L9,32 L0,0 Z');
  });
  it('an unfolded job has straight sides, with no notch or point', () => {
    expect(chevron(0, 0, UNFOLDED.width, UNFOLDED.height, 1)).toBe('M0,0 H420 V192 L420,224 L420,256 V448 H0 V256 L0,224 L0,192 Z');
  });
  it('a job halfway through unfolding has half its notch and point', () => {
    expect(chevron(0, 0, 148, 64, 0.5)).toBe('M0,0 H142 V0 L148,32 L142,64 V64 H0 V64 L4.5,32 L0,0 Z');
  });
  it('flatness runs from a compact card to an unfolded one, and no further', () => {
    expect(flatness(CARD.height)).toBe(0);
    expect(flatness((CARD.height + UNFOLDED.height) / 2)).toBe(0.5);
    expect(flatness(UNFOLDED.height)).toBe(1);
    expect(flatness(CARD.height - 1)).toBe(0);
    expect(flatness(UNFOLDED.height + 1)).toBe(1);
  });
  it('an edge ends inside a job, short of a box, and on the side of any other card', () => {
    expect(entryInset('job', 0)).toBe(5);
    expect(entryInset('job', 0.5)).toBe(2.5);
    expect(entryInset('job', 1)).toBe(0);
    expect(entryInset('collapsed', 0)).toBe(-3);
    expect(entryInset('dataset', 0)).toBe(0);
  });
  it('each role has its own shape', () => {
    const shapes = (['dataset', 'job', 'dashboard', 'collapsed'] as const).map((r) => silhouette(r, 0, 0, 148, 64));
    expect(new Set(shapes).size).toBe(4);
    expect(shapes[0]).toContain('A9,9');
    expect(shapes[3]).toContain('A2,2');
  });
});
