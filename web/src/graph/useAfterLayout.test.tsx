// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Frame } from './layout';
import { useAfterLayout } from './useAfterLayout';

const BOX = { x: 0, y: 0, width: 10, height: 10 };

beforeEach(() => { vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] }); });
afterEach(() => { vi.useRealTimers(); });

function asked() {
  const then = vi.fn();
  const hook = renderHook(({ frame }: { frame: Frame }) => useAfterLayout(frame, 'idle'), { initialProps: { frame: {} } });
  hook.result.current({ ready: (f) => f.a, then });
  hook.rerender({ frame: { a: BOX } });
  return { then, hook };
}

it('runs once the frame is ready, though another frame follows at once', () => {
  const { then, hook } = asked();
  expect(then).not.toHaveBeenCalled();
  hook.rerender({ frame: { a: BOX, b: BOX } });
  act(() => { vi.advanceTimersToNextFrame(); });
  act(() => { vi.advanceTimersToNextFrame(); });
  expect(then).toHaveBeenCalledExactlyOnceWith(BOX);
});

it('does nothing once the canvas has left the page', () => {
  const { then, hook } = asked();
  hook.unmount();
  vi.advanceTimersToNextFrame();
  expect(then).not.toHaveBeenCalled();
});
