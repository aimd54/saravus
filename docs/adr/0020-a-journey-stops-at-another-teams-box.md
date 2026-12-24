# ADR-0020: A journey stops at another team's box

- Status: accepted
- Date: 2026-12-24
- Deciders: aimd54

## Context

ADR-0015 draws the hidden hops of one team that edges join as one box, and
the path continues across it. Finding such a set means following a team's
hops as far as they go, on every journey, whatever its depth. One step
through a box can cross a whole team's pipeline, so a journey of a few steps
can show hops far from its root, and one box can both feed a hop and be fed
by it, which puts cycles in the drawing.

## Decision

This replaces three points of ADR-0015: that a box is a connected set of
hidden hops, that the path continues across it, and what its ID is made
from. What a viewer sees of each hop does not change.

- The hidden hops of one team next to the hops drawn on one side of the
  root, upstream or downstream, are one box. An upstream box only feeds
  hops and a downstream box is only fed.
- A walk does not go through a box. A box is one step of depth, and carries
  no state, count or risk.
- A box says whether it `continues`: whether a hop that the viewer sees, and
  the journey does not draw, can be reached from it in its direction through
  that team's hidden hops alone. The search stops after 20,000 hidden hops
  and the answer is then yes.
- `through=<side>:<team>`, which can be repeated, opens a box on both the
  journey and its stream. Up to 20 of those hops, the nearest first and then
  by name, are drawn joined to the box, and the walk does not go on from
  them. An opened box that still `continues` has more.
- A `through` that names no box of the journey is ignored. So is every one
  past the first 100 different ones, which bounds what a request can ask to
  be searched and drawn.
- A box's ID is a pseudonym of the root, the side and the team, under the
  key made at start.

## Alternatives

- Connected sets with a limit on their size: the box's shape, and so the
  path, would depend on how many hops are hidden.
- Ending the path at the box for good: a dashboard would lose its sources as
  soon as another team sits between them, as ADR-0015 says.
- Opening every box by default: each journey would search behind each box
  for hops that few viewers ask for, and draw them far from what they feed.
- Saying how many hops lie past a box: a count of the viewer's own hops, but
  one that a limit on the search would make wrong.
- Naming the box to open by its ID: IDs change when `web` restarts, so a
  saved link would stop working. The side and the team are both on screen.
- Answering 400 to a `through` that names no box: a link would break when a
  team's last hop next to the journey goes.

## Consequences

- `continues` and an opened box tell a viewer that a team links two of their
  own hops, as the boxes before did. They do not tell how long the link is,
  except that nearer hops are drawn before farther ones when there are more
  than 20.
- Opening a box can show nothing, when the search stopped at its limit. The
  interface says so.
- A hop drawn already is not joined to a box that also leads to it.
- To follow the path past an opened box, a viewer opens the journey of one
  of the hops it shows.
- The time an answer takes can grow with the hidden hops searched, up to the
  limit for each box.
- The wire format gains a `box` object, on boxes alone, and the interface
  refuses a box without one.
