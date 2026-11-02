// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import ELK from 'elkjs/lib/elk.bundled.js';
import { beforeEach, expect, it } from 'vitest';
import type { Transport } from '../api/useJourney';
import { elkEngine } from '../graph/layout';
import { MotionProvider } from '../motion/Motion';
import { useLocation } from '../router';
import { JourneyView } from './JourneyView';

const body = readFileSync(join(__dirname, '../../../internal/demo/testdata/journey.json'), 'utf8');

class FakeSource {
  static last: FakeSource;
  onerror: (() => void) | null = null;
  constructor() { FakeSource.last = this; }
  addEventListener() {}
  close() {}
}

const transport: Transport = {
  fetch: (async () => new Response(body)) as typeof fetch,
  EventSource: FakeSource as unknown as typeof EventSource,
};

const engine = elkEngine(new ELK());

// Reads the URL as the app does, so a navigation re-renders the view.
function Routed() {
  const url = useLocation();
  return <JourneyView id="daily-revenue-dashboard" search={url.searchParams} engine={engine} transport={transport} />;
}

const view = () => render(<MotionProvider><Routed /></MotionProvider>);

beforeEach(() => history.replaceState(null, '', '/journey/daily-revenue-dashboard?direction=upstream&depth=5'));

it('shows the journey and drives the URL', async () => {
  const { container } = view();
  await waitFor(() => expect(container.querySelectorAll('[data-hop]')).toHaveLength(9));
  expect(screen.getByText('Daily revenue', { selector: 'b' })).toBeInTheDocument();
  await userEvent.click(screen.getByRole('button', { name: 'Both' }));
  expect(location.search).toContain('direction=both');
  await userEvent.click(screen.getByRole('button', { name: 'less depth' }));
  expect(location.search).toContain('depth=4');
});

it('unfolds into the URL and folds on Esc', async () => {
  const { container } = view();
  await waitFor(() => expect(container.querySelector('[data-hop="daily-revenue"]')).not.toBeNull());
  fireEvent.click(container.querySelector('[data-hop="daily-revenue"] .sv-name')!);
  expect(new URL(location.href).searchParams.get('open')).toBe('daily-revenue');
  fireEvent.keyDown(window, { key: 'Escape' });
  expect(new URL(location.href).searchParams.get('open')).toBeNull();
});

it('keeps the journey on screen while reconnecting', async () => {
  const { container } = view();
  await waitFor(() => expect(container.querySelectorAll('[data-hop]')).toHaveLength(9));
  act(() => FakeSource.last.onerror?.());
  expect(screen.getByText(/Connection lost\. Showing the journey as observed at/)).toBeInTheDocument();
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
});
