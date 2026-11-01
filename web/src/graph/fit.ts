// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useMemo, useState } from 'react';

/** The longest middle-shortened form of text that measures within max:
 *  names are identifiers whose ends matter most (sales.ev…_raw). */
export function fitMiddle(text: string, max: number, measure: (s: string) => number): string {
  if (measure(text) <= max) return text;
  let lo = 0;
  let hi = text.length - 1;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    if (measure(cut(text, mid)) <= max) lo = mid;
    else hi = mid - 1;
  }
  return cut(text, lo);
}

function cut(text: string, keep: number) {
  const head = Math.ceil(keep / 2);
  const tail = keep - head;
  return text.slice(0, head) + '…' + (tail > 0 ? text.slice(text.length - tail) : '');
}

const NAME_FONT = '600 13px "Atkinson Hyperlegible Next"';

/** A name fitter for card names, measured in the card's own font once it
 *  has loaded; without a 2D context (tests) it estimates from length. */
export function useNameFit(): (text: string, max: number) => string {
  const [ready, setReady] = useState(() => typeof document === 'undefined' || !document.fonts || document.fonts.status === 'loaded');
  useEffect(() => {
    if (ready || !document.fonts) return;
    let live = true;
    void document.fonts.ready.then(() => live && setReady(true));
    return () => { live = false; };
  }, [ready]);
  // ready is passed so names are measured again once the font loads.
  return useMemo(() => makeNameFit(ready), [ready]);
}

function makeNameFit(fontReady: boolean): (text: string, max: number) => string {
  const ctx = document.createElement('canvas').getContext('2d');
  const measure = ctx
    ? (s: string) => { ctx.font = NAME_FONT; return ctx.measureText(s).width; }
    : (s: string) => s.length * 7.4;
  const cache = new Map<string, string>();
  return (text: string, max: number) => {
    const key = `${fontReady}:${max}:${text}`;
    let v = cache.get(key);
    if (v === undefined) { v = fitMiddle(text, max, measure); cache.set(key, v); }
    return v;
  };
}
