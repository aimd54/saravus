// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Figure } from './api/types';

/** The time from since to now, in the card's short words. */
export function ago(since: Date, now: Date): string {
  const s = Math.max(0, Math.round((now.getTime() - since.getTime()) / 1000));
  if (s < 60) return `${s} s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min ago`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h} h ago`;
  return `${Math.floor(h / 24)} d ago`;
}

/** A card's figure, with its time measured at the journey's observation. */
export function figureText(f: Figure | undefined, now: Date): string {
  if (!f) return '';
  return [f.text, f.since && ago(f.since, now)].filter(Boolean).join(' ');
}

const clockFormat = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' });
const dayFormat = new Intl.DateTimeFormat(undefined, { year: 'numeric', month: 'short', day: '2-digit', hour: '2-digit', minute: '2-digit' });

const OLD_MS = 5 * 60 * 1000;

/** Whether what was observed is over five minutes behind the server's time. */
export const isOld = (observed: Date, now: Date) => now.getTime() - observed.getTime() > OLD_MS;

/** A time of day, for "observed at". */
export const clock = (d: Date) => clockFormat.format(d);
/** A date and time, for the history table. */
export const stamp = (d: Date) => dayFormat.format(d);

/** What a view says of data that is old. */
export const oldText = (observed: Date) => `This may be out of date: what was recorded after ${clock(observed)} may be missing.`;
