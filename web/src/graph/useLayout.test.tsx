// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Hop, Journey } from '../api/types';
import { easeIn, easeOut } from '../motion/easing';
import { CARD, UNFOLDED } from './geometry';
import type { Box, Frame, LayoutEngine } from './layout';
import { FOLD_MS, UNFOLD_MS, useLayout } from './useLayout';

const hop = (id: string): Hop => ({ id, role: 'dataset', kind: 'table', kindLabel: 'T', name: id, team: 't', state: 'ok', evidence: [] });
const journey = (ids: string[]): Journey => ({ root: 'r', direction: 'upstream', depth: 3, observedAt: new Date(0), hops: ids.map(hop), edges: [] });

// Stacks the hops top to bottom in order, 64 pixels apart, so a hop added
// above a card or a card above it unfolding moves it down.
const engine: LayoutEngine = async (nodes) => {
  let y = 0;
  const f: Frame = {};
  for (const n of nodes) {
    f[n.id] = { x: 0, y, width: n.width, height: n.height };
    y += n.height + 64;
  }
  return { frame: f, routes: {} };
};

const leftMiddle = (b: Box) => ({ x: b.x, y: b.y + b.height / 2 });

interface Props { j: Journey; open: string[]; toggled?: string; paused?: boolean }
const layout = (initialProps: Props) =>
  renderHook((p: Props) => useLayout(p.j, p.open, p.toggled, p.paused ?? true, engine), { initialProps });

afterEach(() => vi.restoreAllMocks());

describe('useLayout', () => {
  it('keeps the card just unfolded where it was', async () => {
    const j = journey(['r', 'a', 'b']);
    const { result, rerender } = layout({ j, open: [] });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    const before = leftMiddle(result.current.frame.a!);
    rerender({ j, open: ['a'], toggled: 'a' });
    await waitFor(() => expect(result.current.frame.a!.height).toBe(UNFOLDED.height));
    expect(leftMiddle(result.current.frame.a!)).toEqual(before);
  });

  it('keeps the open card still when a live update adds a hop after another card was folded', async () => {
    const j = journey(['r', 'a', 'b']);
    const { result, rerender } = layout({ j, open: ['a', 'b'], toggled: 'b' });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    rerender({ j, open: ['a'], toggled: 'b' });
    await waitFor(() => expect(result.current.frame.b!.height).toBe(CARD.height));
    const before = leftMiddle(result.current.frame.a!);
    // toggled still names b, which a person folded before the update.
    rerender({ j: journey(['r', 'a', 'n', 'b']), open: ['a'], toggled: 'b' });
    await waitFor(() => expect(result.current.frame.n).toBeDefined());
    expect(leftMiddle(result.current.frame.a!)).toEqual(before);
  });

  it('keeps the selected card still when a live update adds a hop, before the first open one', async () => {
    const at = (ids: string[], selected?: string) => ({ j: journey(ids), open: ['a'], selected });
    const { result, rerender } = renderHook((p: { j: Journey; open: string[]; selected?: string }) =>
      useLayout(p.j, p.open, undefined, true, engine, p.selected), { initialProps: at(['r', 'a', 'b']) });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    const before = leftMiddle(result.current.frame.b!);
    rerender(at(['r', 'a', 'n', 'b'], 'b'));
    await waitFor(() => expect(result.current.frame.n).toBeDefined());
    expect(leftMiddle(result.current.frame.b!)).toEqual(before);
  });

  it.each([
    ['the other open card', ['a', 'b'], 'b'],
    ['the root', ['a'], 'r'],
  ] as const)('keeps %s still when a live update removes the first open card', async (_, open, still) => {
    const { result, rerender } = layout({ j: journey(['a', 'b', 'c', 'r']), open: [...open] });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    const before = leftMiddle(result.current.frame[still]!);
    rerender({ j: journey(['b', 'c', 'r']), open: [...open] });
    await waitFor(() => expect(result.current.frame.a).toBeUndefined());
    expect(leftMiddle(result.current.frame[still]!)).toEqual(before);
  });

  it.each([
    ['unfolding', [], ['a'], UNFOLD_MS, easeOut],
    ['folding', ['a'], [], FOLD_MS, easeIn],
  ] as const)('tweens %s from the frame on screen, in its duration and easing', async (_, from, to, ms, ease) => {
    const frames: FrameRequestCallback[] = [];
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => frames.push(cb));
    vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {});
    const clock = 1000;
    vi.spyOn(performance, 'now').mockImplementation(() => clock);
    const j = journey(['r', 'a', 'b']);
    const { result, rerender } = layout({ j, open: [...from], paused: false });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    const shown = result.current.frame;
    rerender({ j, open: [...to], toggled: 'a', paused: false });
    await waitFor(() => expect(result.current.phase).toBe('tweening'));
    const step = (now: number) => act(() => frames.shift()!(now));
    step(clock);
    expect(result.current.frame.a).toEqual(shown.a);
    expect(result.current.frame.b).toEqual(shown.b);
    const end = to.length ? UNFOLDED.height : CARD.height;
    step(clock + ms / 2);
    expect(result.current.frame.a!.height).toBeCloseTo(shown.a!.height + (end - shown.a!.height) * ease(0.5), 3);
    step(clock + ms - 1);
    expect(result.current.phase).toBe('tweening');
    step(clock + ms);
    expect(result.current.phase).toBe('idle');
    expect(result.current.frame.a!.height).toBe(to.length ? UNFOLDED.height : CARD.height);
    expect(leftMiddle(result.current.frame.a!)).toEqual(leftMiddle(shown.a!));
  });
});

