// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { Background, BackgroundVariant, ReactFlow, useReactFlow } from '@xyflow/react';
import { useEffect, useId, useMemo, useRef, useState, type FocusEvent, type KeyboardEvent, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react';
import type { Journey } from '../api/types';
import { useMotion } from '../motion/Motion';
import { useArrivals } from './arrivals';
import { SharedDefs } from './Defs';
import { FlowEdge, type FlowEdgeType } from './Edge';
import { Names } from './fit';
import { GROUP, UNFOLDED } from './geometry';
import { countOf, drawing, groupId, groupLabel, useGroups } from './groups';
import { GroupNode, HopNode, type GroupNodeType, type HopNodeType } from './HopNode';
import { BOX_GOES_ON, BOX_HELP, CARD_HELP, edgeLabel, GROUP_HELP, hopLabel, MEMBER_HELP, leadsOn, shownBy, throughOf } from './label';
import type { Box, LayoutEngine } from './layout';
import { panToShow } from './pan';
import { pathOrder } from './pathOrder';
import { useAfterLayout } from './useAfterLayout';
import { useLayout } from './useLayout';
import { useRootInView } from './useRootInView';
import { forgetView, recallView, rememberView, restoredView } from './viewMemory';

const nodeTypes = { hop: HopNode, many: GroupNode };
const edgeTypes = { flow: FlowEdge };
// The part of the pane left clear on each side of a fitted journey.
const FIT = { padding: '5.357%', maxZoom: 1 } as const;
const DOUBLE_CLICK_MS = 250;
// React Flow's own text speaks of moving and deleting nodes.
const HELP = { 'node.a11yDescription.default': CARD_HELP, 'node.a11yDescription.keyboardDisabled': CARD_HELP };

export interface CanvasProps {
  journey: Journey;
  open: readonly string[];
  toggled?: string;
  engine: LayoutEngine;
  onToggle(id: string): void;
  /** The groups opened, by name; one that names none is ignored. */
  groups?: readonly string[];
  /** A group was opened or closed. */
  onGroup?: (name: string) => void;
  /** Absent when the journey can go no deeper. */
  onExpand?: (side: 'upstream' | 'downstream') => void;
  /** A hop's at-risk tab was pressed with its cause outside the walk. */
  onCauseBeyond?: (hop: string) => void;
  onHistory(id: string): void;
  /** The boxes opened, as the address names them. */
  through?: readonly string[];
  /** The one whose button was pressed for this journey. */
  pressed?: string;
  /** A box's button was pressed. */
  onThrough?: (box: string) => void;
  /** The address of a hop's own journey, for the link of a hop that an
   *  opened box shows. */
  journeyOf?: (hop: string) => string;
  /** Messages shown over the canvas, above any of its own. */
  banners?: ReactNode;
  /** Names this view of the journey, so a return from full history finds
   *  its zoom and pan. */
  viewKey?: string;
}

const nodeOf = (id: string) => document.querySelector<HTMLElement>(`.react-flow__node[data-id="${CSS.escape(id)}"]`);

export function Canvas(p: CanvasProps) {
  const { journey } = p;
  const { paused } = useMotion();
  // The URL can name anything; only a hop with a face to show can unfold.
  const opened = useMemo(() => p.open.filter((id) => journey.hops.find((h) => h.id === id)?.role !== 'collapsed'), [p.open, journey.hops]);
  const [selected, setSelected] = useState<string>();
  // The selected card while it is the last one acted on: a live update keeps
  // it still until another card is toggled.
  const [held, setHeld] = useState<string>();
  const groups = useGroups(journey);
  const open = useMemo(() => new Set(opened), [opened]);
  const drawn = useMemo(() => drawing(journey, groups, open), [journey, groups, open]);
  const openGroups = groups.filter((g) => p.groups?.includes(g.name)).map((g) => groupId(g.name));
  // A member's own card comes and goes: the group it is in holds still instead.
  const toggled = p.toggled === undefined ? undefined : drawn.groupOf.get(p.toggled) ?? p.toggled;
  const { frame, routes, phase, failure } = useLayout(drawn, [...opened, ...openGroups], toggled, paused, p.engine, held);
  const ripples = useArrivals(journey, drawn.groupOf);
  const flow = useReactFlow();
  // Read in the initializer, which strict mode runs twice, and dropped in an
  // effect: a view comes back once, on the return it was kept for.
  const [saved] = useState(() => recallView(p.viewKey));
  useEffect(() => forgetView(), []);
  const rootBox = frame[journey.root];
  const startAt = saved && rootBox ? restoredView(saved, rootBox) : undefined;
  const toHistory = (id: string) => {
    if (p.viewKey !== undefined && rootBox) {
      rememberView(p.viewKey, { view: flow.getViewport(), root: { x: rootBox.x, y: rootBox.y } });
    }
    p.onHistory(id);
  };

  const selectCause = (id: string, from: string) => {
    if (id === '') {
      p.onCauseBeyond?.(from);
      return;
    }
    setSelected(id);
    setHeld(id);
    const b = frame[id];
    // A cause inside a group has no card until it is opened.
    if (!b && drawn.groupOf.has(id)) {
      afterLayout({ ready: (f) => f[id], then: (box) => goTo(id, box) });
      p.onToggle(id);
    } else goTo(id, b);
  };
  const goTo = (id: string, b: Box | undefined) => {
    if (b) void flow.setCenter(b.x + b.width / 2, b.y + b.height / 2, { zoom: flow.getZoom(), duration: paused ? 0 : 300 });
    // setCenter moves the view; the browser's own scroll to the focus would
    // only fight it for a moment.
    nodeOf(id)?.focus({ preventScroll: true });
  };

  const wrap = useRef<HTMLDivElement>(null);
  const afterLayout = useAfterLayout(frame, phase);
  // The focus goes to a member's place in its group, else to the first one on
  // the page, else to the button that opens the group.
  const focusIn = (group: string, member?: string) => {
    const node = nodeOf(group);
    const el = (member !== undefined && node?.querySelector<HTMLElement>(`[data-member="${CSS.escape(member)}"]`))
      || node?.querySelector<HTMLElement>('[data-member], .sv-group-open');
    el?.focus({ preventScroll: true });
  };
  const opening = useRootInView(frame, phase, journey.root, flow, paused, wrap);

  // The cards unfolded in the frame on screen, for a test to wait on: the
  // layout runs after a toggle with the old frame still drawn.
  const shownOpen = journey.hops.filter((h) => frame[h.id]?.width === UNFOLDED.width).map((h) => h.id).join(',');
  const shownGroups = groups.filter((g) => (frame[groupId(g.name)]?.width ?? 0) > GROUP.width).map((g) => g.name).join(',');
  const itemById = useMemo(() => new Map(drawn.hops.map((h) => [h.id, h])), [drawn.hops]);
  // The order of the nodes is the order of Tab; the layout has its own.
  const along = useMemo(() => pathOrder(drawn.hops, drawn.edges), [drawn.hops, drawn.edges]);
  // The hops that opened boxes show, with the side they are shown on.
  const behind = useMemo(() => new Map(journey.hops.flatMap((h) => (h.box ? shownBy(h, journey.edges).map((id) => [id, h.box!.side] as const) : []))),
    [journey.hops, journey.edges]);
  // The same array while the names are, so that cards do not fit theirs again.
  const joined = journey.hops.map((h) => h.name).join('\0');
  const names = useMemo(() => joined.split('\0'), [joined]);
  const boxHelp = useId();
  const boxGoesOn = useId();
  const groupHelp = useId();
  const memberHelp = useId();
  const nodes: (HopNodeType | GroupNodeType)[] = along.map((id) => itemById.get(id)!).filter((h) => frame[h.id]).map((item) => {
    const b = frame[item.id]!;
    if (item.group) {
      const { group } = item;
      const shows = b.width > GROUP.width;
      return {
        id: item.id, type: 'many', position: { x: b.x, y: b.y }, width: b.width, height: b.height,
        // An open group's members and buttons are the stops of Tab.
        draggable: false, connectable: false, focusable: !shows, ariaRole: 'group', ariaLabel: groupLabel(group),
        ...(!shows && { domAttributes: { 'aria-describedby': groupHelp } }),
        data: { group, sizes: item.sizes, now: journey.observedAt, width: b.width, height: b.height, ripple: ripples[item.id], ripples, unfolded: open,
          memberHelp, onToggle: () => toggleGroup(group.name), onSelectCause: selectCause },
      } satisfies GroupNodeType;
    }
    const h = item.hop;
    const box = throughOf(h);
    const past = box === '' ? undefined : {
      opened: !!p.through?.includes(box), shows: leadsOn(h, journey.edges), focus: p.pressed === box, onToggle: () => p.onThrough?.(box),
    };
    const side = behind.get(h.id);
    const own = side && p.journeyOf && { href: p.journeyOf(h.id), side };
    return {
      id: h.id, type: 'hop', position: { x: b.x, y: b.y }, width: b.width, height: b.height,
      draggable: false, connectable: false, selected: selected === h.id,
      ariaLabel: hopLabel(h, open.has(h.id)),
      ...(h.role === 'collapsed' && { domAttributes: { 'aria-describedby': past?.opened || h.box?.continues ? boxGoesOn : boxHelp } }),
      data: { hop: h, now: journey.observedAt, unfolded: open.has(h.id), width: b.width, height: b.height, ripple: ripples[h.id],
        onSelectCause: (cause) => selectCause(cause, h.id), onExpand: p.onExpand, onHistory: toHistory, past, own },
    } satisfies HopNodeType;
  });
  const edges: FlowEdgeType[] = drawn.edges.filter((e) => frame[e.from] && frame[e.to]).map((e) => {
    const [from, to] = [itemById.get(e.from)!, itemById.get(e.to)!];
    return {
      id: e.id, source: e.from, target: e.to, type: 'flow', focusable: false,
      data: { flow: e.flow, toJob: to.role === 'job', route: routes[e.id]?.points, count: e.count, missing: e.missing },
      ariaLabel: edgeLabel(from.group ? countOf(from.group) : from.hop, to.group ? countOf(to.group) : to.hop),
    } satisfies FlowEdgeType;
  });

  const toggleGroup = (name: string) => {
    const id = groupId(name);
    const closing = openGroups.includes(id);
    opening(closing ? undefined : id);
    afterLayout({ ready: (f) => f[id] && (f[id].width > GROUP.width) !== closing && f[id], then: () => focusIn(id) });
    setHeld(undefined);
    p.onGroup?.(name);
  };
  const toggleHop = (id: string | null | undefined) => {
    const hop = journey.hops.find((h) => h.id === id);
    if (!hop || hop.role === 'collapsed') return;
    const folding = open.has(hop.id);
    const group = drawn.groupOf.get(hop.id);
    opening(folding || group ? undefined : hop.id);
    if (group && folding) afterLayout({ ready: (f) => !f[hop.id] && f[group], then: () => focusIn(group, hop.id) });
    else if (group) afterLayout({ ready: (f) => f[hop.id], then: show });
    else afterLayout(undefined);
    setHeld(undefined);
    p.onToggle(hop.id);
  };
  const show = (b: Box) => {
    const { clientWidth: width, clientHeight: height } = wrap.current!;
    void flow.setViewport(panToShow(b, b, flow.getViewport(), { width, height }), { duration: paused ? 0 : 300 });
  };
  const toggleFrom = (target: EventTarget) => {
    const el = target as HTMLElement;
    if (el.closest('a, button')) return;
    const id = el.closest('[data-member]')?.getAttribute('data-member') ?? el.closest('.react-flow__node')?.getAttribute('data-id');
    const group = groups.find((g) => groupId(g.name) === id);
    // A press between the members of an open group is for none of them.
    if (!group) toggleHop(id);
    else if (!openGroups.includes(id!)) toggleGroup(group.name);
  };
  // Esc closes everything, and a member's card or place goes with it.
  const beforeEscape = (target: EventTarget) => {
    const id = (target as HTMLElement).closest('.react-flow__node')?.getAttribute('data-id') ?? '';
    const own = drawn.groupOf.get(id);
    const group = own ?? id;
    if (!own && !openGroups.includes(id)) return;
    afterLayout({ ready: (f) => (!own || !f[id]) && f[group]?.width === GROUP.width && f[group], then: () => focusIn(group) });
  };

  // Text in an unfolded card can be selected. A press that began in the text and
  // ended with a selection, wherever the pointer stopped, was for the text, so
  // it folds nothing. A click in the text waits to see whether it starts a double
  // click, and folds only if the card is still open with nothing selected by then.
  const pressed = useRef<Element | null>(null);
  const selectedAtPress = useRef(false);
  const foldLatest = useRef<(id: string) => void>(() => {});
  useEffect(() => {
    foldLatest.current = (id) => {
      if (open.has(id) && !getSelection()?.toString()) toggleHop(id);
    };
  });
  const waiting = useRef<{ hop: string; timer: ReturnType<typeof setTimeout> }>(undefined);
  useEffect(() => () => clearTimeout(waiting.current?.timer), []);
  const onCardClick = (e: ReactMouseEvent) => {
    const target = e.target as HTMLElement;
    // detail 0 is a click with no press behind it, from a script or assistive
    // technology. Firefox has cleared a selection by now if the press was on it.
    if (e.detail > 0 && pressed.current?.closest('.sv-full-main') && (selectedAtPress.current || getSelection()?.toString())) return;
    if (!target.closest('.sv-full-main') || target.closest('a, button')) {
      toggleFrom(target);
      return;
    }
    const hop = target.closest('.react-flow__node')?.getAttribute('data-id');
    if (!hop) return;
    // Each card's click stands alone; a second click on the same card restarts
    // its wait, by the end of which a double click has selected its word.
    const earlier = waiting.current;
    if (earlier) clearTimeout(earlier.timer);
    if (earlier && earlier.hop !== hop) foldLatest.current(earlier.hop);
    waiting.current = {
      hop,
      timer: setTimeout(() => {
        waiting.current = undefined;
        foldLatest.current(hop);
      }, DOUBLE_CLICK_MS),
    };
  };

  // React Flow brings a node into view only if it is wholly off screen, and
  // never for a button inside one, which Shift+Tab reaches first. A mouse
  // click needs none of this, and must not move what it was aimed at.
  const followFocus = (e: FocusEvent) => {
    const target = e.target as HTMLElement;
    const node = target.closest<HTMLElement>('.react-flow__node');
    if (!node || !target.matches(':focus-visible') || !wrap.current) return;
    // After the frame's scroll events: the browser scrolls the pane to the focus
    // and React Flow puts it back, so a measure now would be of neither.
    requestAnimationFrame(() => {
      if (document.activeElement !== target || !wrap.current) return;
      const at = target.getBoundingClientRect();
      const view = wrap.current.getBoundingClientRect();
      if (at.left >= view.left && at.right <= view.right && at.top >= view.top && at.bottom <= view.bottom) return;
      const b = frame[node.getAttribute('data-id') ?? ''];
      if (!b) return;
      const zoom = flow.getZoom();
      // The card's middle, unless the card is too big to fit: then the control's.
      const fits = b.width * zoom <= view.width && b.height * zoom <= view.height;
      const c = fits ? { x: b.x + b.width / 2, y: b.y + b.height / 2 }
        : flow.screenToFlowPosition({ x: at.left + at.width / 2, y: at.top + at.height / 2 });
      // At once: Tab can outrun a glide, whose end would leave the next stop out
      // of view.
      void flow.setCenter(c.x, c.y, { zoom });
    });
  };

  return (
    <div ref={wrap} className="sv-canvas" onFocus={followFocus} onMouseDownCapture={(e) => { pressed.current = e.target as Element; selectedAtPress.current = !!getSelection()?.toString(); }} data-testid="canvas" data-layout={phase === 'pending' ? 'pending' : 'done'}
      data-tween={phase === 'tweening' ? 'running' : 'idle'} data-open={shownOpen} data-groups={shownGroups}
      onKeyDown={(e: KeyboardEvent) => {
        if (e.key === 'Escape') beforeEscape(e.target);
        // A button, a link or a field inside a card keeps its own Enter and Space.
        if ((e.key === 'Enter' || e.key === ' ') && !(e.target as HTMLElement).closest('a, button, input')) {
          e.preventDefault();
          toggleFrom(e.target);
        }
      }}>
      <SharedDefs />
      <p id={boxHelp} hidden>{BOX_HELP}</p>
      <p id={boxGoesOn} hidden>{BOX_GOES_ON}</p>
      <p id={groupHelp} hidden>{GROUP_HELP}</p>
      <p id={memberHelp} hidden>{MEMBER_HELP}</p>
      {/* Over the canvas, so that a banner coming or going moves no card. */}
      <div className="sv-banners">
        {p.banners}
        {failure !== undefined && <p className="sv-banner" role="alert">The journey could not be laid out: {failure}</p>}
      </div>
      {phase !== 'pending' && (
        <Names.Provider value={names}><ReactFlow nodes={nodes} edges={edges} nodeTypes={nodeTypes} edgeTypes={edgeTypes}
          onNodeClick={onCardClick} nodesDraggable={false} nodesConnectable={false} elevateEdgesOnSelect={false} ariaLabelConfig={HELP} deleteKeyCode={null}
          {...(startAt ? { defaultViewport: startAt } : { fitView: true })} fitViewOptions={FIT} minZoom={0.2} maxZoom={1.5}>
          <Background variant={BackgroundVariant.Dots} gap={16} size={1} color="var(--sv-grid)" />
        </ReactFlow></Names.Provider>
      )}
    </div>
  );
}
