// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Edge, Hop } from '../api/types';

/** The team of a dataset no ownership pattern names. */
export const UNOWNED = 'unowned';

export const CARD_HELP = 'Press Enter to unfold or fold this card.';
export const GROUP_HELP = 'Press Enter to show them.';
export const MEMBER_HELP = 'Press Enter to unfold or fold its card, beside the group.';
export const BOX_HELP = 'The hops of this part are not shown, and it does not unfold.';
export const BOX_GOES_ON = `The path goes on through this part. ${BOX_HELP} Its button shows or hides the next hops one may see.`;

/** What a screen reader calls a hop. A box says whose it is, no more. */
export function hopLabel(hop: Hop, unfolded: boolean): string {
  if (hop.role === 'collapsed') return hop.team === UNOWNED ? 'a part no team owns' : `${hop.team}, another team's part`;
  return `${hop.kindLabel.toLowerCase()} ${hop.name}, ${hop.state}${hop.atRisk ? ', at risk' : ''}${unfolded ? ', unfolded' : ''}`;
}

const end = (h: Hop) => {
  if (h.role !== 'collapsed') return h.name;
  return h.team === UNOWNED ? 'a part no team owns' : `${h.team}'s part`;
};

/** What the address calls a box; empty for any other hop. */
export const throughOf = (h: Hop) => (h.box ? `${h.box.side}:${h.team}` : '');

/** The hops the journey draws past a box, which only an opened one has: those
 *  its edges join on the side away from the root. */
export const shownBy = (box: Hop, edges: readonly Edge[]) => (box.box?.side === 'upstream'
  ? edges.filter((e) => e.to === box.id).map((e) => e.from)
  : edges.filter((e) => e.from === box.id).map((e) => e.to));

/** Whether the journey draws a hop past a box. */
export const leadsOn = (box: Hop, edges: readonly Edge[]) => shownBy(box, edges).length > 0;

/** What the link to a hop's own journey is called. */
export const journeyLabel = (h: Hop) => `journey of ${h.name}`;

/** What the button of a box shows or hides. */
export const pastLabel = (box: Hop) => `the next hops through ${end(box)}`;

/** Why an opened box shows nothing. */
export const nothingPast = (box: Hop) => (box.box?.continues
  ? `The search through ${end(box)} stopped before it found a hop you may see.`
  : `No other hop you may see was found through ${end(box)}.`);

/** An edge by its two ends: each a hop, or what a group is called. */
export const edgeLabel = (from: Hop | string, to: Hop | string) =>
  [from, to].map((h) => (typeof h === 'string' ? h : end(h))).join(' feeds ');
