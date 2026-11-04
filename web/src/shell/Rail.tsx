// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { List, Moon, Route as RouteIcon, Search, Sun } from 'lucide-react';
import { useState } from 'react';
import { navigate, type Route } from '../router';
import { Mark } from './Mark';
import { applyTheme, initialTheme, type Theme } from './theme';

function lastJourney(): string | null {
  try { return sessionStorage.getItem('saravus.lastJourney'); } catch { return null; }
}

export function Rail({ route }: { route: Route }) {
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
        disabled={!last} onClick={() => last && navigate(last)}><RouteIcon size={17} aria-hidden="true" /></button>
      <button type="button" aria-label="Journeys" aria-current={route.name === 'home' ? 'page' : undefined}
        onClick={() => navigate('/')}><List size={17} aria-hidden="true" /></button>
      <button type="button" className="sv-rail-theme" aria-label={theme === 'dark' ? 'Light theme' : 'Dark theme'} onClick={flip}>
        {theme === 'dark' ? <Sun size={17} aria-hidden="true" /> : <Moon size={17} aria-hidden="true" />}
      </button>
    </nav>
  );
}
