// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

/** The hops' IDs along the path: each after those that feed it, and in the
 *  order given where the path does not say. A cycle, which a box can make,
 *  is entered at its first hop in that order. */
export function pathOrder(hops: readonly { id: string }[], edges: readonly { from: string; to: string }[]): string[] {
  const feeding = new Map(hops.map((h) => [h.id, new Set<string>()]));
  for (const e of edges) if (e.from !== e.to && feeding.has(e.from)) feeding.get(e.to)?.add(e.from);
  const out: string[] = [];
  while (feeding.size > 0) {
    const ids = [...feeding.keys()];
    const next = ids.find((id) => feeding.get(id)!.size === 0) ?? ids[0]!;
    feeding.delete(next);
    for (const from of feeding.values()) from.delete(next);
    out.push(next);
  }
  return out;
}
