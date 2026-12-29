// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { isGlyph } from '../test/shapes';
import { clock } from '../time';
import { Home } from './Home';

const body = readFileSync(join(__dirname, '../../../internal/demo/testdata/summaries.json'), 'utf8');
const ok = (async () => new Response(body)) as typeof fetch;
const sent = (JSON.parse(body) as { journeys: { name: string }[] }).journeys.map((j) => j.name);

it('lists journeys worst first and links each', async () => {
  render(<Home fetcher={ok} />);
  const items = await screen.findAllByRole('listitem');
  // The server ranks the list; the home keeps its order.
  expect(items.map((li) => li.querySelector('.sv-home-name')?.textContent)).toEqual(sent);
  const first = items[0]!;
  expect(isGlyph(first.querySelector('[data-glyph]'), 'failed', 11)).toBe(true);
  expect(within(first).getByText('failed')).toHaveClass('sv-word');
  expect(within(first).getByText('Weekly churn')).toBeInTheDocument();
  expect(within(first).getByText('dashboard')).toHaveClass('sv-home-kind');
  expect(within(first).getByText('team-care')).toHaveClass('sv-home-team');
  const link = screen.getByRole('link', { name: /Daily revenue/ });
  expect(link).toHaveAttribute('href', '/journey/daily-revenue-dashboard?direction=upstream&depth=3');
});

it('marks each journey at risk, so the ranking reads', async () => {
  render(<Home fetcher={ok} />);
  const items = await screen.findAllByRole('listitem');
  const atRisk = (JSON.parse(body) as { journeys: { atRisk?: object }[] }).journeys.map((j) => !!j.atRisk);
  expect(atRisk).toContain(true);
  expect(atRisk).toContain(false);
  items.forEach((li, i) => {
    const cue = li.querySelector('.sv-home-risk');
    if (atRisk[i]) {
      expect(cue, `row ${i}`).toHaveTextContent(/^at risk$/);
      expect(within(li).getByRole('link')).toHaveAccessibleName(/at risk/);
    } else {
      expect(cue, `row ${i}`).toBeNull();
    }
  });
});

it('searches by name or team', async () => {
  render(<Home fetcher={ok} />);
  await screen.findAllByRole('listitem');
  const box = screen.getByRole('searchbox', { name: 'Search journeys' });
  await userEvent.type(box, 'team-care');
  expect(screen.getAllByRole('listitem').every((li) => li.textContent!.includes('team-care'))).toBe(true);
  await userEvent.clear(box);
  await userEvent.type(box, 'Revenue');
  expect(screen.getAllByRole('listitem').map((li) => li.querySelector('.sv-home-name')?.textContent)).toEqual(['Daily revenue']);
  await userEvent.clear(box);
  await userEvent.type(box, 'zzz');
  expect(screen.queryAllByRole('listitem')).toHaveLength(0);
  expect(screen.getByText('No journey matches “zzz”.')).toBeInTheDocument();
});

it('says when the list cannot load', async () => {
  render(<Home fetcher={(async () => new Response('', { status: 503 })) as typeof fetch} />);
  await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('The journeys could not be loaded'));
});

it('says when the store cannot be reached', async () => {
  render(<Home fetcher={(async () => new Response('{"error":"the store cannot be reached"}', { status: 503 })) as typeof fetch} />);
  expect(await screen.findByText('The journeys could not be loaded: the store cannot be reached')).toBeInTheDocument();
});

it('says why someone in no team sees nothing', async () => {
  const none = (async () => new Response('{"observedAt":"2026-12-20T10:00:00Z","journeys":[]}')) as typeof fetch;
  const { rerender } = render(<Home fetcher={none} me={{ name: 'alice', teams: [], admin: false }} />);
  expect(await screen.findByText(/You are logged in as alice, but none of your groups names a team/)).toBeInTheDocument();
  rerender(<Home fetcher={none} me={{ name: 'alice', teams: ['team-sales'], admin: false }} />);
  expect(screen.queryByText(/none of your groups/)).toBeNull();
  rerender(<Home fetcher={none} me={{ name: 'alice', teams: [], admin: true }} />);
  expect(screen.queryByText(/none of your groups/)).toBeNull();
});

it('says that its data is old by the server\'s time', async () => {
  const seen = Date.parse((JSON.parse(body) as { observedAt: string }).observedAt);
  const at = (s: number) => (async () => new Response(body, { headers: { Date: new Date(seen + s * 1000).toUTCString() } })) as typeof fetch;
  const { rerender } = render(<Home fetcher={at(300)} />);
  await screen.findAllByRole('listitem');
  expect(screen.queryByText(/^This may be out of date/)).toBeNull();
  rerender(<Home fetcher={at(301)} />);
  expect(await screen.findByText(`This may be out of date: what was recorded after ${clock(new Date(seen))} may be missing.`)).toHaveAttribute('role', 'status');
});
