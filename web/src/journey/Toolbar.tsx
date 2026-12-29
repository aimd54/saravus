// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { Pause, Play, RefreshCw, Snowflake } from 'lucide-react';
import type { Direction, Hop } from '../api/types';
import type { Live } from '../api/useJourney';
import { useMotion } from '../motion/Motion';
import { MAX_DEPTH } from '../router';
import { LiveIndicator } from './LiveIndicator';

const LABELS: Record<Direction, string> = { upstream: 'Upstream', both: 'Both', downstream: 'Downstream' };

export function Toolbar(p: { root?: Hop; direction: Direction; depth: number; live: Live; frozen: boolean;
  onFreeze(): void; onDirection(d: Direction): void; onDepth(d: number): void }) {
  const motion = useMotion();
  return (
    <header className="sv-toolbar">
      <span className="sv-crumb">Journey · <b>{p.root?.name ?? '…'}</b></span>
      {p.root && <span className="sv-chip-static">{p.root.kindLabel.toLowerCase()}</span>}
      <div className="sv-seg" role="group" aria-label="direction">
        {(Object.keys(LABELS) as Direction[]).map((d) => (
          <button key={d} type="button" aria-pressed={d === p.direction} onClick={() => p.onDirection(d)}>{LABELS[d]}</button>
        ))}
      </div>
      <div className="sv-depth" role="group" aria-label="depth">
        <button type="button" aria-label="less depth" disabled={p.depth <= 1} onClick={() => p.onDepth(p.depth - 1)}>−</button>
        <span className="sv-num">depth {p.depth}</span>
        <button type="button" aria-label="more depth" disabled={p.depth >= MAX_DEPTH} onClick={() => p.onDepth(p.depth + 1)}>+</button>
      </div>
      <button type="button" className={p.frozen ? 'sv-freeze sv-freeze-on' : 'sv-freeze'} disabled={!p.live.journey} onClick={p.onFreeze}>
        {p.frozen ? <RefreshCw size={11} aria-hidden="true" /> : <Snowflake size={11} aria-hidden="true" />}{p.frozen ? 'resume' : 'freeze'}
      </button>
      <button type="button" className="sv-motion" aria-pressed={!motion.paused} onClick={motion.toggle}>
        {motion.paused ? <Play size={11} aria-hidden="true" /> : <Pause size={11} aria-hidden="true" />}motion
      </button>
      <LiveIndicator live={p.live} frozen={p.frozen} />
    </header>
  );
}
