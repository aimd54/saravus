// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useMe } from './api/useMe';
import type { LayoutEngine } from './graph/layout';
import { HistoryView } from './history/HistoryView';
import { Home } from './home/Home';
import { JourneyView } from './journey/JourneyView';
import { MotionProvider } from './motion/Motion';
import { match, useLocation } from './router';
import { Rail } from './shell/Rail';

export function App({ engine }: { engine: LayoutEngine }) {
  const url = useLocation();
  const route = match(url.pathname);
  const me = useMe();
  return (
    <MotionProvider>
      <div className="sv-app">
        <Rail route={route} me={me} />
        <main className="sv-main">
          {route.name === 'home' && <Home focusSearch={url.searchParams.has('search')} me={me} />}
          {route.name === 'journey' && <JourneyView key={route.id} id={route.id} search={url.searchParams} engine={engine} />}
          {route.name === 'history' && <HistoryView id={route.id} from={url.searchParams.get('from')} />}
          {route.name === 'notFound' && <p className="sv-status" role="status">There is no page here. <a href="/">Back to the journeys</a></p>}
        </main>
      </div>
    </MotionProvider>
  );
}
