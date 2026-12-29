// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { ReactFlowProvider } from '@xyflow/react';
import { useEffect, useState } from 'react';
import { loginHref } from '../api/session';
import type { Journey } from '../api/types';
import { useJourney, type Live, type Transport } from '../api/useJourney';
import { Canvas } from '../graph/Canvas';
import { groupId } from '../graph/groups';
import { leadsOn, nothingPast, throughOf } from '../graph/label';
import type { LayoutEngine } from '../graph/layout';
import { historyHref, journeyHref, MAX_DEPTH, navigate, parseJourneyParams, type JourneyParams } from '../router';
import { clock, isOld, oldText } from '../time';
import { missingFrom, sameContent } from './freeze';
import { Toolbar } from './Toolbar';

/** The server's message as the start of a sentence. */
const sentence = (m = 'the store cannot be reached') => m.charAt(0).toUpperCase() + m.slice(1);

/** Whether an upstream journey reaches hop without going through a box. */
function walkedTo(j: Journey, hop: string): boolean {
  const boxes = new Set(j.hops.filter((h) => h.role === 'collapsed').map((h) => h.id));
  const seen = new Set([j.root]);
  for (const id of seen) for (const e of j.edges) if (e.to === id && !boxes.has(e.from)) seen.add(e.from);
  return seen.has(hop);
}

/** Why a freeze ended by itself. The page cannot tell a hop that left the
 *  journey from one the person may no longer see, and says only what it
 *  knows. */
const ENDED = {
  gone: 'The freeze has ended: the journey could not be read again.',
  hop: 'The freeze has ended: a hop it showed is no longer in the journey.',
  refused: 'The freeze has ended: reading a value it showed is now refused.',
  part: 'The freeze has ended: part of what it showed is no longer in the journey.',
};

/** A journey held on screen, for the walk it was frozen on. */
interface Held {
  walk: string;
  journey: Journey;
  refreshes: number;
  /** The last journey compared with the one held. */
  seen: Journey;
  /** Whether one of those said something else. */
  changed: boolean;
}

/** How long the view says that it is current again. */
const RESUMED_MS = 5000;

