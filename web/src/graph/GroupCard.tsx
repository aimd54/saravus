// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { ArrowLeft, Layers, Search } from 'lucide-react';
import { useState, type CSSProperties, type ReactNode } from 'react';
import type { Hop, State } from '../api/types';
import { useFresh } from './arrivals';
import { BADGE_BELOW, Card, type Ripple } from './Card';
import { useNameFit } from './fit';
import { CARD, COLUMNS, FRAME, frameSize, GROUP, PAGE, rrect, silhouette } from './geometry';
import { Glyph, STATE_WORD } from './Glyph';
import { countOf, states, worstFirst, type Group } from './groups';
import { hopLabel } from './label';

export interface GroupCardProps {
  group: Group;
  /** The journey's observation time, which relative times are measured at. */
  now: Date;
  zoom: number;
  /** The size on this frame. The members show once it is past a closed card's. */
  width: number;
  height: number;
  ripple?: Ripple;
  /** The members' own ripples. */
  ripples: Readonly<Record<string, Ripple>>;
  /** The members unfolded in a card of their own. */
  unfolded: ReadonlySet<string>;
  /** The ID of the text that says what Enter does on a member. */
  memberHelp: string;
  onToggle(): void;
  /** '' when the cause lies outside the walk; from is the member at risk. */
  onSelectCause(cause: string, from: string): void;
}

export function GroupCard(p: GroupCardProps) {
  const { group, width: w, height: h } = p;
  const open = w > GROUP.width;
  const worst = worstFirst(group.members)[0]!;
  const state = worst.state!;
  // A cause is told of a group only when it holds for all of it.
  const risk = group.members.every((m) => m.atRisk) ? worst : undefined;
  const outline = (grow: number, by = 0) => (open ? rrect(by - grow, by - grow, w + 2 * grow, h + 2 * grow, 9 + grow)
    : silhouette(group.role, by - grow, by - grow, w + 2 * grow, h + 2 * grow));
  return (
    <div className={`sv-many ${open ? `sv-frame sv-frame-${state}` : `sv-group sv-st-${state}`}`} style={{ width: w, height: h }} data-group={group.name} data-group-open={open}>
      <svg className="sv-sil" width={w + 32} height={h + 32} viewBox={`-16 -16 ${w + 32} ${h + 32}`} aria-hidden="true">
        {!open && <GroupRipple ripple={p.ripple} d={outline(0)} />}
        {risk && <path className="sv-ring" d={outline(4)} />}
        {!open && [8, 4].map((by) => <path key={by} className="sv-stack" d={outline(0, by)} />)}
        <path className="sv-body" d={outline(0)} />
      </svg>
      {risk && (
        <button type="button" className="sv-risk-tab" aria-label="at risk: show the upstream cause"
          onClick={(e) => { e.stopPropagation(); p.onSelectCause(risk.atRisk!.cause, risk.id); }}>
          <ArrowLeft size={9} aria-hidden="true" />at risk
        </button>
      )}
      {state !== 'ok' && p.zoom < BADGE_BELOW && (
        <span className="sv-badge" style={{ transform: `scale(${1 / p.zoom})` }}><Glyph state={state} size={14} /></span>
      )}
      {open ? <Members {...p} /> : <Face {...p} worst={worst} />}
    </div>
  );
}

function GroupRipple({ ripple, d }: { ripple?: Ripple; d: string }) {
  const fresh = useFresh(ripple);
  if (!fresh) return null;
  const { width: w, height: h } = GROUP;
  return <path key={fresh.key} className={`sv-ripple sv-ripple-${fresh.state}`} d={d} style={{ '--sx': (w + 24) / w, '--sy': (h + 24) / h } as CSSProperties} />;
}

const teamsOf = (g: Group) => {
  const teams = new Set(g.members.map((m) => m.team));
  return teams.size > 1 ? `${teams.size} teams` : [...teams][0]!;
};

/** The neighbours a greater depth would show. Two members can count the same
 *  one, so the card gives no number. */
const beyondOf = (g: Group) => (['upstream', 'downstream'] as const).filter((side) => g.members.some((m) => (m.beyond?.[side] ?? 0) > 0))
  .map((side) => `more ${side}`).join(', ');

/** The hops of a count: those in one state, or at risk. */
type Only = State | 'risk';
const isIn = (m: Hop, only: Only) => (only === 'risk' ? !!m.atRisk : m.state === only);

/** How many hops are in each state, and how many are at risk when not all are.
 *  With onPick each count is a button that shows only its hops, or all again. */
function Counts({ group, picked, onPick }: { group: Group; picked?: Only; onPick?(only: Only | undefined): void }) {
  const risky = group.members.filter((m) => m.atRisk).length;
  const count = (only: Only, text: ReactNode) => (onPick
    ? <button key={only} type="button" className={`sv-count sv-count-${only}`} aria-pressed={picked === only} onClick={() => onPick(picked === only ? undefined : only)}>{text}</button>
    : <span key={only} className={`sv-count sv-count-${only}`}>{text}</span>);
  return (
    <div className="sv-counts">
      {states(group).map(({ state, count: n }) => count(state, <><Glyph state={state} /><b>{n} {STATE_WORD[state]}</b></>))}
      {risky > 0 && risky < group.members.length && count('risk', `${risky} at risk`)}
    </div>
  );
}

