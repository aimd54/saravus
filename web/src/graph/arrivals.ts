// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import type { Journey } from '../api/types';
import type { Ripple } from './Card';

/** The hops whose state changed from one journey to the next. */
export function arrivals(prev: Journey, next: Journey): string[] {
  const before = new Map(prev.hops.map((h) => [h.id, h.state]));
  return next.hops.filter((h) => h.state && before.has(h.id) && before.get(h.id) !== h.state).map((h) => h.id);
}

/** One ripple per arriving state: each arrival bumps its hop's key, which
 *  restarts the ripple's animation. */
export function useArrivals(journey: Journey | undefined): Record<string, Ripple> {
  const [seen, setSeen] = useState<{ journey?: Journey; ripples: Record<string, Ripple> }>({ ripples: {} });
  if (journey !== seen.journey) {
    const ripples = { ...seen.ripples };
    if (seen.journey && journey) {
      for (const id of arrivals(seen.journey, journey)) {
        ripples[id] = { key: (ripples[id]?.key ?? 0) + 1, state: journey.hops.find((h) => h.id === id)!.state! };
      }
    }
    setSeen({ journey, ripples });
  }
  return seen.ripples;
}
