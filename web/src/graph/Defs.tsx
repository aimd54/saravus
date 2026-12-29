// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { FLOWS } from '../api/types';

/** Arrowheads and the other team's hatching, defined once per page. */
export function SharedDefs() {
  return (
    <svg className="sv-defs" width="0" height="0" aria-hidden="true">
      <defs>
        {FLOWS.map((f) => (
          <marker key={f} id={`sv-arrow-${f}`} viewBox="0 0 6 6" refX="5" refY="3" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M0,0 L6,3 L0,6 z" className={`sv-arrow sv-arrow-${f}`} />
          </marker>
        ))}
        <pattern id="sv-hatch" width="8" height="8" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
          <rect width="8" height="8" className="sv-hatch-bg" />
          <rect width="2.5" height="8" className="sv-hatch-line" />
        </pattern>
      </defs>
    </svg>
  );
}
