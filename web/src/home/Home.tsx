// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { ArrowLeft } from 'lucide-react';
import { useEffect, useState } from 'react';
import { decodeSummaries } from '../api/decode';
import { fetchJSON } from '../api/fetchJSON';
import type { Me, Summaries } from '../api/types';
import { Glyph, STATE_WORD } from '../graph/Glyph';
import { KindIcon } from '../graph/KindIcon';
import { journeyHref, navigate } from '../router';
import { figureText, isOld, oldText } from '../time';

/** The team's dashboards and end tables, worst first, with search. */
export function Home({ fetcher = fetch, focusSearch = false, me }: { fetcher?: typeof fetch; focusSearch?: boolean; me?: Me }) {
  const [list, setList] = useState<Summaries | 'loading' | string>('loading');
  const [serverAt, setServerAt] = useState<Date>();
  const [q, setQ] = useState('');
  useEffect(() => {
    void fetchJSON('/api/v1/journeys', decodeSummaries, fetcher).then((r) => {
      if (r.status === 'ok') setServerAt(r.at);
      setList(r.status === 'ok' ? r.value : r.status === 'failed' || r.status === 'unavailable' ? r.message : 'missing');
    });
  }, [fetcher]);

  if (list === 'loading') return <p className="sv-status" role="status">Loading the journeys…</p>;
  if (typeof list === 'string') return <p className="sv-status sv-status-failed" role="status">The journeys could not be loaded: {list}</p>;
  if (me && !me.admin && me.teams.length === 0) {
    return (
      <section className="sv-home">
        <h1>Journeys</h1>
        <p className="sv-status">You are logged in as {me.name}, but none of your groups names a team, so there is no journey to show.
          Whoever manages your groups can add you to a team.</p>
      </section>
    );
  }
  const needle = q.trim().toLowerCase();
  const shown = list.journeys.filter((s) => !needle || s.name.toLowerCase().includes(needle) || s.team.toLowerCase().includes(needle));

  return (
    <section className="sv-home">
      <h1>Journeys</h1>
      {serverAt && isOld(list.observedAt, serverAt) && <p className="sv-banner" role="status">{oldText(list.observedAt)}</p>}
      <input type="search" aria-label="Search journeys" placeholder="Search dashboards and tables" value={q}
        autoFocus={focusSearch} onChange={(e) => setQ(e.target.value)} />
      {shown.length === 0 ? (
        <p className="sv-status">No journey matches “{q}”.</p>
      ) : (
        <ul>
          {shown.map((s) => {
            const href = journeyHref(s.id, { direction: 'upstream', depth: 3, through: [], open: [], group: [] });
            return (
              <li key={s.id} className={`sv-st-${s.state}`}>
                <a href={href} onClick={(e) => { e.preventDefault(); navigate(href); }}>
                  <Glyph state={s.state} /><b className="sv-word">{STATE_WORD[s.state]}</b>
                  <span className="sv-home-title">
                    <span className="sv-home-name">{s.name}</span>
                    {/* Ranked after the late ones by its upstream; dashes mean at risk. */}
                    {s.atRisk && <span className="sv-home-risk"><ArrowLeft size={9} aria-hidden="true" />at risk</span>}
                  </span>
                  <span className="sv-home-kind"><KindIcon kind={s.kind} />{s.kindLabel.toLowerCase()}</span>
                  <span className="sv-home-team">{s.team}</span>
                  <span className="sv-num">{figureText(s.figure, list.observedAt)}</span>
                </a>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
