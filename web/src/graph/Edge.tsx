// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { getBezierPath, type Edge, type EdgeProps } from '@xyflow/react';
import type { Flow } from '../api/types';
import { NOTCH_RUN } from './geometry';
import type { Point } from './layout';
import { middle, roundedPath } from './routes';

export type FlowEdgeType = Edge<{ flow: Flow; toJob?: boolean; route?: readonly Point[]; count?: number; missing?: number }, 'flow'>;

/** An edge: idle, data flowing (accent with droplets), or a missing write
 *  (dashed, with ✕ at its middle). The line of several edges says beside the ✕
 *  how many of them lack their write, and is dashed when all do. */
export function EdgeShape({ path, mid, flow, count = 1, missing = 0 }: { path: string; mid: { x: number; y: number }; flow: Flow; count?: number; missing?: number }) {
  const several = count > 1 && missing > 0;
  const wide = 18 + 7 * String(missing).length;
  return (
    <g className={`sv-edge sv-edge-${flow}`}>
      <path className="sv-edge-line" d={path} markerEnd={`url(#sv-arrow-${flow})`} />
      {flow === 'flowing' && <path className="sv-drops" d={path} />}
      {flow === 'missing' && !several && (
        <g className="sv-xmark" transform={`translate(${mid.x},${mid.y})`}>
          <circle r="6" />
          <path d="M-2.1,-2.1 L2.1,2.1 M2.1,-2.1 L-2.1,2.1" />
        </g>
      )}
      {several && (
        <g className="sv-xmark" transform={`translate(${mid.x},${mid.y})`}>
          <rect x={-wide / 2} y="-8" width={wide} height="16" rx="8" />
          <path d="M-2.3,-2.3 L2.3,2.3 M2.3,-2.3 L-2.3,2.3" transform={`translate(${9 - wide / 2},0)`} />
          <text x={15 - wide / 2} y="3.8">{missing}</text>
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
    return <EdgeShape path={roundedPath(points)} mid={middle(points)} flow={data.flow} count={data.count} missing={data.missing} />;
  }
  const run = data?.toJob ? NOTCH_RUN : 0;
  const [curve, x, y] = getBezierPath({ sourceX, sourceY, sourcePosition, targetX: targetX - run, targetY, targetPosition });
  return <EdgeShape path={run ? `${curve} H${targetX}` : curve} mid={{ x, y }} flow={data?.flow ?? 'idle'} count={data?.count} missing={data?.missing} />;
}
