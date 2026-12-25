# ADR-0031: Links to other tools come from the configuration alone

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

A card says that a job failed or a stream is late. The logs, the plan and the
charts are in Airflow, Flink's interface or Superset, and saravus does not
know where those are. Some events hold an address, such as the `log_url` of
an Airflow task. Whoever may send events would then choose where the readers
of a journey are led.

Names are chosen by senders too. They may hold slashes, dots, quotes, control
characters and any script, and up to 1,300 bytes. A name also tells something
of a team's work, which ADR-0015 keeps from other teams.

## Decision

- A `links` list in the configuration gives each link its label, the hops it
  is for and an address with places to fill. Jobs are chosen by their
  integration, datasets by having none, and both by a pattern that covers the
  whole `namespace/name`, as an alias does.
- An address is filled with groups of that pattern and with a fixed list of
  placeholders, from what the store already holds: the job or dataset, its
  team, and the IDs of the job's last run.
- The scheme, host and port are literal, with no user. The scheme is `https`,
  or `http` on a loopback address. An entry that breaks this is refused at
  start.
- A value has every byte outside `A-Z a-z 0-9 - _ . ~` percent-encoded, so
  that it is one piece of a path, a query or a fragment. A value that is
  missing, `.` or `..` gives no link, and neither does an address over 2,048
  bytes.
- `web` fills the addresses, and only for a viewer who sees the hop in full.
  The interface leaves out a link of any other scheme.
- No address from an event is used.

## Alternatives

- **The addresses engines send:** nothing to configure, and one sender could
  lead every reader of a journey to a page that imitates a login.
- **Tools known by name, with only their host to configure:** shorter files.
  Paths change between versions of a tool, and each would have to be followed
  here.
- **Links to anyone who sees the hop's name:** a neighbour's table would lead
  to its page in the catalog. It would also carry the team's name and
  namespace in a form made for others to copy.
- **Filling the addresses in the browser:** the server would have to send the
  templates and every value to all viewers, including values that no link
  uses.
- **Keeping slashes in a value:** a catalog's page could take a path from a
  name. A name could then climb out of the path it was given.

## Consequences

- An operator writes one entry per kind of page, and corrects it when a tool
  changes its paths. saravus does not check that a page exists.
- A tool, or a proxy before it, that refuses an encoded slash in a path
  cannot be linked by a name that holds one. A pattern can take the name
  apart instead.
- A name that an entry's pattern reads wrongly, such as an Airflow DAG whose
  ID holds a dot, gets a link to a page that does not exist.
- A link shows its reader nothing that the card does not, except the
  namespace, the run's IDs and the address of the tool.
- `intake` refuses a file with a wrong link too, since both roles check the
  whole file.