export function JourneyView({ id, search, engine, transport }: { id: string; search: URLSearchParams; engine: LayoutEngine; transport?: Transport }) {
  const params = parseJourneyParams(search);
  const { direction, depth, through, open, group } = params;
  const latest = useJourney(id, direction, depth, transport, through);
  // The stream goes on behind a frozen view, so resuming has the latest
  // state and any warning about the stream shows at once. Each journey it
  // brings is compared with the one held before anything is drawn: a frozen
  // view keeps nothing that the latest journey no longer has.
  const walk = journeyHref(id, { ...params, open: [], group: [] });
  const [held, setHeld] = useState<Held>();
  const [ended, setEnded] = useState<{ walk: string; why: keyof typeof ENDED }>();
  if (ended && ended.walk !== walk) setEnded(undefined);
  if (held && held.walk !== walk) setHeld(undefined);
  else if (held && held.seen !== latest.journey) {
    const next = latest.journey;
    // A request that got no answer says nothing of the journey.
    const why = next ? missingFrom(held.journey, next) : latest.cause === 'network' ? undefined : 'gone';
    if (why) {
      setHeld(undefined);
      setEnded({ walk, why });
    } else if (next) setHeld({ ...held, seen: next, changed: held.changed || !sameContent(held.journey, next) });
  }
  const frozen = held?.walk === walk;
  const live: Live = frozen ? { ...latest, journey: held.journey, refreshes: held.refreshes } : latest;
  // Said of the journey the server sends now, which a frozen view does not
  // show.
  const old = latest.status === 'live' && latest.journey && latest.serverAt && isOld(latest.journey.observedAt, latest.serverAt)
    ? latest.journey.observedAt : undefined;
  const [resumed, setResumed] = useState(false);
  useEffect(() => {
    if (!resumed) return;
    const t = setTimeout(() => setResumed(false), RESUMED_MS);
    return () => clearTimeout(t);
  }, [resumed]);
  const [toggled, setToggled] = useState<string>();
  // The box whose button was last pressed. The journey it asks for is drawn
  // on a new canvas, which gives the button its focus back.
  const [pressed, setPressed] = useState<string>();
  const href = (p: Partial<JourneyParams>) => journeyHref(id, { ...params, ...p });
  const go = (p: Partial<JourneyParams>) => {
    setPressed(undefined);
    navigate(href(p), { replace: true });
  };

  useEffect(() => {
    try { sessionStorage.setItem('saravus.lastJourney', location.pathname + location.search); } catch { /* storage unavailable */ }
  });

  useEffect(() => {
    if (open.length === 0 && group.length === 0) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      setToggled(open.filter((o) => live.journey?.hops.find((h) => h.id === o)?.role !== 'collapsed').at(-1) ?? group.map(groupId).at(-1));
      navigate(journeyHref(id, { ...params, open: [], group: [] }), { replace: true });
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  const j = live.journey;
  const root = j?.hops.find((h) => h.id === j.root);
  const toggleFreeze = () => {
    setHeld(frozen || !j ? undefined : { walk, journey: j, refreshes: live.refreshes, seen: j, changed: false });
    setEnded(undefined);
    setResumed(frozen);
  };
  const toggle = (hop: string) => {
    setToggled(hop);
    go({ open: open.includes(hop) ? open.filter((o) => o !== hop) : [...open, hop] });
  };

  const toggleGroup = (name: string) => {
    setToggled(groupId(name));
    go({ group: group.includes(name) ? group.filter((g) => g !== name) : [...group, name] });
  };

  const goThrough = (box: string) => {
    go({ through: through.includes(box) ? through.filter((t) => t !== box) : [...through, box] });
    setPressed(box);
  };
  const empty = j?.hops.filter((h) => through.includes(throughOf(h)) && !leadsOn(h, j.edges)) ?? [];

  return (
    <section className="sv-journey">
      <Toolbar root={root} direction={direction} depth={depth} live={live} frozen={frozen} onFreeze={toggleFreeze}
        onDirection={(d) => go({ direction: d })} onDepth={(d) => go({ depth: d })} />
      {ended && !j && <p className="sv-status" role="status">{ENDED[ended.why]}</p>}
      {live.status === 'loading' && <p className="sv-status" role="status">Loading the journey…</p>}
      {live.status === 'missing' && !j && <p className="sv-status" role="status">No hop is named “{id}”. <a href="/">Back to the journeys</a></p>}
      {live.status === 'failed' && !j && <p className="sv-status sv-status-failed" role="status">The journey could not be loaded: {live.message}</p>}
      {live.status === 'unavailable' && !j && <p className="sv-status sv-status-failed" role="status">{sentence(live.message)}; trying again.</p>}
      {j && (
        <ReactFlowProvider>
          <Canvas journey={j} open={open} toggled={toggled} engine={engine} onToggle={toggle} groups={group} onGroup={toggleGroup} viewKey={href({})}
            through={through} pressed={pressed} onThrough={goThrough}
            journeyOf={(hop) => journeyHref(hop, { direction, depth, through: [], open: [], group: [] })}
            banners={<>
              {/* Always there, so that a change of its words is announced. */}
              <div role="status">
                {frozen && (
                  <p className="sv-banner">
                    {`Frozen. Showing the journey as observed at ${clock(j.observedAt)}. ${held.changed ? 'Newer data is available.' : 'No change has arrived since.'}`}
                  </p>
                )}
                {ended && <p className="sv-banner">{ENDED[ended.why]}</p>}
                {old && <p className="sv-banner">{oldText(old)}</p>}
                {resumed && live.status === 'live' && !old && <p className="sv-banner">Resumed. The view is current again.</p>}
              </div>
              {live.status === 'failed' && <p className="sv-banner" role="status">The journey could not be loaded: {live.message}</p>}
              {live.status === 'reconnecting' && (
                <p className="sv-banner" role="status">Connection lost. Showing the journey as observed at {clock(j.observedAt)}; reconnecting.</p>
              )}
              {live.status === 'unavailable' && (
                <p className="sv-banner" role="status">{sentence(live.message)}. Showing the journey as observed at {clock(j.observedAt)}; trying again.</p>
              )}
              {live.status === 'expired' && (
                <p className="sv-banner" role="status">Your session has ended. Showing the journey as observed at {clock(j.observedAt)}. <a href={loginHref()}>Log in again</a></p>
              )}
              {empty.map((h) => <p key={h.id} className="sv-banner" role="status">{nothingPast(h)}</p>)}
              {j.hops.length === 1 && j.edges.length === 0 && (
                <p className="sv-banner" role="status">No lineage has been reported for this hop yet.</p>
              )}
            </>}
            onExpand={depth < MAX_DEPTH ? () => go({ depth: depth + 1 }) : undefined}
            onCauseBeyond={(hop) => {
              // A cause lies upstream of its hop. Only an upstream walk short
              // of the greatest depth gets there by going further, and not
              // from a hop past a box, which no depth goes on from.
              if (direction === 'upstream' && depth < MAX_DEPTH && walkedTo(j, hop)) go({ depth: depth + 1 });
              else navigate(journeyHref(hop, { direction: 'upstream', depth: MAX_DEPTH, through: [], open: [], group: [] }));
            }}
            onHistory={(hop) => navigate(historyHref(hop, href({})))} />
        </ReactFlowProvider>
      )}
    </section>
  );
}
