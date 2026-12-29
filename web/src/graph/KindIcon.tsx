// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { CalendarClock, ChartColumn, Lock, Repeat, Rows3, Table2, type LucideIcon } from 'lucide-react';
import type { Kind } from '../api/types';

const ICONS: Record<Kind, LucideIcon> = {
  table: Table2, topic: Rows3, batch: CalendarClock, stream: Repeat, dashboard: ChartColumn, team: Lock,
};

export function KindIcon({ kind, size = 11 }: { kind: Kind; size?: number }) {
  const Icon = ICONS[kind];
  return <Icon size={size} aria-hidden="true" className="sv-icon" />;
}
