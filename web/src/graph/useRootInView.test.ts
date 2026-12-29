// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { renderHook } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { CARD, UNFOLDED } from './geometry';
import type { Box, Frame } from './layout';
import type { View } from './pan';
import type { Phase } from './useLayout';
import { useRootInView } from './useRootInView';

// A canvas 1000 by 600; the margin is 16 pixels. The job unfolds in place
// at x 300 and the root, the dashboard, is pushed right.
const canvas = { current: { clientWidth: 1000, clientHeight: 600 } as HTMLElement };
const at = (x: number, y: number, size: { width: number; height: number }): Box => ({ x, y, ...size });
const folded = (rootX: number): Frame => ({ job: at(300, 268, CARD), root: at(rootX, 268, CARD) });
const unfolded = (rootX: number): Frame => ({ job: at(300, 76, UNFOLDED), root: at(rootX, 268, CARD) });

function setup(start: View = { x: 0, y: 0, zoom: 1 }) {
  let view = start;
  const flow = {
    getViewport: () => view,
    setViewport: vi.fn((v: View) => { view = v; }),
  };
  const hook = renderHook(
    (p: { frame: Frame; phase: Phase; paused: boolean }) => useRootInView(p.frame, p.phase, 'root', flow, p.paused, canvas),
    { initialProps: { frame: folded(700), phase: 'idle' as Phase, paused: true } },
  );
  return { flow, ...hook };
}

describe('useRootInView', () => {
  it('pans by the overflow once the unfolded frame is still, at once while paused', () => {
    const { flow, result, rerender } = setup();
    result.current('job');
    rerender({ frame: unfolded(700), phase: 'tweening', paused: true });
    rerender({ frame: unfolded(900), phase: 'tweening', paused: true });
    expect(flow.setViewport).not.toHaveBeenCalled();
    rerender({ frame: unfolded(900), phase: 'idle', paused: true });
    expect(flow.setViewport.mock.calls).toEqual([[{ x: -64, y: 0, zoom: 1 }, { duration: 0 }]]);
  });

  it('animates the pan while motion runs', () => {
    const { flow, result, rerender } = setup();
    rerender({ frame: folded(700), phase: 'idle', paused: false });
    result.current('job');
    rerender({ frame: unfolded(900), phase: 'idle', paused: false });
    expect(flow.setViewport.mock.calls).toEqual([[{ x: -64, y: 0, zoom: 1 }, { duration: 300 }]]);
  });

  it('waits for the card to be drawn unfolded', () => {
    const { flow, result, rerender } = setup();
    result.current('job');
    rerender({ frame: { ...folded(900) }, phase: 'idle', paused: true });
    expect(flow.setViewport).not.toHaveBeenCalled();
    rerender({ frame: unfolded(900), phase: 'idle', paused: true });
    expect(flow.setViewport).toHaveBeenCalledTimes(1);
  });

  it('keeps the opened card in view before the root', () => {
    const { flow, result, rerender } = setup();
    result.current('job');
    rerender({ frame: unfolded(1500), phase: 'idle', paused: true });
    // The job's left edge stops at the margin: 16 - 300.
    expect(flow.setViewport.mock.calls).toEqual([[{ x: -284, y: 0, zoom: 1 }, { duration: 0 }]]);
  });

  it('leaves the view alone when the root stays in view', () => {
    // The root sits left of the job, which unfolds past the canvas's
    // bottom edge; nothing pans for the card alone.
    const { flow, result, rerender } = setup();
    const frame = (job: Box): Frame => ({ job, root: at(100, 100, CARD) });
    rerender({ frame: frame(at(300, 300, CARD)), phase: 'idle', paused: true });
    result.current('job');
    rerender({ frame: frame(at(300, 300, UNFOLDED)), phase: 'idle', paused: true });
    expect(flow.setViewport).not.toHaveBeenCalled();
  });

  it('leaves the view alone when the root was already out of view', () => {
    // The root starts at screen x 0, inside the margin's edge, and ends past
    // the canvas's right edge.
    const { flow, result, rerender } = setup({ x: -700, y: 0, zoom: 1 });
    result.current('job');
    rerender({ frame: unfolded(1800), phase: 'idle', paused: true });
    expect(flow.setViewport).not.toHaveBeenCalled();
  });

  it('pans once per opening, not again on later frames', () => {
    const { flow, result, rerender } = setup();
    result.current('job');
    rerender({ frame: unfolded(900), phase: 'idle', paused: true });
    expect(flow.setViewport).toHaveBeenCalledTimes(1);
    // A later layout, as after a live update, with the root pushed further.
    rerender({ frame: unfolded(1100), phase: 'idle', paused: true });
    expect(flow.setViewport).toHaveBeenCalledTimes(1);
  });

  it('forgets an opening when the card folds first', () => {
    const { flow, result, rerender } = setup();
    result.current('job');
    result.current(undefined);
    rerender({ frame: unfolded(900), phase: 'idle', paused: true });
    expect(flow.setViewport).not.toHaveBeenCalled();
  });
});
