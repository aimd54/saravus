# ADR-0036: The browser groups hops that are alike

- Status: accepted
- Date: 2026-12-26
- Deciders: aimd54

## Context

A table read by hundreds of jobs drew one card for each. The demo's table with
300 readers drew 565 cards in columns far taller than a window, most of them
saying the same.

Hops that are alike can stand as one card that says how many they are and in
which states, and opens on demand. Something has to decide which hops are
alike, and to keep what each person has opened. The server could do it before
it sends a journey, or the browser once it has it.

## Decision

- The browser makes the groups, from the journey it was sent. The API, its
  documents and the drawings that viewers share do not change.
- One step from the root at a time, on each side, hops with the same role and
  the same neighbours toward the root form a group when they are 13 or more. A
  neighbour in a group counts as that group. The others of one role at that
  distance form one too, when they are 13 or more.
- While a page is open, cards become a group only past 20 and a group becomes
  cards only below 9.
- The root, a box, a hop that an opened box shows and a hop on both sides of
  the root are never in a group.
- A late or failed hop stays in its group, whose card takes the outline of the
  worst state inside and names that hop.
- The address holds the groups opened, by a hash of the side, the role and what
  the hops have in common, so a name holds while hops come and go.
- A freeze compares whole journeys, before any grouping.

## Alternatives

- **Groups made by the server:** the answers would be far smaller. What a
  person has opened would join the key of a shared drawing (ADR-0030), so two
  people with different groups open would share nothing, and each press would
  wait for an answer. A closed group would no longer name its hops, so a freeze
  could not tell that one had gone.
- **A failed hop outside its group:** cards would move each time a state
  changes, and a night with many failures would bring all the cards back.
- **One group for each kind or team:** many small sets, of which none is large
  enough to group.
- **A lower number than 13:** the longest column of the demo's other journeys
  has 9 cards, and a column of 12 can still be read.

## Consequences

- A group can say nothing that the journey does not say already. Its numbers
  count the hops the viewer was sent. No box is counted, and hops counted
  beyond a card are not added up, since two members can count the same one.
- The whole journey is still sent, and sent again after a change.
- A closed group does not say which of its jobs writes which table. A hop
  opened beside the group shows its own edges.
- A hop in a closed group that leaves the journey ends a freeze, though its card
  was not on screen.
