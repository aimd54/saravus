// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { getBezierPath, type Edge, type EdgeProps } from '@xyflow/react';
import type { Flow } from '../api/types';
import { NOTCH_RUN } from './geometry';
import type { Point } from './layout';
import { middle, roundedPath } from './routes';

export type FlowEdgeType = Edge<{ flow: Flow; toJob?: boolean; route?: readonly Point[] }, 'flow'>;

/** An edge: idle, data flowing (accent with droplets), or a missing write
 *  (dashed, with ✕ at its middle). */
export function EdgeShape({ path, mid, flow }: { path: string; mid: { x: number; y: number }; flow: Flow }) {
  return (
    <g className={`sv-edge sv-edge-${flow}`}>
      <path className="sv-edge-line" d={path} markerEnd={`url(#sv-arrow-${flow})`} />
      {flow === 'flowing' && <path className="sv-drops" d={path} />}
      {flow === 'missing' && (
        <g className="sv-xmark" transform={`translate(${mid.x},${mid.y})`}>
          <circle r="6" />
          <path d="M-2.1,-2.1 L2.1,2.1 M2.1,-2.1 L-2.1,2.1" />
        </g>
      )}
    </g>
  );
}

export function FlowEdge({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data }: EdgeProps<FlowEdgeType>) {
  if (data?.route) {
    const points = [...data.route];
    const end = points.pop()!;
    // The handle knows how far into the card an edge from its left ends.
    points.push(end.x > points.at(-1)!.x ? { x: targetX, y: end.y } : end);
    return <EdgeShape path={roundedPath(points)} mid={middle(points)} flow={data.flow} />;
  }
  const run = data?.toJob ? NOTCH_RUN : 0;
  const [curve, x, y] = getBezierPath({ sourceX, sourceY, sourcePosition, targetX: targetX - run, targetY, targetPosition });
  return <EdgeShape path={run ? `${curve} H${targetX}` : curve} mid={{ x, y }} flow={data?.flow ?? 'idle'} />;
}
