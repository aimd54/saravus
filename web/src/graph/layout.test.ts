// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import ELK from 'elkjs/lib/elk.bundled.js';
import { describe, expect, it } from 'vitest';
import { CARD, UNFOLDED } from './geometry';
import { anchor, chooseAnchor, elkEngine, interpolate, type Frame, type Layout } from './layout';

const engine = elkEngine(new ELK());
const node = (id: string, size: { width: number; height: number } = CARD) => ({ id, ...size });

describe('elkEngine', () => {
  it('reads left to right with 28 pixels between layers', async () => {
    const { frame: f } = await engine([node('a'), node('b'), node('c')], [{ id: 'a>b', from: 'a', to: 'b' }, { id: 'b>c', from: 'b', to: 'c' }]);
    expect(f.b!.x - (f.a!.x + CARD.width)).toBeGreaterThanOrEqual(28);
    expect(f.c!.x).toBeGreaterThan(f.b!.x);
  });

  it('keeps the input order within a layer', async () => {
    const { frame: f } = await engine([node('a1'), node('a2'), node('a3'), node('b')],
      ['a1', 'a2', 'a3'].map((a) => ({ id: `${a}>b`, from: a, to: 'b' })));
    expect(f.a1!.y).toBeLessThan(f.a2!.y);
    expect(f.a2!.y).toBeLessThan(f.a3!.y);
  });

  it('draws a box that both feeds a hop and is fed by it', async () => {
    const { frame: f } = await engine([node('a'), node('b'), node('box')],
      [{ id: 'a>b', from: 'a', to: 'b' }, { id: 'b>box', from: 'b', to: 'box' }, { id: 'box>b', from: 'box', to: 'b' }, { id: 'box>a', from: 'box', to: 'a' }]);
    const all = [f.a!, f.b!, f.box!];
    for (const [i, p] of all.entries()) {
      expect(Number.isFinite(p.x) && Number.isFinite(p.y)).toBe(true);
      for (const q of all.slice(i + 1)) {
        expect(p.x + p.width <= q.x || q.x + q.width <= p.x || p.y + p.height <= q.y || q.y + q.height <= p.y).toBe(true);
      }
    }
  });

  it('gives an unfolded card its size', async () => {
    const { frame: f } = await engine([node('a', UNFOLDED)], []);
    expect(f.a).toMatchObject({ width: 420, height: 448 });
  });
});

describe('anchor', () => {
  const prev: Frame = { a: { x: 100, y: 200, width: 148, height: 64 }, b: { x: 300, y: 200, width: 148, height: 64 } };
  const next: Layout = { frame: { a: { x: 0, y: 0, width: 420, height: 352 }, b: { x: 450, y: 144, width: 148, height: 64 } }, routes: {} };

  it('keeps the anchor’s left middle point', () => {
    const out = anchor(prev, next, 'a').frame;
    expect(out.a!.x).toBe(100);
    expect(out.a!.y + out.a!.height / 2).toBe(232);
    expect(out.b!.x - out.a!.x).toBe(450);
    expect(out.b!.y - out.a!.y).toBe(144);
  });

  it('changes nothing for an anchor that was not on screen', () => {
    expect(anchor(prev, next, 'zz')).toEqual(next);
  });
});

it('interpolate reaches its target', () => {
  const from: Layout = { frame: { a: { x: 0, y: 0, width: 148, height: 64 } }, routes: {} };
  const to: Layout = { frame: { a: { x: 100, y: 50, width: 420, height: 352 }, n: { x: 9, y: 9, width: 148, height: 64 } }, routes: {} };
  expect(interpolate(from, to, 0).frame.a).toEqual(from.frame.a);
  expect(interpolate(from, to, 1)).toEqual(to);
  expect(interpolate(from, to, 0.5).frame.a).toEqual({ x: 50, y: 25, width: 284, height: 208 });
  expect(interpolate(from, to, 0.5).frame.n).toEqual(to.frame.n);
});

describe('chooseAnchor', () => {
  const prev: Frame = { a: { x: 0, y: 0, width: 1, height: 1 }, b: { x: 0, y: 0, width: 1, height: 1 }, r: { x: 0, y: 0, width: 1, height: 1 } };
  it.each([
    ['the card just toggled', 'b', ['a'], 'b'],
    ['the first open card when nothing was toggled', undefined, ['a', 'b'], 'a'],
    ['the root when nothing is open', undefined, [], 'r'],
    ['the first open card on screen', 'zz', ['zz', 'b'], 'b'],
  ] as const)('%s', (_, toggled, open, want) => {
    expect(chooseAnchor(toggled, undefined, open, 'r', prev, prev)).toBe(want);
  });
  it('nothing on the first layout', () => expect(chooseAnchor(undefined, undefined, [], 'r', {}, prev)).toBeUndefined());
  it.each([
    ['the next open card when the first has gone', undefined, ['a', 'b'], 'b'],
    ['the first open card left when the one toggled has gone', 'a', ['a', 'b'], 'b'],
    ['the root when the only open card has gone', undefined, ['a'], 'r'],
  ] as const)('%s', (_, toggled, open, want) => {
    expect(chooseAnchor(toggled, undefined, open, 'r', prev, { b: prev.b!, r: prev.r! })).toBe(want);
  });
  it.each([
    ['the card just toggled before the selected one', 'a', 'b', ['a'], prev, 'a'],
    ['the selected card before the first open one', undefined, 'b', ['a'], prev, 'b'],
    ['the first open card when the selected one has gone', undefined, 'b', ['a'], { a: prev.a!, r: prev.r! }, 'a'],
  ] as const)('%s', (_, toggled, selected, open, next, want) => {
    expect(chooseAnchor(toggled, selected, open, 'r', prev, next)).toBe(want);
  });
});
