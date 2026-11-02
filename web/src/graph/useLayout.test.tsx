// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Hop, Journey } from '../api/types';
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
  return f;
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

  it.each([
    ['unfolding', [], ['a'], UNFOLD_MS],
    ['folding', ['a'], [], FOLD_MS],
  ] as const)('tweens %s from the frame on screen, in its duration', async (_, from, to, ms) => {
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
    step(clock + ms - 1);
    expect(result.current.phase).toBe('tweening');
    step(clock + ms);
    expect(result.current.phase).toBe('idle');
    expect(result.current.frame.a!.height).toBe(to.length ? UNFOLDED.height : CARD.height);
    expect(leftMiddle(result.current.frame.a!)).toEqual(leftMiddle(shown.a!));
  });
});
