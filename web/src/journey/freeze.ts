// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Hop, Journey } from '../api/types';
import { throughOf } from '../graph/label';

/** What a journey calls a hop. A box goes by its side and team, since the
 *  server gives it another ID when it restarts. */
const keyOf = (h: Hop) => (h.box ? `box ${throughOf(h)}` : h.id);

/** The ends of each edge, by what the journey calls its hops. */
function edgeKeys(j: Journey): string[] {
  const keys = new Map(j.hops.map((h) => [h.id, keyOf(h)]));
  return j.edges.map((e) => `${keys.get(e.from)}\n${keys.get(e.to)}`);
}

/** The parts of a card that a hop has. Risk is not among them: it names only
 *  a hop of the journey. */
function partsOf(h: Hop): string[] {
  const d = h.detail;
  return Object.entries({
    figure: h.figure, evidence: h.evidence.length, detail: d, runs: d?.runs.length, cadence: d?.cadence,
    numbers: d?.numbers.length, links: d?.links.length, continues: h.box?.continues,
  }).flatMap(([part, has]) => (has ? [part] : []));
}

/** Whether a read that held had an answer to is refused now. */
function refusedSince(held: Hop, now: Hop): boolean {
  const [was, is] = [held.detail, now.detail];
  if (is?.noAnswer?.some((n) => n.refused && !was?.noAnswer?.some((w) => w.from === n.from))) return true;
  // Two numbers of a card may have one label.
  const refused = (d: Hop['detail'], label: string) => d?.numbers.filter((n) => n.refused && n.label === label).length ?? 0;
  return was?.numbers.some((n) => !n.refused && !n.failed && refused(is, n.label) > refused(was, n.label)) ?? false;
}

/** Whether a card of held shows something that now has no more. A value may
 *  change; a part of the card, or the name of a hop, may not go, but for a
 *  figure whose read failed without being refused. */
function lacks(held: Hop, now: Hop): boolean {
  const has = new Set(partsOf(now));
  const without = (was: readonly string[] = [], is: readonly string[] = []) => was.some((n) => !is.includes(n));
  return held.name !== now.name || held.team !== now.team
    || partsOf(held).some((part) => !has.has(part) && !(part === 'figure' && now.detail?.noAnswer?.some((n) => !n.refused)))
    || without(held.detail?.inputs, now.detail?.inputs) || without(held.detail?.outputs, now.detail?.outputs)
    || (held.beyond?.upstream ?? 0) > (now.beyond?.upstream ?? 0) || (held.beyond?.downstream ?? 0) > (now.beyond?.downstream ?? 0)
    // A hop that recovers has no reason any more.
    || (!!held.detail?.reason && !now.detail?.reason && held.state === now.state);
}

/** What the journey held on screen shows and the latest one does not have:
 *  a hop, a value whose read is refused now, or another part. */
export function missingFrom(held: Journey, latest: Journey): 'hop' | 'refused' | 'part' | undefined {
  const now = new Map(latest.hops.map((h) => [keyOf(h), h]));
  if (held.hops.some((h) => !h.box && !now.has(keyOf(h)))) return 'hop';
  if (held.hops.some((h) => now.has(keyOf(h)) && refusedSince(h, now.get(keyOf(h))!))) return 'refused';
  if (held.hops.some((h) => !now.has(keyOf(h)) || lacks(h, now.get(keyOf(h))!))) return 'part';
  const edges = new Set(edgeKeys(latest));
  return edgeKeys(held).some((e) => !edges.has(e)) ? 'part' : undefined;
}

/** Whether two journeys say the same, whenever each was observed. */
export function sameContent(a: Journey, b: Journey): boolean {
  const content = (j: Journey) => {
    const ends = edgeKeys(j);
    return JSON.stringify([j.hops.map((h) => ({ ...h, id: keyOf(h) })), j.edges.map((e, i) => [ends[i], e.flow])]);
  };
  return content(a) === content(b);
}
