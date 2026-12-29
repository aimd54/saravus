// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// The journey API's documents, as internal/journey defines them.

export const DIRECTIONS = ['upstream', 'both', 'downstream'] as const;
export const ROLES = ['dataset', 'job', 'dashboard', 'collapsed'] as const;
export const KINDS = ['table', 'topic', 'batch', 'stream', 'dashboard', 'team'] as const;
export const STATES = ['ok', 'late', 'failed', 'unknown'] as const;
export const FLOWS = ['idle', 'flowing', 'missing'] as const;

/** The sides of the root a box can lie on. */
export const SIDES = ['upstream', 'downstream'] as const satisfies readonly Direction[];

export type Direction = (typeof DIRECTIONS)[number];
export type Side = (typeof SIDES)[number];
export type Role = (typeof ROLES)[number];
export type Kind = (typeof KINDS)[number];
export type State = (typeof STATES)[number];
export type Flow = (typeof FLOWS)[number];

/** The kinds each role allows, as internal/journey's validation has them. */
export const KINDS_BY_ROLE: Record<Role, readonly Kind[]> = {
  dataset: ['table', 'topic'], job: ['batch', 'stream'], dashboard: ['dashboard'], collapsed: ['team'],
};

/** The roles the home view lists: dashboards and end tables. */
export const SUMMARY_ROLES = ['dataset', 'dashboard'] as const satisfies readonly Role[];

export interface Figure { text: string; since?: Date }
export interface Evidence { source: string; observedAt: Date; summary: string }
export interface Run { state: State; durationSeconds: number }
/** refused, failed: its value says why its read has no answer. */
export interface KeyNumber { label: string; value: string; machine: boolean; refused?: boolean; failed?: boolean }
/** A live read of a hop that has no answer: refused, or failed otherwise. */
export interface NoAnswer { from: string; refused: boolean }
export interface Link { label: string; url: string }

export interface Detail {
  status: string;
  reason?: string;
  runs: Run[];
  cadence?: string;
  numbers: KeyNumber[];
  inputs: string[];
  outputs: string[];
  links: Link[];
  noAnswer?: NoAnswer[];
}

export interface Hop {
  id: string;
  role: Role;
  kind: Kind;
  kindLabel: string;
  name: string;
  team: string;
  /** Absent only on a collapsed box. */
  state?: State;
  figure?: Figure;
  evidence: Evidence[];
  /** cause is '' when the cause lies outside the walk. */
  atRisk?: { cause: string };
  beyond?: { upstream: number; downstream: number };
  detail?: Detail;
  /** Only on a collapsed box: its side of the root, and whether hops one
   *  may see lie past it that the journey does not draw. */
  box?: { side: Side; continues: boolean };
}

export interface Edge { id: string; from: string; to: string; flow: Flow }

export interface Journey {
  root: string;
  direction: Direction;
  depth: number;
  observedAt: Date;
  hops: Hop[];
  edges: Edge[];
}

/** What differs in an open journey from what its stream sent before. */
export interface Change {
  /** How many changes the stream sent before it, since the whole journey. */
  after: number;
  observedAt: Date;
  hops: Hop[];
  edges: Edge[];
}

export interface Summary {
  id: string; role: Role; kind: Kind; kindLabel: string; name: string; team: string; state: State; figure?: Figure;
  /** cause names the late or failed hop upstream of this one. */
  atRisk?: { cause: string };
}
export interface Summaries { observedAt: Date; journeys: Summary[] }

/** Who is logged in. */
export interface Me { name: string; teams: string[]; admin: boolean }

export interface HistoryRun { id: string; start: Date; end: Date; state: State; rows?: number; reason?: string }
export interface History { hop: Hop; observedAt: Date; runs: HistoryRun[] }

/** What the live stream sends between journeys, so a quiet stream can be
 *  told from a stopped one. */
export interface Alive { at: Date; everySeconds: number }
