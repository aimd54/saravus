# ADR-0002: The interface stack

- Status: accepted
- Date: 2026-10-31
- Deciders: aimd54

## Context

The interface draws a journey as a left-to-right graph of up to about
fifty hops, with cards that unfold in place, edges that show data
moving, and a layout that must stay put between refreshes.

## Decision

- React 19 with TypeScript, built by Vite and embedded in the binary.
- `@xyflow/react` (React Flow) for the canvas: panning, zooming, custom
  nodes and edges. Every node and edge is saravus's own component, styled
  from its tokens.
- elkjs for the layered layout, run in a web worker. It is licensed
  `EPL-2.0 OR GPL-3.0-or-later`; saravus uses it under EPL-2.0, ships
  it unmodified, serves its licence with the bundle's at `/licenses.md`,
  and names its source in NOTICE.
- Tailwind CSS for layout, over CSS custom properties that hold the
  interface's tokens; the graph's own styles are plain CSS beside them.
- lucide icons, and the Atkinson Hyperlegible Next and Mono fonts from
  Fontsource, embedded; nothing is fetched at runtime.
- shadcn components are copied in when a control needs one; this first
  build's controls are native buttons, so none is.

## Alternatives

- Drawing the graph by hand in SVG or D3: the canvas mechanics would be
  rewritten.
- dagre for layout: simpler, but ELK's layered algorithm keeps a model
  order between runs, which keeps hops still across refreshes.

## Consequences

- One weak-copyleft dependency, elkjs, whose licence travels with the
  binary.
- The interface's look owes nothing to React Flow's defaults; only its
  base stylesheet is imported.
