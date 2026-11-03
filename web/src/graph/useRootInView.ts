// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, type RefObject } from 'react';
import { UNFOLDED } from './geometry';
import type { Frame } from './layout';
import { inView, panToShow, type View } from './pan';
import type { Phase } from './useLayout';

/** The part of React Flow's instance the pan uses. */
export interface Viewport {
  getViewport(): View;
  setViewport(v: View, o: { duration: number }): unknown;
}

const sizeOf = (el: HTMLElement | null) => ({ width: el?.clientWidth ?? 0, height: el?.clientHeight ?? 0 });

/** Keeps the journey's root in view when a card unfolds. Unfolding moves
 *  the cards past the open one, and can push the root, the thing the
 *  journey was opened for, off the canvas. Once the frame with the card
 *  unfolded is on screen and still, the view pans by the least that brings
 *  the root back, never pushing the opened card out, and only if the root
 *  was in view when the card was opened. It pans once per opening.
 *
 *  Returns what to call as a card is toggled: the card's id when it opens,
 *  undefined when it folds. */
export function useRootInView(frame: Frame, phase: Phase, root: string, flow: Viewport, paused: boolean, canvas: RefObject<HTMLElement | null>) {
  const opened = useRef<{ id: string; rootInView: boolean } | undefined>(undefined);
  useEffect(() => {
    const o = opened.current;
    const card = o && frame[o.id];
    // Wait for the frame that has the card unfolded, after any tween.
    if (!o || phase !== 'idle' || !card || card.width !== UNFOLDED.width) return;
    opened.current = undefined;
    const box = frame[root];
    if (!o.rootInView || !box) return;
    const view = flow.getViewport();
    const size = sizeOf(canvas.current);
    if (inView(box, view, size)) return;
    void flow.setViewport(panToShow(box, card, view, size), { duration: paused ? 0 : 300 });
  }, [frame, phase, root, flow, paused, canvas]);

  return (id: string | undefined) => {
    const box = frame[root];
    opened.current = id === undefined ? undefined : { id, rootInView: !!box && inView(box, flow.getViewport(), sizeOf(canvas.current)) };
  };
}
