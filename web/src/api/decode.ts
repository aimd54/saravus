// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Strict decoders for the API's documents. A field the Go side does not
// send is refused, so a change on one side fails the contract test on the
// other instead of being ignored.

import {
  DIRECTIONS, FLOWS, KINDS, ROLES, STATES,
  type Detail, type Edge, type Evidence, type Figure, type History, type HistoryRun, type Hop,
  type Journey, type Summaries, type Summary,
} from './types';

export class DecodeError extends Error {}

type Obj = Record<string, unknown>;

function obj(v: unknown, at: string, required: readonly string[], optional: readonly string[] = []): Obj {
  if (typeof v !== 'object' || v === null || Array.isArray(v)) throw new DecodeError(`${at}: expected an object`);
  const o = v as Obj;
  for (const k of required) if (!(k in o)) throw new DecodeError(`${at}: missing ${k}`);
  for (const k of Object.keys(o)) {
    if (!required.includes(k) && !optional.includes(k)) throw new DecodeError(`${at}: unexpected field ${k}`);
  }
  return o;
}

function str(v: unknown, at: string): string {
  if (typeof v !== 'string') throw new DecodeError(`${at}: expected a string`);
  return v;
}

function num(v: unknown, at: string): number {
  if (typeof v !== 'number' || !Number.isFinite(v)) throw new DecodeError(`${at}: expected a number`);
  return v;
}

function oneOf<T extends string>(v: unknown, at: string, allowed: readonly T[]): T {
  if (typeof v !== 'string' || !(allowed as readonly string[]).includes(v)) {
    throw new DecodeError(`${at}: ${JSON.stringify(v)} is not one of ${allowed.join(', ')}`);
  }
  return v as T;
}

function date(v: unknown, at: string): Date {
  const d = new Date(str(v, at));
  if (Number.isNaN(d.getTime())) throw new DecodeError(`${at}: not a date`);
  return d;
}

function list<T>(v: unknown, at: string, each: (x: unknown, at: string) => T): T[] {
  if (v === undefined) return [];
  if (!Array.isArray(v)) throw new DecodeError(`${at}: expected a list`);
  return v.map((x, i) => each(x, `${at}[${i}]`));
}

function opt<T>(v: unknown, at: string, f: (x: unknown, at: string) => T): T | undefined {
  return v === undefined ? undefined : f(v, at);
}

function figure(v: unknown, at: string): Figure {
  const o = obj(v, at, ['text'], ['since']);
  return { text: str(o.text, `${at}.text`), since: opt(o.since, `${at}.since`, date) };
}

function evidence(v: unknown, at: string): Evidence {
  const o = obj(v, at, ['source', 'observedAt', 'summary']);
  return { source: str(o.source, `${at}.source`), observedAt: date(o.observedAt, `${at}.observedAt`), summary: str(o.summary, `${at}.summary`) };
}

function detail(v: unknown, at: string): Detail {
  const o = obj(v, at, ['status'], ['reason', 'runs', 'cadence', 'numbers', 'inputs', 'outputs', 'links']);
  return {
    status: str(o.status, `${at}.status`),
    reason: opt(o.reason, `${at}.reason`, str),
    runs: list(o.runs, `${at}.runs`, (r, a) => {
      const ro = obj(r, a, ['state', 'durationSeconds']);
      return { state: oneOf(ro.state, `${a}.state`, STATES), durationSeconds: num(ro.durationSeconds, `${a}.durationSeconds`) };
    }),
    cadence: opt(o.cadence, `${at}.cadence`, str),
    numbers: list(o.numbers, `${at}.numbers`, (n, a) => {
      const no = obj(n, a, ['label', 'value'], ['machine']);
      return { label: str(no.label, `${a}.label`), value: str(no.value, `${a}.value`), machine: no.machine === true };
    }),
    inputs: list(o.inputs, `${at}.inputs`, str),
    outputs: list(o.outputs, `${at}.outputs`, str),
    links: list(o.links, `${at}.links`, (l, a) => {
      const lo = obj(l, a, ['label', 'url']);
      return { label: str(lo.label, `${a}.label`), url: str(lo.url, `${a}.url`) };
    }),
  };
}

