// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';

interface Motion { paused: boolean; toggle(): void }

const MotionContext = createContext<Motion>({ paused: false, toggle() {} });

/** The "motion" button's state, as WCAG 2.2.2 requires for anything that
 *  moves for more than five seconds; prefers-reduced-motion sets its
 *  default. It pauses movement only: data keeps updating. */
export function MotionProvider({ children }: { children: ReactNode }) {
  const [paused, setPaused] = useState(() => matchMedia('(prefers-reduced-motion: reduce)').matches);
  useEffect(() => {
    document.documentElement.dataset.motion = paused ? 'paused' : 'on';
  }, [paused]);
  const value = useMemo(() => ({ paused, toggle: () => setPaused((p) => !p) }), [paused]);
  return <MotionContext value={value}>{children}</MotionContext>;
}

export const useMotion = () => useContext(MotionContext);
