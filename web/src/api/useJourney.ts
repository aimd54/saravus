// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useRef, useState } from 'react';
import { applyChange } from './change';
import { decodeAlive, decodeChange, decodeJourney } from './decode';
import { ask, type FailureCause } from './fetchJSON';
import { browser as page, logIn } from './session';
import type { Direction, Journey } from './types';

export type LiveStatus = 'loading' | 'live' | 'reconnecting' | 'unavailable' | 'missing' | 'failed' | 'expired';

export interface Live {
  status: LiveStatus;
  journey?: Journey;
  /** Counts the stream's events, so the live dot beats once per refresh. */
  refreshes: number;
  /** When the last event arrived, by the browser's clock. */
  receivedAt?: Date;
  message?: string;
  /** Why the request of a journey that failed did. */
  cause?: FailureCause;
  /** The server's time, from its last alive event. */
  serverAt?: Date;
}

export interface Transport { fetch: typeof fetch; EventSource: typeof EventSource }

const browser: Transport = { fetch: (...a) => fetch(...a), EventSource: globalThis.EventSource };

const LOADING: Live = { status: 'loading', refreshes: 0 };

// EventSource.CLOSED: the connection is over and will not be retried.
const CLOSED = 2;

// After a refused connect the plain request is made again at once, then
// after 3 s, 6 s and so on up to 30 s, starting from the server's retry
// interval. A server whose plain request works while its stream is refused,
// as behind a proxy that blocks streams, is then not asked in a loop. The
// first journey event starts the count again. A store that cannot be
// reached is asked again on the same schedule.
const RETRY_MS = 3000;
const RETRY_MAX_MS = 30000;

// A stream that sends nothing for this many of its alive intervals is
// taken as stopped. Until its first alive event, the server's default
// interval is assumed.
const SILENT_INTERVALS = 2.5;
const DEFAULT_ALIVE_S = 10;

/** The journey from id, kept current over Server-Sent Events. A drop keeps
 *  the last journey on screen as "reconnecting"; EventSource reconnects by
 *  itself, and the first event after it returns the view to "live". A
 *  stream that falls silent, sending neither journeys nor alive events, is
 *  closed and counted as a refused connection, so a stream that never
 *  delivers reads "reconnecting" even while plain requests answer. A stream that ends for good, by a
 *  failed event or a refused connection, falls back to a plain request
 *  for the same journey: that either starts the stream again or reports
 *  why it cannot. After a refused connection a request that gets no
 *  answer, a cut-off answer or a server error counts as another refusal,
 *  so a server that answers neither, such as one behind a proxy while it
 *  restarts, keeps its journey on screen and is asked again later. A store
 *  that cannot be reached keeps the journey on screen as "unavailable".
 *  When the session ends, the journey stays on screen as "expired" and
 *  nothing more is asked; with no journey yet, the page leaves to log in.
 *  After the stream's first journey come the changes to it; when one is
 *  missing, the journey is asked for again.
 *  State is keyed by the request, so a new request reads "loading"
 *  without a reset inside the effect. */
