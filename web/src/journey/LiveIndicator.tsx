// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useState } from 'react';
import type { Live } from '../api/useJourney';
import { ago, clock } from '../time';

/** The live dot beats once per refresh. Its words say how fresh the view
 *  is: by the browser's clock while live, by the observation time while
 *  reconnecting, while the store or the identity provider cannot be
 *  reached, once the session has ended, or while the view is frozen. */
export function LiveIndicator({ live, frozen = false }: { live: Live; frozen?: boolean }) {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 1000);
    return () => clearInterval(t);
  }, []);
  const still = frozen && live.status === 'live' && live.journey;
  const words =
    still ? `frozen · observed ${clock(still.observedAt)}`
      : live.status === 'live' && live.receivedAt ? `live · ${ago(live.receivedAt, now)}`
        : live.status === 'reconnecting' && live.journey ? `reconnecting · observed ${clock(live.journey.observedAt)}`
          : live.status === 'unavailable' && live.journey ? `unavailable · observed ${clock(live.journey.observedAt)}`
            : live.status === 'expired' && live.journey ? `session ended · observed ${clock(live.journey.observedAt)}`
              : live.status;
  return (
    <span className={`sv-live sv-live-${still ? 'frozen' : live.status}`} role="status" aria-live="polite">
      <i className="sv-pulse"><i key={live.refreshes} className="sv-beat" /></i>
      {words}
    </span>
  );
}
