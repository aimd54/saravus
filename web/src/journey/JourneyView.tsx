// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { ReactFlowProvider } from '@xyflow/react';
import { useEffect, useState } from 'react';
import { useJourney, type Transport } from '../api/useJourney';
import { Canvas } from '../graph/Canvas';
import type { LayoutEngine } from '../graph/layout';
import { historyHref, journeyHref, MAX_DEPTH, navigate, parseJourneyParams, type JourneyParams } from '../router';
import { clock } from '../time';
import { Toolbar } from './Toolbar';

export function JourneyView({ id, search, engine, transport }: { id: string; search: URLSearchParams; engine: LayoutEngine; transport?: Transport }) {
  const params = parseJourneyParams(search);
  const { direction, depth, open } = params;
  const live = useJourney(id, direction, depth, transport);
  const [toggled, setToggled] = useState<string>();
  const href = (p: Partial<JourneyParams>) => journeyHref(id, { ...params, ...p });
  const go = (p: Partial<JourneyParams>) => navigate(href(p), { replace: true });

  useEffect(() => {
    try { sessionStorage.setItem('saravus.lastJourney', location.pathname + location.search); } catch { /* storage unavailable */ }
  });

  useEffect(() => {
    if (open.length === 0) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      setToggled(open.filter((o) => live.journey?.hops.find((h) => h.id === o)?.role !== 'collapsed').at(-1));
      navigate(journeyHref(id, { ...params, open: [] }), { replace: true });
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  const j = live.journey;
  const root = j?.hops.find((h) => h.id === j.root);
  const toggle = (hop: string) => {
    setToggled(hop);
    go({ open: open.includes(hop) ? open.filter((o) => o !== hop) : [...open, hop] });
  };

  return (
    <section className="sv-journey">
      <Toolbar root={root} direction={direction} depth={depth} live={live}
        onDirection={(d) => go({ direction: d })} onDepth={(d) => go({ depth: d })} />
      {live.status === 'loading' && <p className="sv-status" role="status">Loading the journey…</p>}
      {live.status === 'missing' && <p className="sv-status" role="status">No hop is named “{id}”. <a href="/">Back to the journeys</a></p>}
      {live.status === 'failed' && <p className="sv-status sv-status-failed" role="status">The journey could not be loaded: {live.message}</p>}
      {j && (
        <div className="sv-stage">
          {/* Over the canvas, so that a banner coming or going moves no card. */}
          <div className="sv-banners">
            {live.status === 'reconnecting' && (
              <p className="sv-banner" role="status">Connection lost. Showing the journey as observed at {clock(j.observedAt)}; reconnecting.</p>
            )}
            {j.hops.length === 1 && j.edges.length === 0 && (
              <p className="sv-banner" role="status">No lineage has been reported for this hop yet.</p>
            )}
          </div>
          <ReactFlowProvider>
            <Canvas journey={j} open={open} toggled={toggled} engine={engine} onToggle={toggle} viewKey={href({})}
              onExpand={depth < MAX_DEPTH ? () => go({ depth: depth + 1 }) : undefined}
              onCauseBeyond={(hop) => {
                // A cause lies upstream of its hop. Only an upstream walk short
                // of the greatest depth gets there by going further.
                if (direction === 'upstream' && depth < MAX_DEPTH) go({ depth: depth + 1 });
                else navigate(journeyHref(hop, { direction: 'upstream', depth: MAX_DEPTH, open: [] }));
              }}
              onHistory={(hop) => navigate(historyHref(hop, href({})))} />
          </ReactFlowProvider>
        </div>
      )}
    </section>
  );
}
