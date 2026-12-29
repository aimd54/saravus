// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { ArrowLeft, Waypoints } from 'lucide-react';
import { useEffect, useRef, useState, type CSSProperties, type RefObject } from 'react';
import type { Hop, Side, State } from '../api/types';
import { opens } from '../links';
import { follow } from '../router';
import { ago, figureText } from '../time';
import { useNameFit } from './fit';
import { flatness, foldCorner, padding, rrect, silhouette } from './geometry';
import { Glyph, STATE_WORD } from './Glyph';
import { KindIcon } from './KindIcon';
import { journeyLabel, pastLabel, UNOWNED } from './label';

export interface Ripple { key: number; state: State }

/** What a box's button does, and what came of it. */
export interface Past {
  opened: boolean;
  /** Whether the journey draws a hop past the box. */
  shows: boolean;
  /** Takes the focus as the box is drawn: the button was pressed for this
   *  journey, which replaced the one it was in. */
  focus: boolean;
  onToggle(): void;
}

/** The link to the journey of a hop that an opened box shows. */
export interface Own {
  href: string;
  /** The side of the root that the box lies on. */
  side: Side;
}

export interface CardProps {
  hop: Hop;
  /** The journey's observation time, which relative times are measured at. */
  now: Date;
  zoom: number;
  unfolded: boolean;
  width: number;
  height: number;
  ripple?: Ripple;
  /** '' when the cause lies outside the walk. */
  onSelectCause?: (id: string) => void;
  onExpand?: (side: 'upstream' | 'downstream') => void;
  onHistory?: (id: string) => void;
  /** Only for a box. */
  past?: Past;
  /** Only for a hop that an opened box shows. */
  own?: Own;
}

/** The zoom under which a card carries its state as a badge. */
export const BADGE_BELOW = 0.6;

/** Names shown on each side of the reads and writes line; the rest are
 *  counted, and the full lists belong to the detail page. */
const IO_SHOWN = 3;

const names = (list: string[]) =>
  list.length > IO_SHOWN ? `${list.slice(0, IO_SHOWN).join(', ')} +${list.length - IO_SHOWN} more` : list.join(', ');

