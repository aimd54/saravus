// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useRef, useState } from 'react';
import type { Role } from '../api/types';
import { easeIn, easeOut } from '../motion/easing';
import { CARD, UNFOLDED, type Sizes } from './geometry';
import { anchor, chooseAnchor, interpolate, type Layout, type LayoutEngine } from './layout';
import { aroundCards } from './routes';

/** --sv-dur-unfold and --sv-dur-fold, which palette.test.ts holds equal. */
export const UNFOLD_MS = 220;
export const FOLD_MS = 180;

/** What the layout places: the cards of a journey, those with sizes of their
 *  own among them, and the lines between them. */
export interface Placeable {
  root: string;
  hops: readonly { id: string; role: Role; sizes?: Sizes }[];
  edges: readonly { id: string; from: string; to: string }[];
}

const EMPTY: Layout = { frame: {}, routes: {} };

export type Phase = 'pending' | 'tweening' | 'idle';

/** Lays out the journey and tweens between layouts. The layout runs again
 *  only when the journey's cards or edges change or a card changes size,
 *  never for a state change, so live updates leave every card in place. */
export function useLayout(journey: Placeable | undefined, open: readonly string[], toggled: string | undefined, paused: boolean, engine: LayoutEngine, selected?: string) {
  const [layout, setLayout] = useState(EMPTY);
  const [phase, setPhase] = useState<Phase>('pending');
  const [failure, setFailure] = useState<string>();
  const shown = useRef(EMPTY);
  // The open cards of the layout on screen. toggled names the card a
  // person last opened or folded, and stays set afterwards, so it counts
  // only on the run that change causes; any other run, such as a live
  // update adding a hop, keeps the first open card still instead.
  const shownOpen = useRef<string | undefined>(undefined);
  const isOpen = new Set(open);
  const nodes = (journey?.hops ?? []).map(({ id, sizes: { closed, open: unfolded } = { closed: CARD, open: UNFOLDED } }) =>
    ({ id, ...(isOpen.has(id) ? unfolded : closed) }));
  const structure = journey ? nodes.map((n) => `${n.id} ${n.height}`).join('|') + '#' + journey.edges.map((e) => e.id).join('|') : '';
  const openKey = open.join(',');

  useEffect(() => {
    if (!journey) return;
    let cancelled = false;
    let raf = 0;
    const toggledNow = shownOpen.current !== undefined && shownOpen.current !== openKey ? toggled : undefined;
    void engine(nodes, journey.edges).then((laid) => {
      if (cancelled) return;
      setFailure(undefined);
      const placed = aroundCards(laid, journey.hops, journey.edges);
      const prev = shown.current;
      const shownCount = shownOpen.current?.split(',').filter(Boolean).length ?? 0;
      shownOpen.current = openKey;
      const a = chooseAnchor(toggledNow, selected, open, journey.root, prev.frame, placed.frame);
      const target = a ? anchor(prev.frame, placed, a) : placed;
      const opening = toggledNow !== undefined && open.length > shownCount;
      const ms = paused || Object.keys(prev.frame).length === 0 ? 0 : opening ? UNFOLD_MS : FOLD_MS;
      if (ms === 0) {
        shown.current = target;
        setLayout(target);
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
        setLayout(f);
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

  return { ...layout, phase, failure };
}