function atRisk(v: unknown, at: string): { cause: string } {
  return { cause: str(obj(v, at, ['cause']).cause, `${at}.cause`) };
}

export function decodeHop(v: unknown, at: string): Hop {
  const o = obj(v, at, ['id', 'role', 'kind', 'kindLabel', 'name', 'team'], ['state', 'figure', 'evidence', 'atRisk', 'beyond', 'detail']);
  const role = oneOf(o.role, `${at}.role`, ROLES);
  const state = opt(o.state, `${at}.state`, (s, a) => oneOf(s, a, STATES));
  if (role !== 'collapsed' && state === undefined) throw new DecodeError(`${at}: only a collapsed box has no state`);
  return {
    id: str(o.id, `${at}.id`), role, kind: oneOf(o.kind, `${at}.kind`, KINDS), kindLabel: str(o.kindLabel, `${at}.kindLabel`),
    name: str(o.name, `${at}.name`), team: str(o.team, `${at}.team`), state,
    figure: opt(o.figure, `${at}.figure`, figure),
    evidence: list(o.evidence, `${at}.evidence`, evidence),
    atRisk: opt(o.atRisk, `${at}.atRisk`, atRisk),
    beyond: opt(o.beyond, `${at}.beyond`, (b, a) => {
      const bo = obj(b, a, ['upstream', 'downstream']);
      return { upstream: num(bo.upstream, `${a}.upstream`), downstream: num(bo.downstream, `${a}.downstream`) };
    }),
    detail: opt(o.detail, `${at}.detail`, detail),
  };
}

function edge(v: unknown, at: string): Edge {
  const o = obj(v, at, ['id', 'from', 'to', 'flow']);
  return { id: str(o.id, `${at}.id`), from: str(o.from, `${at}.from`), to: str(o.to, `${at}.to`), flow: oneOf(o.flow, `${at}.flow`, FLOWS) };
}

export function decodeJourney(v: unknown): Journey {
  const o = obj(v, 'journey', ['root', 'direction', 'depth', 'observedAt', 'hops', 'edges']);
  return {
    root: str(o.root, 'root'), direction: oneOf(o.direction, 'direction', DIRECTIONS), depth: num(o.depth, 'depth'),
    observedAt: date(o.observedAt, 'observedAt'), hops: list(o.hops, 'hops', decodeHop), edges: list(o.edges, 'edges', edge),
  };
}

export function decodeSummaries(v: unknown): Summaries {
  const o = obj(v, 'summaries', ['observedAt', 'journeys']);
  return {
    observedAt: date(o.observedAt, 'observedAt'),
    journeys: list(o.journeys, 'journeys', (s, at): Summary => {
      const so = obj(s, at, ['id', 'role', 'kind', 'kindLabel', 'name', 'team', 'state'], ['figure', 'atRisk']);
      return {
        id: str(so.id, `${at}.id`), role: oneOf(so.role, `${at}.role`, ROLES), kind: oneOf(so.kind, `${at}.kind`, KINDS),
        kindLabel: str(so.kindLabel, `${at}.kindLabel`), name: str(so.name, `${at}.name`), team: str(so.team, `${at}.team`),
        state: oneOf(so.state, `${at}.state`, STATES), figure: opt(so.figure, `${at}.figure`, figure),
        atRisk: opt(so.atRisk, `${at}.atRisk`, atRisk),
      };
    }),
  };
}

export function decodeHistory(v: unknown): History {
  const o = obj(v, 'history', ['hop', 'observedAt', 'runs']);
  return {
    hop: decodeHop(o.hop, 'hop'), observedAt: date(o.observedAt, 'observedAt'),
    runs: list(o.runs, 'runs', (r, at): HistoryRun => {
      const ro = obj(r, at, ['id', 'start', 'end', 'state'], ['rows', 'reason']);
      return {
        id: str(ro.id, `${at}.id`), start: date(ro.start, `${at}.start`), end: date(ro.end, `${at}.end`),
        state: oneOf(ro.state, `${at}.state`, STATES), rows: opt(ro.rows, `${at}.rows`, num), reason: opt(ro.reason, `${at}.reason`, str),
      };
    }),
  };
}
