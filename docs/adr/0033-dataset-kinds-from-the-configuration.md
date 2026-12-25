# ADR-0033: What a dataset is comes from the configuration, when it is read

- Status: accepted
- Date: 2026-12-25
- Deciders: aimd54

## Context

A topic is judged by the lag of the streams reading it, and a table by the
jobs writing it and by its catalog. A dataset is a topic when its namespace
starts with `kafka://`. `intake` records that in the store with the dataset,
so a queue of any other broker is drawn and judged as a table, and its lag is
not asked for.

OpenLineage's naming conventions, read at version 1.55.0, name two brokers:
Kafka (`kafka://{host}:{port}`, then the topic) and Google Pub/Sub (`pubsub`,
then `topic:{project}:{topic}` or `subscription:{project}:{subscription}`).
They name neither RabbitMQ, Pulsar nor Kinesis. For a Kinesis stream, the
sources of the Flink and Spark integrations at that version build two
different namespaces, `arn:{partition}:kinesis:{region}:{account}` and
`kinesis://{host}`. A list of schemes in the code could not be complete.

## Decision

- `datasets.kinds` in the configuration lists entries with a `match`, a
  `kind` (`topic` or `table`) and an optional `label`, the words on the card.
- A `match` covers the whole `namespace/name` after aliases, as an alias's
  does, and the first that covers a dataset decides.
- The entries add to the default and go before it. A dataset none covers is a
  topic when its namespace starts with `kafka://`, and a table otherwise. An
  entry may cover `kafka://` too, to change its label or make it a table.
- `web` applies the entries to every dataset it reads from the store. `intake`
  records what it did, whatever the entries say, and the recorded value is the
  default for a dataset that none covers.
- An entry covers a dataset by its name, so it holds as well for one whose row
  was not read yet (ADR-0029). Whoever sees the name sees the label, and
  nobody else does. It is the same for everybody, so it is part of the drawing
  that people share (ADR-0030).
- A label is at most 24 characters: letters, digits, spaces and `. _ / ' -`,
  with a letter or digit at both ends. Another is refused at start.

## Alternatives

- **A list that replaces the default:** the first entry for a queue would turn
  every Kafka topic into a table, unless the file named Kafka too.
- **Deciding at intake:** the store would hold what the file said when a
  dataset was last written. A change would reach a dataset with its next
  event, and one that is no longer written never.
- **Removing the recorded value:** the default could be told from the
  namespace when it is read. The column cannot go while the release before
  this one still reads it.
- **A list of topics alone:** a table of another system could not be named on
  its card, and a Kafka namespace that holds no topics could not be excluded.
- **More schemes in the code:** see the context.

## Consequences

- A change holds for every recorded dataset once `web` restarts, with no
  migration. Two `web` processes started with different files draw different
  cards until both are restarted.
- An older `web` or `intake` beside a newer one reads and writes the same
  rows. It refuses a file with `datasets.kinds`, a key it does not know.
- The catalog is not asked about a dataset that an entry makes a topic, even
  if `catalog.tables` covers it.
- The lag of a topic is asked of the streams reading it, with the one query
  `metrics.topics.lag`. A queue whose readers report their lag in another
  metric needs a query that covers both.
- An entry that is too broad makes topics of tables. Their cards then no
  longer say that a write is late.
