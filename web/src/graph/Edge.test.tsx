// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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

const along = (toJob: boolean, flow: Flow = 'idle') => {
  const ends = { sourceX: 0, sourceY: 0, targetX: 205, targetY: 100, sourcePosition: Position.Right, targetPosition: Position.Left };
  const route = [{ x: 0, y: 0 }, { x: 40, y: 0 }, { x: 40, y: 100 }, { x: 200, y: 100 }];
  return render(<svg><FlowEdge id="e" source="a" target="b" data={{ flow, toJob, route }} {...ends} /></svg>).container;
};

it("a routed edge ends where its card's side is, in a job's notch", () => {
  expect(along(true).querySelector('.sv-edge-line')!.getAttribute('d')).toBe('M0,0 L24,0 Q40,0 40,16 L40,84 Q40,100 56,100 L205,100');
});

it('a routed edge carries its arrow, droplets and ✕ as a curve does', () => {
  const flowing = along(false, 'flowing');
  expect(flowing.querySelector('.sv-drops')!.getAttribute('d')).toBe(flowing.querySelector('.sv-edge-line')!.getAttribute('d'));
  expect(flowing.querySelector('.sv-edge-line')).toHaveAttribute('marker-end', 'url(#sv-arrow-flowing)');
  expect(along(false, 'missing').querySelector('.sv-xmark')).toHaveAttribute('transform', 'translate(122.5,100)');
});

it('the line of several edges counts the missing writes, and is dashed only when all are', () => {
  const some = render(<svg><EdgeShape path="M0,0 H9" mid={{ x: 5, y: 0 }} flow="flowing" count={260} missing={12} /></svg>).container;
  expect(some.querySelector('.sv-xmark')).toHaveTextContent('12');
  expect(some.querySelector('.sv-edge-flowing .sv-drops')).not.toBeNull();
  const all = render(<svg><EdgeShape path="M0,0 H9" mid={{ x: 5, y: 0 }} flow="missing" count={13} missing={13} /></svg>).container;
  expect(all.querySelector('.sv-edge-missing .sv-xmark')).toHaveTextContent('13');
  expect(all.querySelectorAll('.sv-xmark')).toHaveLength(1);
  const none = render(<svg><EdgeShape path="M0,0 H9" mid={{ x: 5, y: 0 }} flow="idle" count={13} missing={0} /></svg>).container;
  expect(none.querySelector('.sv-xmark')).toBeNull();
});
