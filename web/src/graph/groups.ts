// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react';
import type { Edge, Flow, Hop, Journey, Role, Side, State } from '../api/types';
import { frameSize, GROUP, type Sizes } from './geometry';
import { shownBy } from './label';

/** How many hops alike a journey just opened draws as one card. */
export const GROUP_FROM = 13;
/** While it stays open, cards become a group only past the first number and a
 *  group becomes cards only below the second, so that a hop that comes and
 *  goes does not switch the drawing back and forth. */
export const GROUP_PAST = 20;
export const CARDS_BELOW = 9;

/** Hops alike, by the name the address gives them. */
export interface Group { name: string; side: Side; role: Role; members: readonly Hop[] }

/** One card of the drawing: a hop's, or a group's. */
export type Item =
  | { id: string; role: Role; hop: Hop; group?: undefined; sizes?: undefined }
  | { id: string; role: Role; hop?: undefined; group: Group; sizes: Sizes };

/** A line of the drawing. count and missing are there when it stands for the
 *  edges of a group: how many, and how many of them lack their write. */
export interface Line { id: string; from: string; to: string; flow: Flow; count?: number; missing?: number }

export interface Drawing {
  root: string;
  hops: readonly Item[];
  edges: readonly Line[];
  /** The card of the group each member is in. */
  groupOf: ReadonlyMap<string, string>;
}

/** The ID of a group's card. No hop has one with a space. */
export const groupId = (name: string) => `group ${name}`;

/** 32-bit FNV-1a, in hexadecimal. */
function hash(s: string): string {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 0x01000193);
  return (h >>> 0).toString(16).padStart(8, '0');
}

function push<K, V>(m: Map<K, V[]>, k: K, v: V) {
  const l = m.get(k);
  if (l) l.push(v);
  else m.set(k, [v]);
}

/** Each hop's distance from the root, following edges one way. */
function distances(root: string, next: ReadonlyMap<string, readonly string[]>): Map<string, number> {
  const at = new Map([[root, 0]]);
  for (const [id, d] of at) for (const n of next.get(id) ?? []) if (!at.has(n)) at.set(n, d + 1);
  return at;
}

/** The groups of a journey. One step from the root at a time, on each side,
 *  hops with the same role and the same neighbours toward the root form a
 *  group when they are many; a neighbour in a group counts as that group. So
 *  do the others of one role at that distance. Never in one: the root, a box,
 *  a hop that an opened box shows, and a hop on both sides of the root.
 *
 *  drawn names the groups on screen; without it the journey is just opened. */
export function groupsOf(j: Journey, drawn?: ReadonlySet<string>): Group[] {
  const from = new Map<string, string[]>();
  const to = new Map<string, string[]>();
  for (const e of j.edges) {
    push(to, e.from, e.to);
    push(from, e.to, e.from);
  }
  const hops = new Map(j.hops.map((h) => [h.id, h]));
  const order = new Map(j.hops.map((h, i) => [h.id, i]));
  const behind = new Set(j.hops.flatMap((h) => (h.box ? shownBy(h, j.edges) : [])));
  const down = distances(j.root, to);
  const up = distances(j.root, from);
  const many = (name: string, n: number) => (!drawn ? n >= GROUP_FROM : drawn.has(name) ? n >= CARDS_BELOW : n > GROUP_PAST);
  const groups: Group[] = [];
  const inGroup = new Map<string, string>();
  for (const [side, at, other, back] of [['upstream', up, down, to], ['downstream', down, up, from]] as const) {
    const steps: Hop[][] = [];
    for (const [id, d] of at) {
      const h = hops.get(id);
      if (h && d > 0 && !other.has(id) && h.role !== 'collapsed' && !behind.has(id)) (steps[d] ??= []).push(h);
    }
    steps.forEach((step, d) => {
      const alike = new Map<string, Hop[]>();
      for (const h of step.sort((a, b) => order.get(a.id)! - order.get(b.id)!)) {
        const near = (back.get(h.id) ?? []).filter((n) => at.get(n) === d - 1).map((n) => inGroup.get(n) ?? n);
        push(alike, [side, h.role, ...[...new Set(near)].sort()].join(' '), h);
      }
      const rest = new Map<string, Hop[]>();
      const form = (key: string, members: Hop[]) => {
        const name = hash(key);
        if (!many(name, members.length)) return false;
        groups.push({ name, side, role: members[0]!.role, members });
        for (const m of members) inGroup.set(m.id, name);
        return true;
      };
      for (const [key, members] of alike) if (!form(key, members)) for (const m of members) push(rest, `${side} ${m.role} at ${d}`, m);
      for (const [key, members] of rest) form(key, members.sort((a, b) => order.get(a.id)! - order.get(b.id)!));
    });
  }
  return groups;
}

