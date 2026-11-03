// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';
import { decodeJourney } from './decode';
import { fetchJSON } from './fetchJSON';
import type { Direction, Journey } from './types';

export type LiveStatus = 'loading' | 'live' | 'reconnecting' | 'missing' | 'failed';

export interface Live {
  status: LiveStatus;
  journey?: Journey;
  /** Counts the stream's events, so the live dot beats once per refresh. */
  refreshes: number;
  /** When the last event arrived, by the browser's clock. */
  receivedAt?: Date;
  message?: string;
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
// first journey event starts the count again.
const RETRY_MS = 3000;
const RETRY_MAX_MS = 30000;

/** The journey from id, kept current over Server-Sent Events. A drop keeps
 *  the last journey on screen as "reconnecting"; EventSource reconnects by
 *  itself, and the first event after it returns the view to "live". A
 *  stream that ends for good, by a failed event or a refused connection,
 *  falls back to a plain request for the same journey: that either starts
 *  the stream again or reports why it cannot. After a refused connection
 *  a request that gets no answer, a cut-off answer or a server error
 *  counts as another refusal, so a server that answers neither, such as
 *  one behind a proxy while it restarts, keeps its journey on screen and
 *  is asked again later. State is keyed by the request, so a new request reads "loading"
 *  without a reset inside the effect. */
export function useJourney(id: string, direction: Direction, depth: number, transport: Transport = browser): Live {
  const key = `${id}|${direction}|${depth}`;
  const [state, setState] = useState<{ key: string; live: Live }>({ key: '', live: LOADING });
  const t = useRef(transport);
  useEffect(() => {
    let closed = false;
    let es: EventSource | undefined;
    let refused = 0;
    let retry: ReturnType<typeof setTimeout> | undefined;
    const set = (f: (l: Live) => Live) => setState((s) => ({ key, live: f(s.key === key ? s.live : LOADING) }));
    const path = `/api/v1/journeys/${encodeURIComponent(id)}`;
    const q = `?${new URLSearchParams({ direction, depth: String(depth) })}`;
    const load = () => {
      void fetchJSON(path + q, decodeJourney, t.current.fetch).then((r) => {
        if (closed) return;
        // While the stream is refused, a request that gets no answer, a
        // cut-off answer or a server error is one more refusal: the journey
        // stays on screen and the backoff goes on. An answer the decoder
        // refuses is reported.
        if (r.status === 'failed' && r.cause !== 'decode' && refused > 0) {
          backOff();
          return;
        }
        if (r.status !== 'ok') {
          set((l) => ({ status: r.status, refreshes: l.refreshes, message: r.status === 'failed' ? r.message : undefined }));
          return;
        }
        set((l) => ({ status: refused > 0 ? 'reconnecting' : 'live', journey: r.value, refreshes: l.refreshes, receivedAt: new Date() }));
        follow();
      });
    };
    // The stream has ended for good: the server said why in a failed
    // event, or refused the connect. A plain request gives the answer. The
    // server sends the journey on connect before any failed event, and
    // that event starts the count again, so a failed event's request is
    // reported as it comes.
    const fallBack = (refusedConnect: boolean) => {
      es?.close();
      es = undefined;
      if (refusedConnect) backOff();
      else load();
    };
    const backOff = () => {
      const wait = refused === 0 ? 0 : Math.min(RETRY_MAX_MS, RETRY_MS * 2 ** (refused - 1));
      refused++;
      set((l) => (l.journey ? { ...l, status: 'reconnecting' } : l));
      if (wait === 0) load();
      else retry = setTimeout(load, wait);
    };
    const follow = () => {
      const s = new t.current.EventSource(`${path}/live${q}`);
      es = s;
      s.addEventListener('journey', (ev) => {
        try {
          const next = decodeJourney(JSON.parse((ev as MessageEvent<string>).data));
          refused = 0;
          set((l) => ({ status: 'live', journey: next, refreshes: l.refreshes + 1, receivedAt: new Date() }));
        } catch (e) {
          s.close();
          set((l) => ({ ...l, status: 'failed', message: e instanceof Error ? e.message : String(e) }));
        }
      });
      s.addEventListener('failed', () => fallBack(false));
      s.onerror = () => {
        if (s.readyState === CLOSED) fallBack(true);
        else set((l) => (l.status === 'live' ? { ...l, status: 'reconnecting' } : l));
      };
    };
    load();
    return () => {
      closed = true;
      clearTimeout(retry);
      es?.close();
    };
  }, [key, id, direction, depth]);
  return state.key === key ? state.live : LOADING;
}
