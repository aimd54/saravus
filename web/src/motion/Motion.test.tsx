// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { act, renderHook } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, expect, it, vi } from 'vitest';
import { MotionProvider, useMotion } from './Motion';

const wrapper = ({ children }: { children: ReactNode }) => <MotionProvider>{children}</MotionProvider>;

afterEach(() => vi.unstubAllGlobals());

it('starts on, and toggles the page', () => {
  const { result } = renderHook(useMotion, { wrapper });
  expect(result.current.paused).toBe(false);
  expect(document.documentElement.dataset.motion).toBe('on');
  act(() => result.current.toggle());
  expect(result.current.paused).toBe(true);
  expect(document.documentElement.dataset.motion).toBe('paused');
});

it('starts paused when reduced motion is preferred', () => {
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: q === '(prefers-reduced-motion: reduce)', addEventListener() {}, removeEventListener() {} }));
  const { result } = renderHook(useMotion, { wrapper });
  expect(result.current.paused).toBe(true);
  expect(document.documentElement.dataset.motion).toBe('paused');
});
