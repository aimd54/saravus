# ADR-0030: Open journeys share their drawings

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

ADR-0022 draws a journey from memory in a fraction of a millisecond. Each open
stream still draws its own: once to compare for every batch of recorded events,
whatever they name, and once more to send. That is work in proportion to the
open journeys, every second, and most of it finds that nothing changed. People
of one team who look at the same journey have the same work done for each.

What a stream sends, and when, is what its viewer learns. An event of a hidden
hop must not show, not even by its timing. A hidden hop can still change what a
viewer sees, through risk or through a box.

## Decision

This extends ADR-0022.

- A drawing notes every hop it consulted, hidden ones too: those drawn, those
  in boxes, those upstream that risk comes from, the jobs that schedule them,
  and the neighbours looked at to find that a path ends. A change to the graph
  notes the hops it touches, with their neighbours before and after. An open
  journey is looked at again only when the two meet, once for each batch of
  changes, or at a refresh, or when a load has replaced the graph.
- What is recorded is drawn once for all who have the same teams, or are all
  admins, and look at the same root, direction, depth and opened boxes. The key
  of a drawing holds the teams themselves, not a hash of them, so two sets of
  teams never share one.
- Figures read live are added for each person afterwards, with their own
  rights. They are never put in the shared drawing.
- After a change the journey is drawn again at the instants of the last
  drawing. If that says the same, nobody is sent anything. If it differs, it is
  drawn as of now and everybody is sent it.
- States also change with time alone. Every `--refresh`, counted from when
  somebody opened the journey, it is drawn as of now for all who share it.
- Somebody who opens a journey that others have open is given a drawing at most
  a second old, or the last one when the graph changes three times while theirs
  is made. The others are sent nothing for it.
- A stream asks who its viewer is before each event. When their teams have
  changed it moves to the drawing of the new ones.
- At most half as many journeys as there are processors are drawn at one time.
  One that waited is drawn once for all it missed. Reading changes never waits
  for a drawing.
- A drawing is kept only while somebody has it open. A plain request draws its
  own.

## Alternatives

- **Noting only the hops a viewer sees:** risk that comes from a hidden job, or
  a box that gains one, would show only at the next refresh.
- **Sending whenever something consulted changed:** shows when a hidden job
  runs.
- **A hash of the teams as the key:** shorter, and a collision would show one
  team's hops to another.
- **One drawing for everybody, with hidden hops removed for each:** what is
  hidden also shapes the boxes, the risk and where a path ends. A part
  forgotten would be a leak.
- **Sharing answers read live too:** they are given to the person who asked,
  and another may not be allowed to read them.

## Consequences

- One event costs in proportion to the journeys it touches, not to those that
  are open. With 300 open, 3 people at each of 100 journeys of 21 hops,
  medians of three runs for one event with its read, and for a refresh of all:

  | Jobs | An event before | An event after | A refresh before | A refresh after |
  |---:|---:|---:|---:|---:|
  | 1,000 | 39.3 ms | 0.59 ms | 36.9 ms | 12.1 ms |
  | 5,000 | 40.0 ms | 1.4 ms | 37.4 ms | 13.9 ms |

  Measured on 2026-12-25 on Linux x86_64 with Go 1.27.4, `CGO_ENABLED=0` and
  `-trimpath`, drawing one journey after the other, with a store that answers
  at once.

- People with the same teams who look at the same thing are refreshed
  together. How long after opening a journey the first refresh comes can so
  show that a colleague has it open.
- A stream opened before another one of the same drawing shows what was true
  when it was drawn, until the next event or refresh. In a rare case an event
  counts at that instant and no longer does now, for a hop whose edge has faded
  since. That stream shows it at the next refresh.
- A box named in a request that opens nothing makes a drawing of its own. Were
  it shared with the one without, refreshes that come together would tell that
  there is no such box. How many different journeys one person has open is
  not limited.
- Many different sets of teams share little. Then only the first rule saves
  work.
- `saravus_web_draw_duration_seconds` counts a shared drawing for each person
  it is sent to, with the time that person waited.
