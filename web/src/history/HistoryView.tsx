// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useState } from 'react';
import { decodeHistory } from '../api/decode';
import { fetchJSON, type Fetched } from '../api/fetchJSON';
import type { History } from '../api/types';
import { Glyph, STATE_WORD } from '../graph/Glyph';
import { navigate, safeReturn } from '../router';
import { stamp } from '../time';

const duration = (s: number) => (s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`);

/** A hop's page of months of runs, with a way back to the journey it was
 *  opened from, open cards included. */
export function HistoryView({ id, from, fetcher = fetch }: { id: string; from: string | null; fetcher?: typeof fetch }) {
  const [r, setR] = useState<Fetched<History>>();
  useEffect(() => {
    void fetchJSON(`/api/v1/hops/${encodeURIComponent(id)}/history`, decodeHistory, fetcher).then(setR);
  }, [id, fetcher]);
  const back = safeReturn(from, id);

  return (
    <section className="sv-history">
      <a href={back} onClick={(e) => { e.preventDefault(); navigate(back); }}>Back to the journey</a>
      {!r && <p className="sv-status" role="status">Loading the history…</p>}
      {r?.status === 'missing' && <p className="sv-status" role="status">No hop is named “{id}”.</p>}
      {(r?.status === 'failed' || r?.status === 'unavailable') && <p className="sv-status sv-status-failed" role="status">The history could not be loaded: {r.message}</p>}
      {r?.status === 'ok' && (
        <>
          <h1>{r.value.hop.name}</h1>
          <p className="sv-muted-line">{r.value.hop.kindLabel.toLowerCase()} · {r.value.hop.team}</p>
          {r.value.runs.length === 0 ? (
            <p className="sv-status">No runs are recorded for this hop.</p>
          ) : (
            <table>
              <thead><tr><th>Started</th><th>State</th><th>Duration</th><th>Rows</th><th>Reason</th></tr></thead>
              <tbody>
                {/* Runs of two jobs may have one ID. */}
                {r.value.runs.map((run, i) => (
                  <tr key={i} className={`sv-st-${run.state}`}>
                    <td className="sv-num">{stamp(run.start)}</td>
                    <td><Glyph state={run.state} /> <b className="sv-word">{STATE_WORD[run.state]}</b></td>
                    <td className="sv-num">{duration(Math.round((run.end.getTime() - run.start.getTime()) / 1000))}</td>
                    <td className="sv-num">{run.rows?.toLocaleString() ?? ''}</td>
                    <td className="sv-mono">{run.reason ?? ''}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </>
      )}
    </section>
  );
}
