// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react';
import type { Journey, State } from '../api/types';
import type { Ripple } from './Card';

/** The hops whose state changed from one journey to the next. */
export function arrivals(prev: Journey, next: Journey): string[] {
  const before = new Map(prev.hops.map((h) => [h.id, h.state]));
  return next.hops.filter((h) => h.state && before.has(h.id) && before.get(h.id) !== h.state).map((h) => h.id);
}

/** One ripple per arriving state: each arrival bumps its hop's key, which
 *  restarts the ripple's animation. A group's card, which groupOf gives for its
 *  members, has one each time any of them turns failed or late. */
export function useArrivals(journey: Journey | undefined, groupOf?: ReadonlyMap<string, string>): Record<string, Ripple> {
  const [seen, setSeen] = useState<{ journey?: Journey; ripples: Record<string, Ripple> }>({ ripples: {} });
  if (journey !== seen.journey) {
    const ripples = { ...seen.ripples };
    const add = (id: string, state: State) => { ripples[id] = { key: (ripples[id]?.key ?? 0) + 1, state }; };
    if (seen.journey && journey) {
      const now = new Map(journey.hops.map((h) => [h.id, h.state!]));
      const groups = new Map<string, State>();
      for (const id of arrivals(seen.journey, journey)) {
        const state = now.get(id)!;
        add(id, state);
        const group = groupOf?.get(id);
        if (group && (state === 'failed' || (state === 'late' && !groups.has(group)))) groups.set(group, state);
      }
      for (const [id, state] of groups) add(id, state);
    }
    setSeen({ journey, ripples });
  }
  return seen.ripples;
}

/** The ripple, unless it was there when the card was first drawn: a card that
 *  comes on screen later does not play one that is over. */
export function useFresh(ripple: Ripple | undefined): Ripple | undefined {
  const [first] = useState(ripple?.key);
  return ripple?.key === first ? undefined : ripple;
}
