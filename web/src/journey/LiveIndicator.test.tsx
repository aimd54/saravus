// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { render } from '@testing-library/react';
import { expect, it } from 'vitest';
import type { Live } from '../api/useJourney';
import { LiveIndicator } from './LiveIndicator';

const live = (refreshes: number): Live => ({ status: 'live', refreshes, receivedAt: new Date() });

it('beats once per refresh: each refresh draws a new beat, which plays its animation', () => {
  const { container, rerender } = render(<LiveIndicator live={live(1)} />);
  const first = container.querySelector('.sv-beat');
  expect(first).not.toBeNull();
  rerender(<LiveIndicator live={live(1)} />);
  expect(container.querySelector('.sv-beat')).toBe(first);
  rerender(<LiveIndicator live={live(2)} />);
  expect(container.querySelector('.sv-beat')).not.toBe(first);
});
