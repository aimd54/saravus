// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { Handle, Position, useViewportStore, type Node, type NodeProps } from '@xyflow/react';
import type { Hop } from '../api/types';
import { useFresh } from './arrivals';
import { Card, type Own, type Past, type Ripple } from './Card';
import { entryInset, entryOf, flatness, type Sizes } from './geometry';
import { GroupCard, type GroupCardProps } from './GroupCard';

export interface HopData extends Record<string, unknown> {
  hop: Hop;
  now: Date;
  unfolded: boolean;
  /** The size the layout gives the card on this frame. React Flow's own
   *  width and height are measured from the DOM, a resize behind it. */
  width: number;
  height: number;
  ripple?: Ripple;
  onSelectCause(id: string): void;
  onExpand?: (side: 'upstream' | 'downstream') => void;
  onHistory(id: string): void;
  past?: Past;
  own?: Own;
}

export type HopNodeType = Node<HopData, 'hop'>;

/** A card on the canvas. React Flow gives the node its zoom level, so the
 *  badge rule is a level of detail inside the node, not a second view. */
export function HopNode({ data }: NodeProps<HopNodeType>) {
  const zoom = useViewportStore((s) => s.transform[2]);
  const ripple = useFresh(data.ripple);
  return (
    <>
      <Handle type="target" position={Position.Left} className="sv-handle" isConnectable={false}
        style={{ left: entryInset(data.hop.role, flatness(data.height)) }} />
      <Card hop={data.hop} now={data.now} zoom={zoom} unfolded={data.unfolded} width={data.width} height={data.height}
        ripple={ripple} onSelectCause={data.onSelectCause} onExpand={data.onExpand} onHistory={data.onHistory} past={data.past} own={data.own} />
      <Handle type="source" position={Position.Right} className="sv-handle" isConnectable={false} />
    </>
  );
}

export type GroupNodeType = Node<Omit<GroupCardProps, 'zoom'> & { sizes: Sizes } & Record<string, unknown>, 'many'>;

/** A group's card on the canvas. */
export function GroupNode({ data }: NodeProps<GroupNodeType>) {
  const zoom = useViewportStore((s) => s.transform[2]);
  return (
    <>
      <Handle type="target" position={Position.Left} className="sv-handle" isConnectable={false}
        style={{ left: entryOf({ role: data.group.role, sizes: data.sizes }, data.height) }} />
      <GroupCard {...data} zoom={zoom} />
      <Handle type="source" position={Position.Right} className="sv-handle" isConnectable={false} />
    </>
  );
}
