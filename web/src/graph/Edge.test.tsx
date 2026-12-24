// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { Position } from '@xyflow/react';
import { render } from '@testing-library/react';
import { expect, it } from 'vitest';
import type { Flow } from '../api/types';
import { EdgeShape, FlowEdge } from './Edge';

const draw = (flow: Flow) => render(<svg><EdgeShape path="M0,0 C50,0 50,40 100,40" mid={{ x: 50, y: 20 }} flow={flow} /></svg>).container;

it('idle is a plain line', () => {
  const c = draw('idle');
  expect(c.querySelector('.sv-edge-idle .sv-edge-line')).toHaveAttribute('marker-end', 'url(#sv-arrow-idle)');
  expect(c.querySelector('.sv-drops')).toBeNull();
  expect(c.querySelector('.sv-xmark')).toBeNull();
});

it('flowing carries droplets', () => {
  const c = draw('flowing');
  expect(c.querySelector('.sv-drops')).toHaveAttribute('d', 'M0,0 C50,0 50,40 100,40');
  expect(c.querySelector('.sv-edge-line')).toHaveAttribute('marker-end', 'url(#sv-arrow-flowing)');
});

it('a missing write carries ✕ at its middle', () => {
  const c = draw('missing');
  expect(c.querySelector('.sv-xmark')).toHaveAttribute('transform', 'translate(50,20)');
  expect(c.querySelector('.sv-drops')).toBeNull();
});

const into = (toJob: boolean, sourceY: number) => {
  const ends = { sourceX: 0, sourceY, targetX: 33, targetY: 0, sourcePosition: Position.Right, targetPosition: Position.Left };
  const { container } = render(<svg><FlowEdge id="e" source="a" target="b" data={{ flow: 'idle', toJob }} {...ends} /></svg>);
  return container.querySelector('.sv-edge-line')!.getAttribute('d')!;
};

it('edges into a job share one straight run to its notch', () => {
  for (const y of [-128, 0, 128]) expect(into(true, y)).toMatch(/ 21,0 H33$/);
});

it('an edge into any other card curves to its side', () => {
  expect(into(false, 128)).toMatch(/ 33,0$/);
});