/** The groups of the journey on screen, which one update does not switch to
 *  cards and back. */
export function useGroups(journey: Journey): Group[] {
  const [seen, setSeen] = useState(() => ({ journey, groups: groupsOf(journey) }));
  if (seen.journey === journey) return seen.groups;
  const groups = groupsOf(journey, new Set(seen.groups.map((g) => g.name)));
  setSeen({ journey, groups });
  return groups;
}

/** The journey as cards and lines: a group's card stands at the place of its
 *  first member. A member named by shown has a card of its own beside it, and
 *  its edges are drawn from there. */
export function drawing(j: Journey, groups: readonly Group[], shown: ReadonlySet<string>): Drawing {
  const groupOf = new Map(groups.flatMap((g) => g.members.map((m) => [m.id, groupId(g.name)] as const)));
  const cards = new Map<string, Item>(groups.map((g) =>
    [g.members[0]!.id, { id: groupId(g.name), role: g.role, group: g, sizes: { closed: GROUP, open: frameSize(g.members.length) } }]));
  const hops = j.hops.flatMap((hop): Item[] => {
    const group = cards.get(hop.id);
    const own = !groupOf.has(hop.id) || shown.has(hop.id);
    return [...(group ? [group] : []), ...(own ? [{ id: hop.id, role: hop.role, hop }] : [])];
  });
  // With every member beside it, a group keeps the lines of them all.
  const emptied = new Set(groups.filter((g) => g.members.every((m) => shown.has(m.id))).map((g) => groupId(g.name)));
  const ends = (id: string) => {
    const g = groupOf.get(id);
    if (!g) return [id];
    return !shown.has(id) ? [g] : emptied.has(g) ? [id, g] : [id];
  };
  const lines = new Map<string, Line>();
  const add = (e: Edge, from: string, to: string) => {
    if (from === e.from && to === e.to) {
      lines.set(e.id, e);
      return;
    }
    const id = `${from}>${to}`;
    const was = lines.get(id) ?? { id, from, to, flow: 'idle', count: 0, missing: 0 };
    const count = was.count! + 1;
    const missing = was.missing! + (e.flow === 'missing' ? 1 : 0);
    // Data flows when it does on any of them; a line lacks its write when all do.
    const flowing = was.flow === 'flowing' || e.flow === 'flowing';
    lines.set(id, { ...was, count, missing, flow: missing === count ? 'missing' : flowing ? 'flowing' : 'idle' });
  };
  for (const e of j.edges) for (const from of ends(e.from)) for (const to of ends(e.to)) add(e, from, to);
  return { root: j.root, hops, edges: [...lines.values()], groupOf };
}

const RANK: Record<State, number> = { failed: 0, late: 1, unknown: 2, ok: 3 };

/** Every state, the worst first. */
export const WORST_FIRST = (Object.keys(RANK) as State[]).sort((a, b) => RANK[a] - RANK[b]);

/** Hops with the worst first, then those at risk, then in the order given. */
export const worstFirst = (hops: readonly Hop[]) =>
  [...hops].sort((a, b) => RANK[a.state!] - RANK[b.state!] || Number(!!b.atRisk) - Number(!!a.atRisk));

/** How many members are in each state present, the worst first. */
export const states = (g: Group) =>
  WORST_FIRST.map((state) => ({ state, count: g.members.filter((m) => m.state === state).length })).filter((s) => s.count > 0);

/** What the members are called, and how many: "260 jobs". */
export function countOf(g: Group): string {
  const kinds = new Set(g.members.map((m) => m.kind));
  const noun = g.role !== 'dataset' ? g.role : kinds.size > 1 ? 'dataset' : [...kinds][0]!;
  return `${g.members.length} ${noun}s`;
}

/** What a screen reader calls a group. */
export function groupLabel(g: Group): string {
  const risky = g.members.filter((m) => m.atRisk).length;
  return `group of ${countOf(g)}: ${states(g).map((s) => `${s.count} ${s.state}`).join(', ')}${risky ? `, ${risky} at risk` : ''}`;
}
