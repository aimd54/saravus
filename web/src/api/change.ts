// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Change, Journey } from './types';

/** The journey as c leaves it, or undefined when c names a hop or an edge
 *  that j does not have. What did not change stays the same object. */
export function applyChange(j: Journey, c: Change): Journey | undefined {
  const hops = replaced(j.hops, c.hops);
  const edges = replaced(j.edges, c.edges);
  return hops && edges && { ...j, observedAt: c.observedAt, hops, edges };
}

function replaced<T extends { id: string }>(all: T[], by: T[]): T[] | undefined {
  const left = new Map(by.map((x) => [x.id, x]));
  const out = all.map((x) => {
    const y = left.get(x.id);
    left.delete(x.id);
    return y ?? x;
  });
  return left.size === 0 ? out : undefined;
}