describe('useLayout, when a layout fails', () => {
  it('keeps the frame on screen, settles, and clears on the next good layout', async () => {
    let fail = false;
    const flaky: LayoutEngine = (nodes, edges) => (fail ? Promise.reject(new Error('no answer')) : engine(nodes, edges));
    const j = journey(['r', 'a']);
    const { result, rerender } = renderHook((p: Props) => useLayout(p.j, p.open, p.toggled, false, flaky), { initialProps: { j, open: [] } as Props });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    const shown = result.current.frame;
    fail = true;
    rerender({ j, open: ['a'], toggled: 'a' });
    await waitFor(() => expect(result.current.failure).toBe('no answer'));
    expect(result.current.phase).toBe('idle');
    expect(result.current.frame).toEqual(shown);
    fail = false;
    rerender({ j, open: [] });
    await waitFor(() => expect(result.current.failure).toBeUndefined());
  });
});

describe('useLayout, when a layout fails during a tween', () => {
  it('does not stay tweening', async () => {
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(() => 1);
    vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {});
    let fail = false;
    const flaky: LayoutEngine = (nodes, edges) => (fail ? Promise.reject(new Error('no answer')) : engine(nodes, edges));
    const j = journey(['r', 'a']);
    const { result, rerender } = renderHook((p: Props) => useLayout(p.j, p.open, p.toggled, false, flaky), { initialProps: { j, open: [] } as Props });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    rerender({ j, open: ['a'], toggled: 'a' });
    await waitFor(() => expect(result.current.phase).toBe('tweening'));
    fail = true;
    rerender({ j, open: [], toggled: 'a' });
    await waitFor(() => expect(result.current.failure).toBe('no answer'));
    expect(result.current.phase).toBe('idle');
  });
});

describe('useLayout, when a live update meets a toggle', () => {
  it('keeps the card just unfolded where it was, though the update cancels its layout', async () => {
    // An engine whose layouts land only when released, so the update
    // arrives while the unfold's layout is still running.
    const held: (() => void)[] = [];
    let hold = false;
    const slow: LayoutEngine = (nodes, edges) => {
      const f = engine(nodes, edges);
      return hold ? new Promise((done) => held.push(() => done(f))) : f;
    };
    const j = journey(['r', 'a', 'b']);
    const { result, rerender } = renderHook((p: Props) => useLayout(p.j, p.open, p.toggled, true, slow), { initialProps: { j, open: ['a'] } as Props });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    const before = leftMiddle(result.current.frame.b!);
    hold = true;
    rerender({ j, open: ['a', 'b'], toggled: 'b' });
    rerender({ j: journey(['r', 'a', 'b', 'z']), open: ['a', 'b'], toggled: 'b' });
    await act(async () => { while (held.length) held.shift()!(); });
    await waitFor(() => expect(result.current.frame.z).toBeDefined());
    expect(result.current.frame.b!.height).toBe(UNFOLDED.height);
    expect(leftMiddle(result.current.frame.b!)).toEqual(before);
  });

  it('moves the cards at the fold’s pace, not the unfold’s, once the unfold is done', async () => {
    const frames: FrameRequestCallback[] = [];
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => frames.push(cb));
    vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {});
    vi.spyOn(performance, 'now').mockImplementation(() => 1000);
    const j = journey(['r', 'a', 'b']);
    const { result, rerender } = layout({ j, open: [], paused: false });
    await waitFor(() => expect(result.current.phase).toBe('idle'));
    rerender({ j, open: ['a'], toggled: 'a', paused: false });
    await waitFor(() => expect(result.current.phase).toBe('tweening'));
    while (frames.length) act(() => frames.shift()!(1000 + UNFOLD_MS));
    expect(result.current.phase).toBe('idle');
    // toggled still names a, which the update did not open.
    rerender({ j: journey(['r', 'n', 'a', 'b']), open: ['a'], toggled: 'a', paused: false });
    await waitFor(() => expect(result.current.phase).toBe('tweening'));
    act(() => frames.shift()!(1000));
    act(() => frames.shift()!(1000 + FOLD_MS - 1));
    expect(result.current.phase).toBe('tweening');
    act(() => frames.shift()!(1000 + FOLD_MS));
    expect(result.current.phase).toBe('idle');
  });
});