export function Card(p: CardProps) {
  const { hop, width: w, height: h } = p;
  const collapsed = hop.role === 'collapsed';
  const state = collapsed ? undefined : hop.state;
  const fit = useNameFit();
  const pad = padding(hop.role);
  const flat = flatness(h);
  const classes = ['sv-node', `sv-role-${hop.role}`, state && `sv-st-${state}`, p.unfolded && 'sv-unfolded'].filter(Boolean).join(' ');
  const figure = figureText(hop.figure, p.now);

  return (
    <div className={classes} style={{ width: w, height: h }}
      data-unfolded={collapsed ? undefined : p.unfolded} data-hop={hop.id}>
      <svg className="sv-sil" width={w + 32} height={h + 32} viewBox={`-16 -16 ${w + 32} ${h + 32}`} aria-hidden="true">
        {p.ripple && state && (
          <path key={p.ripple.key} className={`sv-ripple sv-ripple-${p.ripple.state}`} d={silhouette(hop.role, 0, 0, w, h, flat)}
            style={{ '--sx': (w + 24) / w, '--sy': (h + 24) / h } as CSSProperties} />
        )}
        {hop.atRisk && !collapsed && <path className="sv-ring" d={silhouette(hop.role, -4, -4, w + 8, h + 8, flat)} />}
        <path className="sv-body" d={silhouette(hop.role, 0, 0, w, h, flat)} />
        {hop.role === 'dashboard' && <path className="sv-deco" d={foldCorner(w)} />}
        {collapsed && <path className="sv-hatch" d={rrect(3, 3, w - 6, h - 6, 1)} />}
      </svg>

      {hop.atRisk && !collapsed && (
        <button type="button" className="sv-risk-tab" aria-label="at risk: show the upstream cause"
          onClick={(e) => { e.stopPropagation(); p.onSelectCause?.(hop.atRisk!.cause); }}>
          <ArrowLeft size={9} aria-hidden="true" />at risk
        </button>
      )}

      {state && state !== 'ok' && p.zoom < BADGE_BELOW && (
        <span className="sv-badge" style={{ transform: `scale(${1 / p.zoom})` }}><Glyph state={state} size={14} /></span>
      )}

      {hop.beyond && !collapsed && !p.unfolded && (
        <>
          {hop.beyond.upstream > 0 && (
            <button type="button" className="sv-chip sv-chip-up" aria-label={`${hop.beyond.upstream} more upstream`} disabled={!p.onExpand}
              onClick={(e) => { e.stopPropagation(); p.onExpand?.('upstream'); }}>+{hop.beyond.upstream}</button>
          )}
          {hop.beyond.downstream > 0 && (
            <button type="button" className="sv-chip sv-chip-down" aria-label={`${hop.beyond.downstream} more downstream`} disabled={!p.onExpand}
              onClick={(e) => { e.stopPropagation(); p.onExpand?.('downstream'); }}>+{hop.beyond.downstream}</button>
          )}
        </>
      )}

      {hop.box && p.past && (p.past.opened || hop.box.continues) && (
        <button type="button" className={`sv-chip sv-chip-${hop.box.side === 'upstream' ? 'up' : 'down'}`} autoFocus={p.past.focus}
          aria-label={pastLabel(hop)} aria-expanded={p.past.opened} title={p.past.opened ? 'hide the next hops' : 'show the next hops'}
          onClick={(e) => { e.stopPropagation(); p.past?.onToggle(); }}>{p.past.opened ? '−' : '+'}</button>
      )}

      {p.own && !p.unfolded && (
        <a className={`sv-chip sv-chip-${p.own.side === 'upstream' ? 'up' : 'down'} sv-own`} href={p.own.href} aria-label={journeyLabel(hop)}
          onClick={(e) => follow(e, p.own!.href)}><Waypoints size={9} aria-hidden="true" />journey</a>
      )}

      <div className="sv-compact" style={{ paddingLeft: pad.left, paddingRight: pad.right }} aria-hidden={p.unfolded}>
        <div className="sv-kind"><KindIcon kind={hop.kind} /><span className="sv-kind-label" title={hop.kindLabel}>{hop.kindLabel}</span></div>
        <div className="sv-name" title={hop.name}>{fit(hop.name, w - pad.left - pad.right)}</div>
        <div className="sv-line">
          {collapsed ? (
            <span>{boxLine(hop, p.past)}</span>
          ) : (
            <>
              <Glyph state={state!} />
              <b className="sv-word">{STATE_WORD[state!]}</b>
              <span key={figure} className="sv-num sv-fade">{figure}</span>
            </>
          )}
        </div>
      </div>

      {!collapsed && (
        <div className="sv-full" inert={!p.unfolded} aria-hidden={!p.unfolded}>
          <Full {...p} />
        </div>
      )}
    </div>
  );
}

function boxLine(box: Hop, past?: Past): string {
  if (past?.opened && !past.shows) return 'nothing to show';
  if (past?.opened && box.box?.continues) return 'more not shown';
  return box.team === UNOWNED ? 'no team owns this part' : 'owns this part';
}

/** True while el's content is taller than el. Measured whenever el or one
 *  of its children changes size (the tween resizes the card, a font
 *  loading resizes the lines), and again when the hop changes. */
function useOverflows(ref: RefObject<HTMLElement | null>, on: boolean, hop: Hop): boolean {
  const [overflows, setOverflows] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!on || !el) return;
    const ro = new ResizeObserver(() => setOverflows(el.scrollHeight > el.clientHeight));
    ro.observe(el);
    for (const c of el.children) ro.observe(c);
    return () => ro.disconnect();
  }, [ref, on, hop]);
  return on && overflows;
}

