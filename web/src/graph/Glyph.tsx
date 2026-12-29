// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { State } from '../api/types';

export const STATE_WORD: Record<State, string> = { ok: 'ok', late: 'late', failed: 'failed', unknown: 'unknown' };

// One shape per state, so a state never relies on colour alone: a filled
// dot, a triangle with "!", a diamond, a hollow ring.
export function Glyph({ state, size = 11 }: { state: State; size?: number }) {
  return (
    <svg className={`sv-glyph sv-glyph-${state}`} width={size} height={size} viewBox="0 0 12 12" aria-hidden="true" data-glyph={state}>
      {state === 'ok' && <circle cx="6" cy="6" r="4.3" className="sv-g-fill" />}
      {state === 'late' && (
        <>
          <path d="M6 0.9 L11.3 10.6 H0.7 Z" className="sv-g-fill" strokeLinejoin="round" />
          <rect x="5.35" y="4" width="1.3" height="3.6" rx=".5" className="sv-g-cut" />
          <rect x="5.35" y="8.3" width="1.3" height="1.3" rx=".5" className="sv-g-cut" />
        </>
      )}
      {state === 'failed' && <path d="M6 0.3 L11.7 6 L6 11.7 L0.3 6 Z" className="sv-g-fill" />}
      {state === 'unknown' && <circle cx="6" cy="6" r="4" className="sv-g-ring" strokeWidth="1.6" />}
    </svg>
  );
}
