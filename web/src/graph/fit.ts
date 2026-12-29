// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { createContext, useContext, useEffect, useMemo, useState } from 'react';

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

/** The longest start of text that measures within max with an ellipsis. */
function fitStart(text: string, max: number, measure: (s: string) => number): string {
  if (measure(text) <= max) return text;
  let end = text.length - 1;
  while (end > 1 && measure(text.slice(0, end) + '…') > max) end--;
  return text.slice(0, end) + '…';
}

/** fitMiddle, unless others come out the same: their common start is then
 *  left out, back to the last separator, so that each shows where it differs
 *  (…append_da…_revenue, …create_ta…_revenue). */
export function fitAmong(text: string, max: number, measure: (s: string) => number, others: readonly string[]): string {
  const short = fitMiddle(text, max, measure);
  if (short === text) return text;
  const [head, tail] = short.split('…') as [string, string];
  const alike = others.filter((o) => o !== text && o.startsWith(head) && o.endsWith(tail) && fitMiddle(o, max, measure) === short);
  if (alike.length === 0) return short;
  const same = [text, ...new Set(alike)];
  let common = 0;
  while (common < text.length && same.every((s) => s[common] === text[common])) common++;
  const word = text.slice(0, common).search(/[^./_-]*$/);
  for (const from of [word, common]) {
    for (const shorten of [fitMiddle, fitStart]) {
      const forms = same.map((s) => shorten('…' + s.slice(from), max, measure));
      if (new Set(forms).size === forms.length) return forms[0]!;
    }
  }
  return short;
}

/** The names of the journey a card is drawn in. */
export const Names = createContext<readonly string[]>([]);

const NAME_FONT = '600 13px "Atkinson Hyperlegible Next"';

/** A name fitter for card names, told apart from the others of Names, measured in the card's own font once it
 *  has loaded; without a 2D context (tests) it estimates from length. */
export function useNameFit(): (text: string, max: number) => string {
  const [ready, setReady] = useState(() => typeof document === 'undefined' || !document.fonts || document.fonts.status === 'loaded');
  useEffect(() => {
    if (ready || !document.fonts) return;
    let live = true;
    void document.fonts.ready.then(() => live && setReady(true));
    return () => { live = false; };
  }, [ready]);
  const names = useContext(Names);
  // ready is passed so names are measured again once the font loads.
  return useMemo(() => makeNameFit(ready, names), [ready, names]);
}

function makeNameFit(fontReady: boolean, names: readonly string[]): (text: string, max: number) => string {
  const ctx = document.createElement('canvas').getContext('2d');
  const measure = ctx
    ? (s: string) => { ctx.font = NAME_FONT; return ctx.measureText(s).width; }
    : (s: string) => s.length * 7.4;
  const cache = new Map<string, string>();
  return (text: string, max: number) => {
    const key = `${fontReady}:${max}:${text}`;
    let v = cache.get(key);
    if (v === undefined) { v = fitAmong(text, max, measure, names); cache.set(key, v); }
    return v;
  };
}
