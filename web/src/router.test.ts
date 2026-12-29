// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import { follow, historyHref, journeyHref, match, navigate, parseJourneyParams, safeReturn } from './router';

describe('routes', () => {
  it.each([
    ['/', { name: 'home' }],
    ['/journey/daily-revenue-dashboard', { name: 'journey', id: 'daily-revenue-dashboard' }],
    ['/journey/a%2Fb', { name: 'journey', id: 'a/b' }],
    ['/hop/daily-revenue/history', { name: 'history', id: 'daily-revenue' }],
    ['/elsewhere', { name: 'notFound' }],
    ['/journey/%E0', { name: 'notFound' }],
    ['/hop/%E0/history', { name: 'notFound' }],
  ])('%s', (path, want) => expect(match(path)).toEqual(want));
});

describe('journey parameters', () => {
  it('default to upstream, depth 3, nothing open', () => {
    expect(parseJourneyParams(new URLSearchParams(''))).toEqual({ direction: 'upstream', depth: 3, through: [], open: [], group: [] });
  });
  it('round-trip through the URL', () => {
    const href = journeyHref('x', { direction: 'both', depth: 5, through: ['upstream:a&b', 'downstream:c'], open: ['a', 'b c'], group: ['0badcafe', '12345678'] });
    expect(href).toBe('/journey/x?direction=both&depth=5&through=upstream%3Aa%26b&through=downstream%3Ac&open=a%2Cb+c&group=0badcafe&group=12345678');
    expect(parseJourneyParams(new URL(href, 'http://h').searchParams)).toEqual({ direction: 'both', depth: 5, through: ['upstream:a&b', 'downstream:c'], open: ['a', 'b c'], group: ['0badcafe', '12345678'] });
  });
  it('name each box once, and no more than the server opens', () => {
    const q = new URLSearchParams();
    for (let i = 0; i < 101; i++) for (const t of ['', `upstream:t${i}`, `upstream:t${i}`]) q.append('through', t);
    expect(parseJourneyParams(q).through).toEqual(Array.from({ length: 100 }, (_, i) => `upstream:t${i}`));
  });
  it('name each opened group once', () => {
    expect(parseJourneyParams(new URLSearchParams('group=a&group=&group=b&group=a')).group).toEqual(['a', 'b']);
  });
  it('clamp what they cannot use', () => {
    expect(parseJourneyParams(new URLSearchParams('direction=sideways&depth=99'))).toEqual({ direction: 'upstream', depth: 10, through: [], open: [], group: [] });
    expect(parseJourneyParams(new URLSearchParams('depth=0'))).toMatchObject({ depth: 1 });
  });
});

describe('returning from history', () => {
  it('keeps a journey path', () => {
    const from = '/journey/x?open=daily-revenue';
    expect(safeReturn(new URL(historyHref('daily-revenue', from), 'http://h').searchParams.get('from'), 'daily-revenue')).toBe(from);
  });
  it('refuses anything else', () => {
    for (const from of ['https://evil.internal/journey/x', '//evil.internal/journey/x', '/elsewhere', null]) {
      expect(safeReturn(from, 'daily-revenue')).toBe('/journey/daily-revenue');
    }
  });
});

describe('navigate', () => {
  it('adds a history entry for a new address and none for the one already open', () => {
    history.replaceState(null, '', '/');
    navigate('/?search=1');
    const entries = history.length;
    expect(location.search).toBe('?search=1');
    navigate('/?search=1');
    expect(history.length).toBe(entries);
    navigate('/');
    expect(history.length).toBe(entries + 1);
  });
});

describe('follow', () => {
  const click = (init: MouseEventInit = {}) => {
    history.replaceState(null, '', '/');
    const e = new MouseEvent('click', { cancelable: true, ...init });
    follow(e, '/journey/x');
    return { here: location.pathname, prevented: e.defaultPrevented };
  };
  it('opens a plain click in this page', () => {
    expect(click()).toEqual({ here: '/journey/x', prevented: true });
  });
  it.each([{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }])('leaves %o to the browser', (init) => {
    expect(click(init)).toEqual({ here: '/', prevented: false });
  });
});
