// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { getBezierPath, Position } from '@xyflow/react';
import ELK from 'elkjs/lib/elk.bundled.js';
import { describe, expect, it } from 'vitest';
import { decodeJourney } from '../api/decode';
import type { Journey } from '../api/types';
import { CARD, entryInset, flatness, NOTCH_RUN, UNFOLDED } from './geometry';
import { anchor, elkEngine, interpolate, type Box, type Layout, type Point } from './layout';
import { aroundCards, middle, roundedPath } from './routes';

const golden = (name: string): Journey =>
  decodeJourney(JSON.parse(readFileSync(join(__dirname, `../../../internal/demo/testdata/${name}.json`), 'utf8')));
const engine = elkEngine(new ELK());

const place = async (j: Journey, open?: string) => aroundCards(
  await engine(j.hops.map((h) => ({ id: h.id, ...(h.id === open ? UNFOLDED : CARD) })), j.edges), j.hops, j.edges);

/** Points a pixel or so apart along a cubic, read from the path drawn. */
function alongCurve(d: string): Point[] {
  const [x0, y0, x1, y1, x2, y2, x3, y3] = [...d.matchAll(/-?[\d.]+/g)].map((m) => Number(m[0])) as [number, number, number, number, number, number, number, number];
  const n = Math.ceil(Math.abs(x3 - x0) + Math.abs(y3 - y0)) + 1;
  return Array.from({ length: n + 1 }, (_, i) => {
    const t = i / n;
    const u = 1 - t;
    const at = (a: number, b: number, c: number, e: number) => u ** 3 * a + 3 * u * u * t * b + 3 * u * t * t * c + t ** 3 * e;
    return { x: at(x0, x1, x2, x3), y: at(y0, y1, y2, y3) };
  });
}

/** Points a pixel or so apart along the straight runs of a route. */
const alongRoute = (points: readonly Point[]) => points.slice(1).flatMap((b, i) => {
  const a = points[i]!;
  const n = Math.ceil(Math.hypot(b.x - a.x, b.y - a.y)) + 1;
  return Array.from({ length: n + 1 }, (_, k) => ({ x: a.x + ((b.x - a.x) * k) / n, y: a.y + ((b.y - a.y) * k) / n }));
});

const curveOf = (j: Journey, { frame }: Layout, e: { from: string; to: string }) => {
  const a = frame[e.from]!;
  const b = frame[e.to]!;
  const role = j.hops.find((h) => h.id === e.to)!.role;
  return getBezierPath({
    sourceX: a.x + a.width, sourceY: a.y + a.height / 2, sourcePosition: Position.Right,
    targetX: b.x + entryInset(role, flatness(b.height)) - (role === 'job' ? NOTCH_RUN : 0), targetY: b.y + b.height / 2, targetPosition: Position.Left,
  })[0];
};

const inside = (p: Point, b: Box) => p.x > b.x && p.x < b.x + b.width && p.y > b.y && p.y < b.y + b.height;

/** The edges that pass behind a card not their own, as "edge behind card". */
const behind = (j: Journey, layout: Layout, routes = layout.routes) => j.edges.flatMap((e) => {
  const line = routes[e.id] ? alongRoute(routes[e.id]!.points) : alongCurve(curveOf(j, layout, e));
  return Object.entries(layout.frame)
    .filter(([id, b]) => id !== e.from && id !== e.to && line.some((p) => inside(p, b)))
    .map(([id]) => `${e.id} behind ${id}`);
});

describe('no edge passes behind a card that is not its own', () => {
  it.each([['journey', 9], ['journey-large', 26], ['journey-release', 50]] as const)('in %s, folded and with each card unfolded', async (name, hops) => {
    const j = golden(name);
    expect(j.hops).toHaveLength(hops);
    let curvesBehind = 0;
    for (const open of [undefined, ...j.hops.filter((h) => h.role !== 'collapsed').map((h) => h.id)]) {
      const layout = await place(j, open);
      expect(behind(j, layout), `with ${open ?? 'none'} unfolded`).toEqual([]);
      curvesBehind += behind(j, layout, {}).length;
    }
    expect(curvesBehind, 'curves alone would pass behind some').toBeGreaterThan(0);
  }, 60_000);

  it('and an edge whose curve is clear stays a curve', async () => {
    const j = golden('journey-release');
    const { routes } = await place(j);
    expect(Object.keys(routes).sort()).toEqual(['rl-raw-bilbao>rl-replenish', 'rl-raw-dresden>rl-replenish', 'rl-raw-faro>rl-replenish']);
    expect((await place(golden('journey'))).routes).toEqual({});
  });
});

