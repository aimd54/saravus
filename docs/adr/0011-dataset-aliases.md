# ADR-0011: Configured aliases give a table one name

- Status: accepted
- Date: 2026-12-15
- Deciders: aimd54

## Context

Engines name one Iceberg table in different ways. As recorded in
[docs/characterization.md](../characterization.md), Flink sends
`lake.ingest.orders` with an empty namespace, Spark sends
`lake/ingest/orders` in `s3://warehouse`, and Trino sends
`lake.gold.revenue` in `trino://trino:8080`. Until the names agree, no
journey crosses from one engine to another. OpenLineage's `symlinks`
facet can list a dataset's other names, but for these tables only Spark
sends it.

## Decision

We will rename datasets at intake by rules in the configuration file:

- each entry of `datasets.aliases` has a regular expression, `match`,
  and the `namespace` and `name` it gives, which may use `$1` and so on
  from the match;
- a rule must match the dataset's whole `namespace/name`, the first that
  matches decides, and its result is not matched again;
- a dataset no rule matches keeps its name;
- ownership patterns see the name after the alias, so a table has one
  owner whichever engine names it;
- a rule naming a group its expression does not have is refused at
  start, since it would give many tables one name.

The form used in the examples is `lake.ingest.orders`: the catalog, the
schema and the table.

## Alternatives

- **Merging through `symlinks`:** needs no configuration, but Flink and
  Trino send none for an Iceberg table.
- **Renaming when a journey is drawn:** a changed rule would apply to the
  past, but the store would hold several nodes for one table, each with
  its own edges and owner, and every reader would have to merge them.
- **Built-in rules for each engine:** the catalog's name and the
  warehouse's address are a platform's own, so a rule could not be
  written without them.

## Consequences

- An operator writes one rule for each engine and catalog.
- A changed rule applies to events received afterwards. What was recorded
  under the old name stays until retention removes it.
- A rule that is too broad merges different tables. Matching whole, and
  refusing unknown groups, removes the two ways most likely to cause it.
- The raw event keeps the name the engine sent.