/** Room for the name of the worst member, in the 13 pixels the fitter
 *  measures in, for text drawn at 11.5. */
const NAME_ROOM = ((GROUP.width - 34) * 13) / 11.5;

/** The closed card: how many, in which states, and the worst by name. */
function Face({ group, worst, onToggle }: GroupCardProps & { worst: Hop }) {
  const fit = useNameFit();
  const kinds = new Set(group.members.map((m) => m.kindLabel));
  const word = worst.state === 'ok' ? '' : `${STATE_WORD[worst.state!]}: `;
  return (
    <>
      <div className={`sv-face sv-face-${group.role}`}>
        <div className="sv-kind"><Layers size={10} aria-hidden="true" /><span className="sv-kind-label">{kinds.size > 1 ? `${kinds.size} kinds` : [...kinds][0]}</span>
          <span className="sv-face-beyond">{beyondOf(group)}</span></div>
        <div className="sv-name sv-face-name">{countOf(group)}<span className="sv-face-teams">{teamsOf(group)}</span></div>
        <Counts group={group} />
        {word && <div className="sv-face-worst" title={worst.name}>{word}<b>{fit(worst.name, NAME_ROOM - word.length * 6.5)}</b></div>}
      </div>
      <button type="button" className="sv-chip sv-group-open" aria-expanded={false} aria-label={`show the ${countOf(group)}`} title="show them"
        onClick={(e) => { e.stopPropagation(); onToggle(); }}>+</button>
    </>
  );
}

/** The open card: a head, and a page of the members, or of those that a name or
 *  a count asks for. The order is made when the card opens, when the page is
 *  turned and at each search. An update changes a card where it
 *  is, takes out one that left and puts a new one last. */
function Members(p: GroupCardProps) {
  const { group, width } = p;
  const [order, setOrder] = useState(() => worstFirst(group.members).map((m) => m.id));
  const [wanted, setPage] = useState(0);
  const [find, setFind] = useState('');
  const [only, setOnly] = useState<Only>();
  const byId = new Map(group.members.map((m) => [m.id, m]));
  const known = new Set(order);
  // A count that no hop has any more is not on screen, and asks for nothing.
  const picked = only && group.members.some((m) => isIn(m, only)) ? only : undefined;
  const all = [...order.flatMap((id) => byId.get(id) ?? []), ...group.members.filter((m) => !known.has(m.id))]
    .filter((m) => m.name.toLowerCase().includes(find.toLowerCase()) && (!picked || isIn(m, picked)));
  const last = Math.max(0, Math.ceil(all.length / PAGE) - 1);
  const page = Math.min(wanted, last);
  const shown = all.slice(page * PAGE, (page + 1) * PAGE);
  const turn = (to: number) => {
    setOrder(worstFirst(group.members).map((m) => m.id));
    setPage(to);
  };
  // In step with the size, from a closed card's to the open one's.
  const grown = (width - GROUP.width) / (frameSize(group.members.length).width - GROUP.width);
  return (
    <div className="sv-members" style={{ opacity: grown }}>
      <div className="sv-members-head" style={{ height: FRAME.head }}>
        <div><b className="sv-members-count">{countOf(group)}</b> {teamsOf(group)}<span className="sv-face-beyond">{beyondOf(group)}</span></div>
        <div className="sv-members-tools">
          <label className="sv-members-find nodrag nopan"><Search size={10} aria-hidden="true" />
            <input type="text" value={find} placeholder="Find by name" aria-label="find by name" autoComplete="off" spellCheck={false}
              onChange={(e) => { setFind(e.target.value); turn(0); }} /></label>
          <button type="button" onClick={(e) => { e.stopPropagation(); p.onToggle(); }}>close</button>
        </div>
        <Counts group={group} picked={picked} onPick={(o) => { setOnly(o); turn(0); }} />
        <div className="sv-members-tools">
          <span role="status">{all.length > 0 ? `${page * PAGE + 1} to ${page * PAGE + shown.length} of ${all.length}` : 'none found'}</span>
          {/* Not disabled at either end, which would drop the focus. */}
          <button type="button" aria-disabled={page === 0} onClick={() => page > 0 && turn(page - 1)}>previous</button>
          <button type="button" aria-disabled={page === last} onClick={() => page < last && turn(page + 1)}>next</button>
        </div>
      </div>
      <div className="sv-members-page" style={{ gridTemplateColumns: `repeat(${COLUMNS}, ${CARD.width}px)`, gap: FRAME.gap, paddingLeft: FRAME.side }}>
        {shown.map((m) => <Member key={m.id} {...p} hop={m} />)}
      </div>
    </div>
  );
}

function Member({ hop, now, zoom, ripples, unfolded, memberHelp, onSelectCause }: GroupCardProps & { hop: Hop }) {
  const ripple = useFresh(ripples[hop.id]);
  const out = unfolded.has(hop.id);
  return (
    <div role="group" tabIndex={0} className={out ? 'sv-member sv-member-out' : 'sv-member'} data-member={hop.id}
      aria-label={hopLabel(hop, out)} aria-describedby={memberHelp}>
      <Card hop={{ ...hop, beyond: undefined }} now={now} zoom={zoom} unfolded={false} width={CARD.width} height={CARD.height}
        ripple={ripple} onSelectCause={(cause) => onSelectCause(cause, hop.id)} />
    </div>
  );
}
