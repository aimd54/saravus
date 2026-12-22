// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import type { Hop } from '../api/types';

/** The team of a dataset no ownership pattern names. */
export const UNOWNED = 'unowned';

export const CARD_HELP = 'Press Enter to unfold or fold this card.';
export const BOX_HELP = 'The path goes on through this part. Its hops are not shown, and it does not unfold.';

/** What a screen reader calls a hop. A box says whose it is, no more. */
export function hopLabel(hop: Hop, unfolded: boolean): string {
  if (hop.role === 'collapsed') return hop.team === UNOWNED ? 'a part no team owns' : `${hop.team}, another team's part`;
  return `${hop.kindLabel.toLowerCase()} ${hop.name}, ${hop.state}${hop.atRisk ? ', at risk' : ''}${unfolded ? ', unfolded' : ''}`;
}

const end = (h: Hop) => {
  if (h.role !== 'collapsed') return h.name;
  return h.team === UNOWNED ? 'a part no team owns' : `${h.team}'s part`;
};

export const edgeLabel = (from: Hop, to: Hop) => `${end(from)} feeds ${end(to)}`;
