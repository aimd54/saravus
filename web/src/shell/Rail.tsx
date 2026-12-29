// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { CodeXml, List, LogOut, Moon, Search, Sun, Waypoints } from 'lucide-react';
import { useState } from 'react';
import { logOut } from '../api/session';
import type { Me } from '../api/types';
import { navigate, type Route } from '../router';
import { Mark } from './Mark';
import { applyTheme, initialTheme, type Theme } from './theme';

function lastJourney(): string | null {
  try { return sessionStorage.getItem('saravus.lastJourney'); } catch { return null; }
}

function describe(me: Me): string {
  if (me.admin) return `${me.name}, admin`;
  return me.teams.length ? `${me.name}, ${me.teams.join(', ')}` : `${me.name}, in no team`;
}

export function Rail({ route, me }: { route: Route; me?: Me }) {
  const [refused, setRefused] = useState(false);
  const [theme, setTheme] = useState<Theme>(initialTheme);
  const flip = () => {
    const t = theme === 'dark' ? 'light' : 'dark';
    applyTheme(t);
    setTheme(t);
  };
  // On a journey, the current journey is the page itself: the view stores
  // its URL only after this has rendered.
  const last = route.name === 'journey' ? location.pathname + location.search : lastJourney();
  return (
    <nav className="sv-rail" aria-label="saravus">
      <a href="/" className="sv-rail-mark" onClick={(e) => { e.preventDefault(); navigate('/'); }}><Mark size={26} /></a>
      <button type="button" aria-label="Search" onClick={() => {
        navigate('/?search=1');
        // On the list already, nothing mounts to take the focus.
        document.querySelector<HTMLElement>('input[type="search"]')?.focus();
      }}><Search size={17} aria-hidden="true" /></button>
      <button type="button" aria-label="Current journey" aria-current={route.name === 'journey' ? 'page' : undefined}
        disabled={!last} onClick={() => last && navigate(last)}><Waypoints size={17} aria-hidden="true" /></button>
      <button type="button" aria-label="Journeys" aria-current={route.name === 'home' ? 'page' : undefined}
        onClick={() => navigate('/')}><List size={17} aria-hidden="true" /></button>
      <a href="/source" className="sv-rail-source" aria-label="Source code" title="Source code" target="_blank" rel="noreferrer">
        <CodeXml size={17} aria-hidden="true" /></a>
      <button type="button" aria-label={theme === 'dark' ? 'Light theme' : 'Dark theme'} onClick={flip}>
        {theme === 'dark' ? <Sun size={17} aria-hidden="true" /> : <Moon size={17} aria-hidden="true" />}
      </button>
      {me && (
        <button type="button" aria-label={`Log out ${describe(me)}`} title={refused ? 'The logout failed; try again' : `Log out ${describe(me)}`}
          onClick={() => void logOut().then((ok) => setRefused(!ok))}><LogOut size={17} aria-hidden="true" /></button>
      )}
      {refused && <span role="alert" className="sv-visually-hidden">The logout failed; try again</span>}
    </nav>
  );
}
