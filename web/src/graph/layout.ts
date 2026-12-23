// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import type { ELK } from 'elkjs/lib/elk-api';

export interface Box { x: number; y: number; width: number; height: number }
export type Frame = Record<string, Box>;

export type LayoutEngine = (
  nodes: { id: string; width: number; height: number }[],
  edges: { id: string; from: string; to: string }[],
) => Promise<Frame>;

/** ELK's layered layout, left to right. Model order keeps hops in the
 *  journey's order within a layer, so a layout run again on the same
 *  journey puts every hop back where it was. */
export const ELK_OPTIONS = {
  'elk.algorithm': 'layered',
  'elk.direction': 'RIGHT',
  'elk.layered.spacing.nodeNodeBetweenLayers': '28',
  'elk.spacing.nodeNode': '64',
  'elk.layered.considerModelOrder.strategy': 'NODES_AND_EDGES',
  'elk.layered.nodePlacement.strategy': 'BRANDES_KOEPF',
} as const;

export function elkEngine(elk: ELK): LayoutEngine {
  return async (nodes, edges) => {
    const g = await elk.layout({
      id: 'journey',
      layoutOptions: ELK_OPTIONS,
      children: nodes.map((n) => ({ id: n.id, width: n.width, height: n.height })),
      edges: edges.map((e) => ({ id: e.id, sources: [e.from], targets: [e.to] })),
    });
    return Object.fromEntries((g.children ?? []).map((c) => [c.id, { x: c.x ?? 0, y: c.y ?? 0, width: c.width ?? 0, height: c.height ?? 0 }]));
  };
}

/** Shifts next so the anchor's left middle point stays where it was. */
export function anchor(prev: Frame, next: Frame, id: string): Frame {
  const p = prev[id];
  const n = next[id];
  if (!p || !n) return next;
  const dx = p.x - n.x;
  const dy = p.y + p.height / 2 - (n.y + n.height / 2);
  return Object.fromEntries(Object.entries(next).map(([k, b]) => [k, { ...b, x: b.x + dx, y: b.y + dy }]));
}

/** The frame at progress p from one layout to the next. A hop new to the
 *  journey appears at its place; a hop gone from it is dropped. */
export function interpolate(from: Frame, to: Frame, p: number): Frame {
  const lerp = (a: number, b: number) => a + (b - a) * p;
  return Object.fromEntries(Object.entries(to).map(([k, b]) => {
    const a = from[k] ?? b;
    return [k, { x: lerp(a.x, b.x), y: lerp(a.y, b.y), width: lerp(a.width, b.width), height: lerp(a.height, b.height) }];
  }));
}

/** Which card stays put when the layout changes: the one just toggled, else
 *  the selected one, else the first open card on screen (an update never
 *  moves the card being read), else the root. A card the new layout no
 *  longer has holds nothing. */
export function chooseAnchor(toggled: string | undefined, selected: string | undefined, open: readonly string[], root: string, prev: Frame, next: Frame): string | undefined {
  return [toggled, selected, ...open, root].find((id) => id !== undefined && prev[id] && next[id]);
}
