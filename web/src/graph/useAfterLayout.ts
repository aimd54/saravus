// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useRef } from 'react';
import type { Box, Frame } from './layout';
import type { Phase } from './useLayout';

/** What a toggle does once its layout is on screen: ready gives the card it
 *  waits for, as soon as the frame is the one meant. */
export interface After { ready(f: Frame): Box | false | undefined; then(b: Box): void }

/** Returns what to call as a card is toggled. What it is given runs once,
 *  when the frame that is ready for it is still; a later toggle replaces it,
 *  and leaving the page drops it. */
export function useAfterLayout(frame: Frame, phase: Phase): (what: After | undefined) => void {
  const waiting = useRef<After>(undefined);
  const next = useRef(0);
  useEffect(() => {
    const what = waiting.current;
    const box = phase === 'idle' && what?.ready(frame);
    if (!what || !box) return;
    waiting.current = undefined;
    // React Flow takes the nodes into its store in an effect of its own.
    next.current = requestAnimationFrame(() => what.then(box));
  }, [frame, phase]);
  useEffect(() => () => cancelAnimationFrame(next.current), []);
  return (what) => { waiting.current = what; };
}
