// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Strict decoders for the API's documents. A field the Go side does not
// send is refused, so a change on one side fails the contract test on the
// other instead of being ignored. FIELDS and the tables in ./types are
// checked against internal/journey/testdata/wire.json, which the Go side
// writes from its JSON tags and validation tables.

import {
  DIRECTIONS, FLOWS, KINDS, KINDS_BY_ROLE, ROLES, SIDES, STATES, SUMMARY_ROLES,
  type Alive, type Change, type Detail, type Edge, type Evidence, type Figure, type History, type HistoryRun, type Hop,
  type Journey, type Kind, type Me, type Role, type Summaries, type Summary,
} from './types';

export class DecodeError extends Error {}

/** A field's JSON kind, as internal/journey's wire test names it. */
type FieldKind = string;
interface Fields { required: Readonly<Record<string, FieldKind>>; optional: Readonly<Record<string, FieldKind>> }

/** Each document type's fields, by its Go name: required ones are always
 *  sent, optional ones only when set (omitempty), each with the JSON kind
 *  its decoder below reads. */
export const FIELDS = {
  Alive: { required: { at: 'time', everySeconds: 'int' }, optional: {} },
  Journey: {
    required: { root: 'string', direction: 'string', depth: 'int', observedAt: 'time', hops: 'list:object:Hop', edges: 'list:object:Edge' },
    optional: {},
  },
  Change: { required: { after: 'int', observedAt: 'time', hops: 'list:object:Hop', edges: 'list:object:Edge' }, optional: {} },
  Hop: {
    required: { id: 'string', role: 'string', kind: 'string', kindLabel: 'string', name: 'string', team: 'string' },
    optional: {
      state: 'string', figure: 'object:Figure', evidence: 'list:object:Evidence', atRisk: 'object:AtRisk',
      beyond: 'object:Beyond', detail: 'object:Detail', box: 'object:Box',
    },
  },
  Edge: { required: { id: 'string', from: 'string', to: 'string', flow: 'string' }, optional: {} },
  Figure: { required: { text: 'string' }, optional: { since: 'time' } },
  Evidence: { required: { source: 'string', observedAt: 'time', summary: 'string' }, optional: {} },
  AtRisk: { required: { cause: 'string' }, optional: {} },
  Box: { required: { side: 'string', continues: 'bool' }, optional: {} },
  Beyond: { required: { upstream: 'int', downstream: 'int' }, optional: {} },
  Detail: {
    required: { status: 'string' },
    optional: {
      reason: 'string', runs: 'list:object:Run', cadence: 'string', numbers: 'list:object:Number',
      inputs: 'list:string', outputs: 'list:string', links: 'list:object:Link', noAnswer: 'list:object:NoAnswer',
    },
  },
  Run: { required: { state: 'string', durationSeconds: 'int' }, optional: {} },
  Number: { required: { label: 'string', value: 'string' }, optional: { machine: 'bool', refused: 'bool', failed: 'bool' } },
  NoAnswer: { required: { from: 'string', refused: 'bool' }, optional: {} },
  Link: { required: { label: 'string', url: 'string' }, optional: {} },
  Summaries: { required: { observedAt: 'time', journeys: 'list:object:Summary' }, optional: {} },
  Summary: {
    required: { id: 'string', role: 'string', kind: 'string', kindLabel: 'string', name: 'string', team: 'string', state: 'string' },
    optional: { figure: 'object:Figure', atRisk: 'object:AtRisk' },
  },
  History: { required: { hop: 'object:Hop', observedAt: 'time', runs: 'list:object:HistoryRun' }, optional: {} },
  HistoryRun: {
    required: { id: 'string', start: 'time', end: 'time', state: 'string' },
    optional: { rows: 'int', reason: 'string' },
  },
} as const satisfies Record<string, Fields>;

type Obj = Record<string, unknown>;

