// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { Background, BackgroundVariant, ReactFlow, useReactFlow } from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { useMemo, useRef, useState, type KeyboardEvent } from 'react';
import type { Journey } from '../api/types';
import { useMotion } from '../motion/Motion';
import { useArrivals } from './arrivals';
import { SharedDefs } from './Defs';
import { FlowEdge, type FlowEdgeType } from './Edge';
import { UNFOLDED } from './geometry';
import { HopNode, type HopNodeType } from './HopNode';
import type { LayoutEngine } from './layout';
import { useLayout } from './useLayout';
import { useRootInView } from './useRootInView';

const nodeTypes = { hop: HopNode };
const edgeTypes = { flow: FlowEdge };

export interface CanvasProps {
  journey: Journey;
  open: readonly string[];
  toggled?: string;
  engine: LayoutEngine;
  onToggle(id: string): void;
  onExpand(side: 'upstream' | 'downstream'): void;
  onHistory(id: string): void;
}

export function Canvas(p: CanvasProps) {
  const { journey } = p;
  const { paused } = useMotion();
  const { frame, phase } = useLayout(journey, p.open, p.toggled, paused, p.engine);
  const ripples = useArrivals(journey);
  const [selected, setSelected] = useState<string>();
  const flow = useReactFlow();

  const selectCause = (id: string) => {
    if (id === '') {
      // The cause lies beyond the depth: go one hop further upstream.
      p.onExpand('upstream');
      return;
    }
    const b = frame[id];
    setSelected(id);
    if (b) void flow.setCenter(b.x + b.width / 2, b.y + b.height / 2, { zoom: flow.getZoom(), duration: paused ? 0 : 300 });
    document.querySelector<HTMLElement>(`.react-flow__node[data-id="${CSS.escape(id)}"]`)?.focus();
  };

  const wrap = useRef<HTMLDivElement>(null);
  const opening = useRootInView(frame, phase, journey.root, flow, paused, wrap);

  const open = useMemo(() => new Set(p.open), [p.open]);
  // The cards unfolded in the frame on screen, for a test to wait on: the
  // layout runs after a toggle with the old frame still drawn.
  const shownOpen = journey.hops.filter((h) => frame[h.id]?.width === UNFOLDED.width).map((h) => h.id).join(',');
  const nodes: HopNodeType[] = journey.hops.filter((h) => frame[h.id]).map((h) => {
    const b = frame[h.id]!;
    return {
      id: h.id, type: 'hop', position: { x: b.x, y: b.y }, width: b.width, height: b.height,
      draggable: false, connectable: false, selected: selected === h.id,
      data: { hop: h, now: journey.observedAt, unfolded: open.has(h.id), width: b.width, height: b.height, ripple: ripples[h.id],
        onSelectCause: selectCause, onExpand: p.onExpand, onHistory: p.onHistory },
    } satisfies HopNodeType;
  });
  const edges: FlowEdgeType[] = journey.edges.filter((e) => frame[e.from] && frame[e.to]).map((e) => ({
    id: e.id, source: e.from, target: e.to, type: 'flow', data: { flow: e.flow }, focusable: false,
  } satisfies FlowEdgeType));

  const toggleFrom = (target: EventTarget) => {
    const el = target as HTMLElement;
    if (el.closest('a, button')) return;
    const id = el.closest('.react-flow__node')?.getAttribute('data-id');
    const hop = journey.hops.find((h) => h.id === id);
    if (!hop || hop.role === 'collapsed') return;
    opening(open.has(hop.id) ? undefined : hop.id);
    p.onToggle(hop.id);
  };

  return (
    <div ref={wrap} className="sv-canvas" data-testid="canvas" data-layout={phase === 'pending' ? 'pending' : 'done'}
      data-tween={phase === 'tweening' ? 'running' : 'idle'} data-open={shownOpen}
      onKeyDown={(e: KeyboardEvent) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggleFrom(e.target); } }}>
      <SharedDefs />
      {phase !== 'pending' && (
        <ReactFlow nodes={nodes} edges={edges} nodeTypes={nodeTypes} edgeTypes={edgeTypes}
          onNodeClick={(e) => toggleFrom(e.target)} nodesDraggable={false} nodesConnectable={false} deleteKeyCode={null}
          onlyRenderVisibleElements fitView fitViewOptions={{ padding: 0.12, maxZoom: 1 }} minZoom={0.2} maxZoom={1.5}>
          <Background variant={BackgroundVariant.Dots} gap={16} size={1} color="var(--sv-grid)" />
        </ReactFlow>
      )}
    </div>
  );
}
