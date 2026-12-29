// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { ELK, ElkExtendedEdge } from 'elkjs/lib/elk-api';

export interface Box { x: number; y: number; width: number; height: number }
export type Frame = Record<string, Box>;
export interface Point { x: number; y: number }

/** An edge's way round the cards. Its runs are level and upright in turn,
 *  and the first and the last are level. */
export interface Route { from: string; to: string; points: readonly Point[] }

/** Where the cards are, and the routes of edges by their ID. */
export interface Layout { frame: Frame; routes: Record<string, Route> }

export type LayoutEngine = (
  nodes: { id: string; width: number; height: number }[],
  edges: readonly { id: string; from: string; to: string }[],
) => Promise<Layout>;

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
    const ends = new Map(edges.map((e) => [e.id, e]));
    return {
      frame: Object.fromEntries((g.children ?? []).map((c) => [c.id, { x: c.x ?? 0, y: c.y ?? 0, width: c.width ?? 0, height: c.height ?? 0 }])),
      // An edge has one section, since it joins two hops.
      routes: Object.fromEntries((g.edges as ElkExtendedEdge[] | undefined ?? []).flatMap((e) => {
        const s = e.sections?.[0];
        const { from, to } = ends.get(e.id)!;
        return s ? [[e.id, { from, to, points: [s.startPoint, ...(s.bendPoints ?? []), s.endPoint].map(({ x, y }) => ({ x, y })) }]] : [];
      })),
    };
  };
}

/** Shifts next so the anchor's left middle point stays where it was. */
export function anchor(prev: Frame, next: Layout, id: string): Layout {
  const p = prev[id];
  const n = next.frame[id];
  if (!p || !n) return next;
  const dx = p.x - n.x;
  const dy = p.y + p.height / 2 - (n.y + n.height / 2);
  return {
    frame: Object.fromEntries(Object.entries(next.frame).map(([k, b]) => [k, { ...b, x: b.x + dx, y: b.y + dy }])),
    routes: Object.fromEntries(Object.entries(next.routes).map(([k, r]) => [k, { ...r, points: r.points.map((q) => ({ x: q.x + dx, y: q.y + dy })) }])),
  };
}

const lerp = (a: number, b: number, p: number) => a + (b - a) * p;

/** The layout at progress p from one to the next. A hop new to the journey
 *  appears at its place; a hop gone from it is dropped. Each route is the
 *  next layout's, with its ends on the cards as they move. */
export function interpolate(from: Layout, to: Layout, p: number): Layout {
  if (p === 1) return to;
  const frame = Object.fromEntries(Object.entries(to.frame).map(([k, b]) => {
    const a = from.frame[k] ?? b;
    return [k, { x: lerp(a.x, b.x, p), y: lerp(a.y, b.y, p), width: lerp(a.width, b.width, p), height: lerp(a.height, b.height, p) }];
  }));
  return { frame, routes: Object.fromEntries(Object.entries(to.routes).map(([k, r]) => [k, follow(r, to.frame, frame)])) };
}

/** A route of one frame drawn on another: its first point moves with the
 *  card it leaves, its last with the card it enters, and the runs between
 *  them by a share of each, so that they stay level and upright. */
function follow(r: Route, was: Frame, now: Frame): Route {
  const shift = (id: string, at: Point) => {
    const a = was[id];
    const b = now[id];
    if (!a || !b) return { x: 0, y: 0 };
    const left = at.x < a.x + a.width / 2;
    return { x: left ? b.x - a.x : b.x + b.width - a.x - a.width, y: b.y + b.height / 2 - a.y - a.height / 2 };
  };
  const last = r.points.length - 1;
  const s = shift(r.from, r.points[0]!);
  const t = shift(r.to, r.points[last]!);
  return { ...r, points: r.points.map((q, i) => ({
    x: q.x + lerp(s.x, t.x, Math.ceil(i / 2) / Math.ceil(last / 2)),
    y: q.y + lerp(s.y, t.y, Math.floor(i / 2) / Math.max(1, Math.floor(last / 2))),
  })) };
}

/** Which card stays put when the layout changes: the one just toggled, else
 *  the selected one, else the first open card on screen (an update never
 *  moves the card being read), else the root. A card the new layout no
 *  longer has holds nothing. */
export function chooseAnchor(toggled: string | undefined, selected: string | undefined, open: readonly string[], root: string, prev: Frame, next: Frame): string | undefined {
  return [toggled, selected, ...open, root].find((id) => id !== undefined && prev[id] && next[id]);
}
