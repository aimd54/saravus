// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { render } from '@testing-library/react';
import { expect, it } from 'vitest';
import { decodeJourney } from '../api/decode';
import type { Live } from '../api/useJourney';
import { clock } from '../time';
import { LiveIndicator } from './LiveIndicator';

const live = (refreshes: number): Live => ({ status: 'live', refreshes, receivedAt: new Date() });

it('draws a new beat for each refresh, which starts its animation again', () => {
  const { container, rerender } = render(<LiveIndicator live={live(1)} />);
  const first = container.querySelector('.sv-beat');
  expect(first).not.toBeNull();
  rerender(<LiveIndicator live={live(1)} />);
  expect(container.querySelector('.sv-beat')).toBe(first);
  rerender(<LiveIndicator live={live(2)} />);
  expect(container.querySelector('.sv-beat')).not.toBe(first);
});

it('says when the store cannot be reached, with the observation time', () => {
  const j = decodeJourney(JSON.parse(readFileSync(join(__dirname, '../../../internal/demo/testdata/journey.json'), 'utf8')));
  const { container } = render(<LiveIndicator live={{ status: 'unavailable', refreshes: 0, journey: j }} />);
  expect(container.querySelector('.sv-live')).toHaveTextContent(`unavailable · observed ${clock(j.observedAt)}`);
  expect(container.querySelector('.sv-live-unavailable')).not.toBeNull();
});

it('says reconnecting, with the observation time, and nothing of live', () => {
  const j = decodeJourney(JSON.parse(readFileSync(join(__dirname, '../../../internal/demo/testdata/journey.json'), 'utf8')));
  const { container } = render(<LiveIndicator live={{ status: 'reconnecting', refreshes: 3, journey: j, receivedAt: new Date() }} />);
  const el = container.querySelector('.sv-live');
  expect(el).toHaveTextContent(`reconnecting · observed ${clock(j.observedAt)}`);
  expect(el?.textContent).not.toMatch(/live/);
  expect(container.querySelector('.sv-live-reconnecting')).not.toBeNull();
});

it('says that the session ended, with the observation time', () => {
  const j = decodeJourney(JSON.parse(readFileSync(join(__dirname, '../../../internal/demo/testdata/journey.json'), 'utf8')));
  const { container } = render(<LiveIndicator live={{ status: 'expired', refreshes: 0, journey: j }} />);
  expect(container.querySelector('.sv-live-expired')).toHaveTextContent(`session ended · observed ${clock(j.observedAt)}`);
});
