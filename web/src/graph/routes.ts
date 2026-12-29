// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Edge, Role } from '../api/types';
import { entryOf, NOTCH_RUN, type Sizes } from './geometry';
import type { Box, Layout, Point, Route } from './layout';

/** How near a curve may pass to a card that is not its own. */
const CLEAR = 4;
/** A first or last run no longer than this ends in the space between two
 *  columns, and moves to the middle of its card's side. */
const SHORT = 30;
/** How far from its card a longer run steps to the middle of the side:
 *  leaving a card, and entering one, where the arrow needs room. */
const STEP_OUT = 10;
const STEP_IN = 18;
/** The radius of a route's corners. */
const CORNER = 16;

/** The layout with a route only for each edge whose curve would pass behind
 *  a card that is not its own. It depends on where the cards are, never on a
 *  state, so an update that moves no card changes no line. */
export function aroundCards({ frame, routes }: Layout, hops: readonly { id: string; role: Role; sizes?: Sizes }[], edges: readonly Pick<Edge, 'id' | 'from' | 'to'>[]): Layout {
  const byId = new Map(hops.map((h) => [h.id, h]));
  const cards = Object.entries(frame);
  const needed = edges.flatMap((e) => {
    const a = frame[e.from];
    const b = frame[e.to];
    const route = routes[e.id];
    const into = byId.get(e.to);
    if (!a || !b || !route || !into) return [];
    const inset = entryOf(into, b.height) - (into.role === 'job' ? NOTCH_RUN : 0);
    const others = cards.filter(([id]) => id !== e.from && id !== e.to).map(([, c]) => c);
    if (!curvePasses({ x: a.x + a.width, y: a.y + a.height / 2 }, { x: b.x + inset, y: b.y + b.height / 2 }, others)) return [];
    return [[e.id, centred(route, a, b)] as const];
  });
  return { frame, routes: Object.fromEntries(needed) };
}

/** Whether the curve React Flow draws from s to t passes behind a card. */
function curvePasses(s: Point, t: Point, cards: readonly Box[]): boolean {
  // How far level the curve leaves and arrives, as getBezierPath has it.
  const dx = t.x - s.x;
  const reach = dx >= 0 ? dx / 2 : 6.25 * Math.sqrt(-dx);
  const left = Math.min(s.x, t.x - reach) - CLEAR;
  const right = Math.max(t.x, s.x + reach) + CLEAR;
  const top = Math.min(s.y, t.y) - CLEAR;
  const bottom = Math.max(s.y, t.y) + CLEAR;
  const near = cards.filter((c) => c.x < right && c.x + c.width > left && c.y < bottom && c.y + c.height > top);
  if (near.length === 0) return false;
  const steps = Math.ceil((Math.abs(dx) + 2 * reach + bottom - top) / CLEAR);
  for (let i = 0; i <= steps; i++) {
    const p = i / steps;
    const q = 1 - p;
    const x = q ** 3 * s.x + 3 * q * q * p * (s.x + reach) + 3 * q * p * p * (t.x - reach) + p ** 3 * t.x;
    const y = q * q * (q + 3 * p) * s.y + p * p * (p + 3 * q) * t.y;
    if (near.some((c) => x > c.x - CLEAR && x < c.x + c.width + CLEAR && y > c.y - CLEAR && y < c.y + c.height + CLEAR)) return true;
  }
  return false;
}

/** The layout's route, which touches a card anywhere along its side, moved to
 *  start and end in the middle of the sides it touches. */
function centred(r: Route, a: Box, b: Box): Route {
  const out = fromMiddle(r.points, a, STEP_OUT);
  return { ...r, points: fromMiddle(out.reverse(), b, STEP_IN).reverse() };
}

/** A route's points with the first in the middle of its card's side. A short
 *  first run moves there whole. A longer one could pass behind a card once
 *  moved, so it keeps its height, and an upright step beside the card joins
 *  it to the middle. */
function fromMiddle(points: readonly Point[], card: Box, step: number): Point[] {
  const [first, second, ...rest] = points as [Point, Point, ...Point[]];
  const left = first.x < card.x + card.width / 2;
  const start = { x: left ? card.x : card.x + card.width, y: card.y + card.height / 2 };
  if (first.y === start.y) return [start, second, ...rest];
  if (rest.length > 0 && Math.abs(second.x - start.x) <= SHORT) return [start, { x: second.x, y: start.y }, ...rest];
  const x = start.x + (left ? -step : step);
  return [start, { x, y: start.y }, { x, y: first.y }, second, ...rest];
}

const length = (a: Point, b: Point) => Math.abs(b.x - a.x) + Math.abs(b.y - a.y);

/** The path of a route, its corners rounded as far as their runs allow. */
export function roundedPath(points: readonly Point[]): string {
  const towards = (from: Point, to: Point, by: number) => {
    const k = by / length(from, to);
    return `${from.x + (to.x - from.x) * k},${from.y + (to.y - from.y) * k}`;
  };
  const corners = points.slice(1, -1).map((p, i) => {
    const before = points[i]!;
    const after = points[i + 2]!;
    const r = Math.min(CORNER, length(before, p) / 2, length(p, after) / 2);
    return r > 0 ? `L${towards(p, before, r)} Q${p.x},${p.y} ${towards(p, after, r)}` : `L${p.x},${p.y}`;
  });
  const [first, last] = [points[0]!, points.at(-1)!];
  return [`M${first.x},${first.y}`, ...corners, `L${last.x},${last.y}`].join(' ');
}

/** The middle of a route's longest run, which is on no corner. */
export function middle(points: readonly Point[]): Point {
  let [a, b] = [points[0]!, points[1]!];
  points.slice(1).forEach((q, i) => {
    if (length(points[i]!, q) > length(a, b)) [a, b] = [points[i]!, q];
  });
  return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
}