function Full({ hop, now, unfolded, onHistory, own }: CardProps) {
  const d = hop.detail;
  const isJob = hop.role === 'job';
  const main = useRef<HTMLDivElement>(null);
  const scrolls = useOverflows(main, unfolded, hop);
  return (
    <>
      {/* Everything above the links scrolls, if it must, inside the card,
          and the links stay in sight below. Only while it scrolls does it
          take the wheel from the canvas (nowheel) and a place in the Tab
          order, named, so the keyboard can scroll it too; otherwise the
          wheel over the card zooms the canvas. */}
      <div ref={main} className={scrolls ? 'sv-full-main nodrag nopan nowheel' : 'sv-full-main nodrag nopan'}
        {...(scrolls && { role: 'group', 'aria-label': `${hop.name}, details`, tabIndex: 0 })}>
        <div className="sv-full-head">
          <span className="sv-kind"><KindIcon kind={hop.kind} size={12} />{hop.kindLabel}</span>
          <span className="sv-team">{hop.team}</span>
        </div>
        <div className="sv-full-name">{hop.name}</div>
        <div className="sv-full-status">
          <Glyph state={hop.state!} size={12} />
          <StatusLine state={hop.state!} status={d?.status} />
        </div>
        {d?.reason && <div className="sv-reason sv-mono">{d.reason}</div>}
        {d && d.runs.length > 0 && (
          <>
            <div className="sv-label">Last {d.runs.length} runs</div>
            <div className="sv-bars" role="img" aria-label={`last ${d.runs.length} runs: ${d.runs.map((r) => r.state).join(', ')}`}>
              {/* A bar's height is the run's duration; a run that was not ok
                  also carries its state's glyph, so the state never rests on
                  the bar's colour alone. */}
              {d.runs.map((r, i) => (
                <span key={i} className="sv-run">
                  {r.state !== 'ok' && <Glyph state={r.state} size={8} />}
                  <i className={`sv-bar sv-bar-${r.state}`} style={{ height: Math.min(20, Math.max(6, r.durationSeconds / 24)) }} />
                </span>
              ))}
            </div>
          </>
        )}
        {d?.cadence && <div className="sv-cadence">{d.cadence}</div>}
        {d && d.numbers.length > 0 && (
          <dl className="sv-numbers">
            {d.numbers.map((n) => (
              <div key={n.label}><dt>{n.label}</dt><dd className={n.machine ? 'sv-mono' : 'sv-num'}>{n.value}</dd></div>
            ))}
          </dl>
        )}
        {hop.evidence.length > 0 && (
          <ul className="sv-evidence">
            {hop.evidence.map((e, i) => (
              <li key={i}><span className="sv-source">{e.source}</span> {ago(e.observedAt, now)}: {e.summary}</li>
            ))}
          </ul>
        )}
        {d && (d.inputs.length > 0 || d.outputs.length > 0) && (
          <div className="sv-io">
            {d.inputs.length > 0 && (
              <span className="sv-io-side"><span className="sv-io-label">{isJob ? 'reads' : 'written by'}</span> {names(d.inputs)}</span>
            )}
            {/* Between the sides, so a count is never read as the next side's. */}
            {d.inputs.length > 0 && d.outputs.length > 0 && <span className="sv-io-sep"> · </span>}
            {d.outputs.length > 0 && (
              <span className="sv-io-side"><span className="sv-io-label">{isJob ? 'writes' : 'read by'}</span> {names(d.outputs)}</span>
            )}
          </div>
        )}
      </div>
      <div className="sv-links">
        {d?.links.filter((l) => opens(l.url)).map((l, i) => <a key={i} href={l.url} target="_blank" rel="noreferrer">{l.label}</a>)}
        {own && <a href={own.href} aria-label={journeyLabel(hop)} onClick={(e) => follow(e, own.href)}>Journey</a>}
        <button type="button" onClick={(e) => { e.stopPropagation(); onHistory?.(hop.id); }}>Full history</button>
      </div>
    </>
  );
}

// The state said once: a status that opens with the state's word, as in
// "Failed at 02:14", lends it that word; any other follows the word.
function StatusLine({ state, status }: { state: State; status?: string }) {
  const word = STATE_WORD[state];
  const lead = status?.slice(0, word.length);
  if (status && lead!.toLowerCase() === word && !/^\p{L}/u.test(status.slice(word.length))) {
    return <span><b className="sv-word">{lead}</b>{status.slice(word.length)}</span>;
  }
  return (
    <>
      <b className="sv-word">{word}</b>
      {status && <span>{status}</span>}
    </>
  );
}