function obj(v: unknown, at: string, f: Fields): Obj {
  if (typeof v !== 'object' || v === null || Array.isArray(v)) throw new DecodeError(`${at}: expected an object`);
  const o = v as Obj;
  for (const k of Object.keys(f.required)) if (!(k in o)) throw new DecodeError(`${at}: missing ${k}`);
  for (const k of Object.keys(o)) {
    if (!(k in f.required) && !(k in f.optional)) throw new DecodeError(`${at}: unexpected field ${k}`);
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

/** A Go int: a number with no fraction. */
function int(v: unknown, at: string): number {
  const n = num(v, at);
  if (!Number.isInteger(n)) throw new DecodeError(`${at}: expected a whole number`);
  return n;
}

const bool = (v: unknown, at: string): boolean => {
  if (typeof v !== 'boolean') throw new DecodeError(`${at}: not a boolean`);
  return v;
};

function depth(v: unknown): number {
  const d = int(v, 'depth');
  if (d < 1) throw new DecodeError(`depth: ${d} is below 1`);
  return d;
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
  const o = obj(v, at, FIELDS.Figure);
  return { text: str(o.text, `${at}.text`), since: opt(o.since, `${at}.since`, date) };
}

function evidence(v: unknown, at: string): Evidence {
  const o = obj(v, at, FIELDS.Evidence);
  return { source: str(o.source, `${at}.source`), observedAt: date(o.observedAt, `${at}.observedAt`), summary: str(o.summary, `${at}.summary`) };
}

function detail(v: unknown, at: string): Detail {
  const o = obj(v, at, FIELDS.Detail);
  return {
    status: str(o.status, `${at}.status`),
    reason: opt(o.reason, `${at}.reason`, str),
    runs: list(o.runs, `${at}.runs`, (r, a) => {
      const ro = obj(r, a, FIELDS.Run);
      return { state: oneOf(ro.state, `${a}.state`, STATES), durationSeconds: int(ro.durationSeconds, `${a}.durationSeconds`) };
    }),
    cadence: opt(o.cadence, `${at}.cadence`, str),
    numbers: list(o.numbers, `${at}.numbers`, (n, a) => {
      const no = obj(n, a, FIELDS.Number);
      // Go omits these when false, so each is either absent or true.
      for (const k of ['machine', 'refused', 'failed']) if (no[k] !== undefined && no[k] !== true) throw new DecodeError(`${a}.${k}: expected true or nothing`);
      return { label: str(no.label, `${a}.label`), value: str(no.value, `${a}.value`), machine: no.machine === true, refused: no.refused === true, failed: no.failed === true };
    }),
    inputs: list(o.inputs, `${at}.inputs`, str),
    outputs: list(o.outputs, `${at}.outputs`, str),
    links: list(o.links, `${at}.links`, (l, a) => {
      const lo = obj(l, a, FIELDS.Link);
      return { label: str(lo.label, `${a}.label`), url: str(lo.url, `${a}.url`) };
    }),
    noAnswer: list(o.noAnswer, `${at}.noAnswer`, (n, a) => {
      const no = obj(n, a, FIELDS.NoAnswer);
      return { from: str(no.from, `${a}.from`), refused: bool(no.refused, `${a}.refused`) };
    }),
  };
}

function atRisk(v: unknown, at: string): { cause: string } {
  return { cause: str(obj(v, at, FIELDS.AtRisk).cause, `${at}.cause`) };
}

// The rules internal/journey's validateHop applies to a hop wherever it is
// served (a journey, a summary, a history page), among them an at-risk cause
// other than the hop itself, and a non-empty id, which each validator checks
// on its own. Rules across a document (unique ids, the root among the hops,
// edges and causes naming hops of the journey) are the server's, which
// refuses such a document.
function hopRules(o: Obj, at: string, role: Role, kind: Kind, name: string, team: string) {
  if (o.id === '') throw new DecodeError(`${at}: no id`);
  if (typeof o.atRisk === 'object' && o.atRisk !== null && (o.atRisk as Obj).cause === o.id) {
    throw new DecodeError(`${at}: at risk from itself`);
  }
  if (!KINDS_BY_ROLE[role].includes(kind)) throw new DecodeError(`${at}: kind ${kind} does not fit role ${role}`);
  if (team === '') throw new DecodeError(`${at}: no team`);
  if (role === 'collapsed') {
    if (name !== team) throw new DecodeError(`${at}: a collapsed box names only its team`);
    const extra = Object.keys(FIELDS.Hop.optional).find((k) => k !== 'box' && k in o);
    if (extra) throw new DecodeError(`${at}: a collapsed box carries only its team and side, not ${extra}`);
    if (o.box === undefined) throw new DecodeError(`${at}: a collapsed box without a side`);
    return;
  }
  if (o.box !== undefined) throw new DecodeError(`${at}: only a collapsed box has a side`);
  if (o.state === undefined) throw new DecodeError(`${at}: only a collapsed box has no state`);
  if (name === '') throw new DecodeError(`${at}: no name`);
}

export function decodeHop(v: unknown, at: string): Hop {
  const o = obj(v, at, FIELDS.Hop);
  const role = oneOf(o.role, `${at}.role`, ROLES);
  const kind = oneOf(o.kind, `${at}.kind`, KINDS);
  const name = str(o.name, `${at}.name`);
  const team = str(o.team, `${at}.team`);
  hopRules(o, at, role, kind, name, team);
  return {
    id: str(o.id, `${at}.id`), role, kind, kindLabel: str(o.kindLabel, `${at}.kindLabel`), name, team,
    state: opt(o.state, `${at}.state`, (s, a) => oneOf(s, a, STATES)),
    figure: opt(o.figure, `${at}.figure`, figure),
    evidence: list(o.evidence, `${at}.evidence`, evidence),
    atRisk: opt(o.atRisk, `${at}.atRisk`, atRisk),
    beyond: opt(o.beyond, `${at}.beyond`, (b, a) => {
      const bo = obj(b, a, FIELDS.Beyond);
      return { upstream: int(bo.upstream, `${a}.upstream`), downstream: int(bo.downstream, `${a}.downstream`) };
    }),
    detail: opt(o.detail, `${at}.detail`, detail),
    box: opt(o.box, `${at}.box`, (b, a) => {
      const bo = obj(b, a, FIELDS.Box);
      return { side: oneOf(bo.side, `${a}.side`, SIDES), continues: bool(bo.continues, `${a}.continues`) };
    }),
  };
}

function edge(v: unknown, at: string): Edge {
  const o = obj(v, at, FIELDS.Edge);
  return { id: str(o.id, `${at}.id`), from: str(o.from, `${at}.from`), to: str(o.to, `${at}.to`), flow: oneOf(o.flow, `${at}.flow`, FLOWS) };
}

export function decodeJourney(v: unknown): Journey {
  const o = obj(v, 'journey', FIELDS.Journey);
  return {
    root: str(o.root, 'root'), direction: oneOf(o.direction, 'direction', DIRECTIONS), depth: depth(o.depth),
    observedAt: date(o.observedAt, 'observedAt'), hops: list(o.hops, 'hops', decodeHop), edges: list(o.edges, 'edges', edge),
  };
}

export function decodeChange(v: unknown): Change {
  const o = obj(v, 'change', FIELDS.Change);
  return {
    after: int(o.after, 'after'), observedAt: date(o.observedAt, 'observedAt'),
    hops: list(o.hops, 'hops', decodeHop), edges: list(o.edges, 'edges', edge),
  };
}

export function decodeSummaries(v: unknown): Summaries {
  const o = obj(v, 'summaries', FIELDS.Summaries);
  return {
    observedAt: date(o.observedAt, 'observedAt'),
    journeys: list(o.journeys, 'journeys', (s, at): Summary => {
      const so = obj(s, at, FIELDS.Summary);
      const role = oneOf(so.role, `${at}.role`, SUMMARY_ROLES);
      const kind = oneOf(so.kind, `${at}.kind`, KINDS);
      const name = str(so.name, `${at}.name`);
      const team = str(so.team, `${at}.team`);
      hopRules(so, at, role, kind, name, team);
      return {
        id: str(so.id, `${at}.id`), role, kind, kindLabel: str(so.kindLabel, `${at}.kindLabel`), name, team,
        state: oneOf(so.state, `${at}.state`, STATES), figure: opt(so.figure, `${at}.figure`, figure),
        atRisk: opt(so.atRisk, `${at}.atRisk`, atRisk),
      };
    }),
  };
}

export function decodeHistory(v: unknown): History {
  const o = obj(v, 'history', FIELDS.History);
  return {
    hop: decodeHop(o.hop, 'hop'), observedAt: date(o.observedAt, 'observedAt'),
    runs: list(o.runs, 'runs', (r, at): HistoryRun => {
      const ro = obj(r, at, FIELDS.HistoryRun);
      return {
        id: str(ro.id, `${at}.id`), start: date(ro.start, `${at}.start`), end: date(ro.end, `${at}.end`),
        state: oneOf(ro.state, `${at}.state`, STATES), rows: opt(ro.rows, `${at}.rows`, int), reason: opt(ro.reason, `${at}.reason`, str),
      };
    }),
  };
}

export function decodeAlive(v: unknown): Alive {
  const o = obj(v, 'alive', FIELDS.Alive);
  return { at: date(o.at, 'at'), everySeconds: int(o.everySeconds, 'everySeconds') };
}

// internal/session writes this one, not internal/journey.
const ME: Fields = { required: { name: 'string', teams: 'list:string', admin: 'bool' }, optional: {} };

export function decodeMe(v: unknown): Me {
  const o = obj(v, 'me', ME);
  return { name: str(o.name, 'name'), teams: list(o.teams, 'teams', str), admin: bool(o.admin, 'admin') };
}