export function useJourney(id: string, direction: Direction, depth: number, transport: Transport = browser, through: readonly string[] = []): Live {
  const q = `?${new URLSearchParams([['direction', direction], ['depth', String(depth)], ...through.map((t) => ['through', t])])}`;
  const key = `${id}|${q}`;
  const [state, setState] = useState<{ key: string; live: Live }>({ key: '', live: LOADING });
  const t = useRef(transport);
  useEffect(() => {
    let closed = false;
    let es: EventSource | undefined;
    let refused = 0;
    // Whether this request's journey is on screen.
    let shown = false;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let quiet: ReturnType<typeof setTimeout> | undefined;
    let aliveS = DEFAULT_ALIVE_S;
    const set = (f: (l: Live) => Live) => setState((s) => ({ key, live: f(s.key === key ? s.live : LOADING) }));
    const path = `/api/v1/journeys/${encodeURIComponent(id)}`;
    const load = () => {
      void ask(`${path}${q}&marks=1`, decodeJourney, t.current.fetch).then((r) => {
        if (closed) return;
        // Nothing more is asked without a session. A journey stays on
        // screen, for the person to log in when they choose.
        if (r.status === 'expired') {
          if (shown && !page.leaving) set((l) => ({ ...l, status: 'expired', message: undefined }));
          else logIn();
          return;
        }
        if (r.status === 'unavailable') {
          set((l) => ({ ...l, status: 'unavailable', message: r.message }));
          later();
          return;
        }
        // While the stream is refused, a request that gets no answer, a
        // cut-off answer or a server error is one more refusal: the journey
        // stays on screen and the backoff goes on. An answer the decoder
        // refuses is reported.
        if (r.status === 'failed' && r.cause !== 'decode' && refused > 0) {
          backOff();
          return;
        }
        if (r.status !== 'ok') {
          shown = false;
          set((l) => ({ status: r.status, refreshes: l.refreshes, ...(r.status === 'failed' && { message: r.message, cause: r.cause }) }));
          return;
        }
        shown = true;
        set((l) => ({ status: refused > 0 ? 'reconnecting' : 'live', journey: r.value, refreshes: l.refreshes, receivedAt: new Date(), serverAt: l.serverAt }));
        follow();
      });
    };
    // The stream has ended for good: the server said why in a failed
    // event, or refused the connect. A plain request gives the answer. The
    // server sends the journey on connect before any failed event, and
    // that event starts the count again, so a failed event's request is
    // reported as it comes.
    const fallBack = (refusedConnect: boolean) => {
      clearTimeout(quiet);
      es?.close();
      es = undefined;
      if (refusedConnect) backOff();
      else load();
    };
    // later asks again: at once the first time, then after 3 s, doubling.
    const later = () => {
      const wait = refused === 0 ? 0 : Math.min(RETRY_MAX_MS, RETRY_MS * 2 ** (refused - 1));
      refused++;
      if (wait === 0) load();
      else retry = setTimeout(load, wait);
    };
    const backOff = () => {
      set((l) => (l.journey ? { ...l, status: 'reconnecting' } : l));
      later();
    };
    // Each event shows the stream is there; silence past the limit means
    // it has stopped without closing, as a server that hangs does. Silence
    // counts as a refusal, so the view reads live again only once the
    // stream sends a journey.
    const heard = () => {
      clearTimeout(quiet);
      quiet = setTimeout(() => fallBack(true), aliveS * SILENT_INTERVALS * 1000);
    };
    const fail = (s: EventSource, e: unknown) => {
      clearTimeout(quiet);
      s.close();
      set((l) => ({ ...l, status: 'failed', message: e instanceof Error ? e.message : String(e) }));
    };
    const follow = () => {
      const s = new t.current.EventSource(`${path}/live${q}&changes=1&marks=1`);
      es = s;
      // The journey as this connection has told it, and its changes so far.
      let built: Journey | undefined;
      let changes = 0;
      heard();
      const show = (j: Journey) => {
        built = j;
        refused = 0;
        shown = true;
        heard();
        set((l) => ({ status: 'live', journey: j, refreshes: l.refreshes + 1, receivedAt: new Date(), serverAt: l.serverAt }));
      };
      s.addEventListener('journey', (ev) => {
        try {
          const next = decodeJourney(JSON.parse((ev as MessageEvent<string>).data));
          changes = 0;
          show(next);
        } catch (e) {
          fail(s, e);
        }
      });
      s.addEventListener('change', (ev) => {
        try {
          const c = decodeChange(JSON.parse((ev as MessageEvent<string>).data));
          const next = built && c.after === changes ? applyChange(built, c) : undefined;
          // One was missed: the whole journey is asked for again.
          if (!next) return fallBack(false);
          changes++;
          show(next);
        } catch (e) {
          fail(s, e);
        }
      });
      s.addEventListener('alive', (ev) => {
        try {
          const alive = decodeAlive(JSON.parse((ev as MessageEvent<string>).data));
          aliveS = alive.everySeconds;
          heard();
          set((l) => ({ ...l, serverAt: alive.at }));
        } catch (e) {
          fail(s, e);
        }
      });
      s.addEventListener('failed', () => fallBack(false));
      s.onerror = () => {
        built = undefined;
        if (s.readyState === CLOSED) fallBack(true);
        else set((l) => (l.status === 'live' ? { ...l, status: 'reconnecting' } : l));
      };
    };
    load();
    return () => {
      closed = true;
      clearTimeout(retry);
      clearTimeout(quiet);
      es?.close();
    };
  }, [key, id, q]);
  return state.key === key ? state.live : LOADING;
}
