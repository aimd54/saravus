// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';
import type { Journey } from '../api/types';
import { easeIn, easeOut } from '../motion/easing';
import { CARD, UNFOLDED } from './geometry';
import { anchor, chooseAnchor, interpolate, type Frame, type LayoutEngine } from './layout';

/** --sv-dur-unfold and --sv-dur-fold, which palette.test.ts holds equal. */
export const UNFOLD_MS = 220;
export const FOLD_MS = 180;

export type Phase = 'pending' | 'tweening' | 'idle';

/** Lays out the journey and tweens between layouts. The layout runs again
 *  only when the journey's hops or edges change or a card unfolds or folds,
 *  never for a state change, so live updates leave every card in place. */
export function useLayout(journey: Journey | undefined, open: readonly string[], toggled: string | undefined, paused: boolean, engine: LayoutEngine, selected?: string) {
  const [frame, setFrame] = useState<Frame>({});
  const [phase, setPhase] = useState<Phase>('pending');
  const [failure, setFailure] = useState<string>();
  const shown = useRef<Frame>({});
  // The open cards of the layout on screen. toggled names the card a
  // person last opened or folded, and stays set afterwards, so it counts
  // only on the run that change causes; any other run, such as a live
  // update adding a hop, keeps the first open card still instead.
  const shownOpen = useRef<string | undefined>(undefined);
  const structure = journey ? journey.hops.map((h) => h.id).join('|') + '#' + journey.edges.map((e) => e.id).join('|') : '';
  const openKey = open.join(',');

  useEffect(() => {
    if (!journey) return;
    let cancelled = false;
    let raf = 0;
    const isOpen = new Set(open);
    const toggledNow = shownOpen.current !== undefined && shownOpen.current !== openKey ? toggled : undefined;
    void engine(journey.hops.map((h) => ({ id: h.id, ...(isOpen.has(h.id) ? UNFOLDED : CARD) })), journey.edges).then((placed) => {
      if (cancelled) return;
      setFailure(undefined);
      const prev = shown.current;
      shownOpen.current = openKey;
      const a = chooseAnchor(toggledNow, selected, open, journey.root, prev, placed);
      const target = a ? anchor(prev, placed, a) : placed;
      const opening = toggledNow !== undefined && isOpen.has(toggledNow);
      const ms = paused || Object.keys(prev).length === 0 ? 0 : opening ? UNFOLD_MS : FOLD_MS;
      if (ms === 0) {
        shown.current = target;
        setFrame(target);
        setPhase('idle');
        return;
      }
      const ease = opening ? easeOut : easeIn;
      const t0 = performance.now();
      setPhase('tweening');
      const step = (now: number) => {
        const p = Math.min(1, (now - t0) / ms);
        const f = interpolate(prev, target, ease(p));
        shown.current = f;
        setFrame(f);
        if (p < 1) raf = requestAnimationFrame(step);
        else setPhase('idle');
      };
      raf = requestAnimationFrame(step);
    }, (e: unknown) => {
      if (cancelled) return;
      setFailure(e instanceof Error ? e.message : String(e));
      setPhase('idle');
    });
    return () => {
      cancelled = true;
      cancelAnimationFrame(raf);
    };
    // The layout follows the journey's structure and the open cards only;
    // journey, toggled, paused, engine and selected are read as they are at
    // that time.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [structure, openKey]);

  return { frame, phase, failure };
}