describe('a route', () => {
  it('runs level and upright in turn, from the middle of a side to the middle of a side', async () => {
    const j = golden('journey-release');
    for (const open of [undefined, 'rl-build-dresden', 'rl-forecast']) {
      const { frame, routes } = await place(j, open);
      expect(Object.keys(routes).length).toBeGreaterThan(0);
      for (const { from, to, points } of Object.values(routes)) {
        const a = frame[from]!;
        const b = frame[to]!;
        expect(points[0]).toEqual({ x: a.x + a.width, y: a.y + a.height / 2 });
        expect(points.at(-1)).toEqual({ x: b.x, y: b.y + b.height / 2 });
        expect(points.length % 2).toBe(0);
        points.slice(1).forEach((p, i) => (i % 2 === 0 ? expect(p.y).toBe(points[i]!.y) : expect(p.x).toBe(points[i]!.x)));
      }
    }
  });

  it('does not depend on the state of a hop or on what an edge carries', async () => {
    const j = golden('journey-release');
    const other: Journey = { ...j, hops: j.hops.map((h) => (h.role === 'collapsed' ? h : { ...h, state: 'failed' as const })), edges: j.edges.map((e) => ({ ...e, flow: 'missing' as const })) };
    expect((await place(other)).routes).toEqual((await place(j)).routes);
  });

  it('goes back from side to side where a loop turns against the flow', async () => {
    // Whichever hop comes first, one edge of the four runs from right to left.
    const ids = ['a', 'b', 'c', 'd'];
    const edges = [['a', 'b'], ['b', 'c'], ['c', 'd'], ['d', 'a']].map(([from, to]) => ({ id: `${from}>${to}`, from: from!, to: to! }));
    const { frame, routes } = aroundCards(await engine(ids.map((id) => ({ id, ...CARD })), edges), ids.map((id) => ({ id, role: 'dataset' as const })), edges);
    const [back] = edges.filter((e) => frame[e.from]!.x > frame[e.to]!.x);
    const { points } = routes[back!.id]!;
    const line = alongRoute(points);
    for (const id of ids.filter((n) => n !== back!.from && n !== back!.to)) expect(line.some((p) => inside(p, frame[id]!)), `behind ${id}`).toBe(false);
    const a = frame[back!.from]!;
    const b = frame[back!.to]!;
    expect(points[0]).toEqual({ x: a.x, y: a.y + a.height / 2 });
    expect(points.at(-1)).toEqual({ x: b.x + b.width, y: b.y + b.height / 2 });
  });
});

describe('while cards move', () => {
  const box = (x: number, y: number, height = 64): Box => ({ x, y, width: 148, height });
  const layout = (dy: number): Layout => ({
    frame: { a: box(0, dy), b: box(400, 200) },
    routes: { 'a>b': { from: 'a', to: 'b', points: [{ x: 148, y: dy + 32 }, { x: 200, y: dy + 32 }, { x: 200, y: 232 }, { x: 400, y: 232 }] } },
  });

  it('a route shifts with the anchor', () => {
    const prev = { a: box(10, 20) };
    const out = anchor(prev, layout(0), 'a');
    expect(out.routes['a>b']!.points).toEqual([{ x: 158, y: 52 }, { x: 210, y: 52 }, { x: 210, y: 252 }, { x: 410, y: 252 }]);
  });

  it.each([['had a route', layout(100)], ['had none', { ...layout(100), routes: {} }]])('its ends stay on its cards, for an edge that %s', (_, from) => {
    const half = interpolate(from, layout(0), 0.5);
    const p = half.routes['a>b']!.points;
    expect(p[0]).toEqual({ x: 148, y: half.frame.a!.y + 32 });
    expect(p[1]!.y).toBe(p[0]!.y);
    expect(p[1]!.x).toBe(p[2]!.x);
    expect(p.at(-1)).toEqual({ x: 400, y: 232 });
    expect(interpolate(from, layout(0), 1)).toEqual(layout(0));
  });
});

describe('drawing a route', () => {
  const points = [{ x: 0, y: 0 }, { x: 40, y: 0 }, { x: 40, y: 100 }, { x: 60, y: 100 }];

  it('rounds its corners and ends level', () => {
    expect(roundedPath(points)).toBe('M0,0 L24,0 Q40,0 40,16 L40,90 Q40,100 50,100 L60,100');
  });

  it('has its middle on its longest run, clear of the corners', () => {
    expect(middle(points)).toEqual({ x: 40, y: 50 });
  });
});
