// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// A small router over the History API: three pages and their URLs.

import { useMemo, useSyncExternalStore } from 'react';
import { DIRECTIONS, type Direction } from './api/types';

export type Route = { name: 'home' } | { name: 'journey'; id: string } | { name: 'history'; id: string } | { name: 'notFound' };

export function match(pathname: string): Route {
  if (pathname === '/') return { name: 'home' };
  let m = /^\/journey\/([^/]+)$/.exec(pathname);
  if (m) return idRoute('journey', m[1]!);
  m = /^\/hop\/([^/]+)\/history$/.exec(pathname);
  if (m) return idRoute('history', m[1]!);
  return { name: 'notFound' };
}

// A malformed escape, such as /journey/%E0, names no hop.
function idRoute(name: 'journey' | 'history', escaped: string): Route {
  try {
    return { name, id: decodeURIComponent(escaped) };
  } catch {
    return { name: 'notFound' };
  }
}

export interface JourneyParams {
  direction: Direction;
  depth: number;
  /** The boxes to look past, each as "<side>:<team>". */
  through: string[];
  open: string[];
  /** The groups of hops opened, by the names of web/src/graph/groups.ts. */
  group: string[];
}

export const MAX_DEPTH = 10;
/** How many boxes the server opens for one journey. */
export const MAX_THROUGH = 100;

export function parseJourneyParams(q: URLSearchParams): JourneyParams {
  const d = q.get('direction');
  const direction = (DIRECTIONS as readonly string[]).includes(d ?? '') ? (d as Direction) : 'upstream';
  const n = Number.parseInt(q.get('depth') ?? '3', 10);
  const depth = Number.isNaN(n) ? 3 : Math.min(MAX_DEPTH, Math.max(1, n));
  const open = (q.get('open') ?? '').split(',').filter(Boolean);
  return { direction, depth, through: [...new Set(q.getAll('through').filter(Boolean))].slice(0, MAX_THROUGH), open,
    group: [...new Set(q.getAll('group').filter(Boolean))] };
}

export function journeyHref(id: string, p: JourneyParams): string {
  const q = new URLSearchParams({ direction: p.direction, depth: String(p.depth) });
  for (const t of p.through) q.append('through', t);
  if (p.open.length) q.set('open', p.open.join(','));
  for (const g of p.group) q.append('group', g);
  return `/journey/${encodeURIComponent(id)}?${q}`;
}

export function historyHref(id: string, from: string): string {
  return `/hop/${encodeURIComponent(id)}/history?${new URLSearchParams({ from })}`;
}

/** Where the history page's back link goes: the journey it came from, if
 *  that is a journey path on this origin, else the hop's own journey. */
export function safeReturn(from: string | null, id: string): string {
  if (from && /^\/journey\/[^/]+(\?.*)?$/.test(from)) return from;
  return `/journey/${encodeURIComponent(id)}`;
}

const listeners = new Set<() => void>();

function subscribe(cb: () => void) {
  listeners.add(cb);
  window.addEventListener('popstate', cb);
  return () => {
    listeners.delete(cb);
    window.removeEventListener('popstate', cb);
  };
}

export function navigate(to: string, opts: { replace?: boolean } = {}) {
  if (to === location.pathname + location.search) return;
  if (opts.replace) history.replaceState(null, '', to);
  else history.pushState(null, '', to);
  for (const l of listeners) l();
}

/** Opens a link in this page on a plain click. One with a modifier key or
 *  another button is the browser's, for a new tab or window. */
export function follow(e: Pick<MouseEvent, 'button' | 'ctrlKey' | 'metaKey' | 'shiftKey' | 'altKey' | 'preventDefault'>, to: string) {
  if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  navigate(to);
}

export function useLocation(): URL {
  const href = useSyncExternalStore(subscribe, () => location.pathname + location.search);
  return useMemo(() => new URL(href, location.origin), [href]);
}
