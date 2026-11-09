# Synthetic events

These OpenLineage events were written by hand from the 2-0-2
specification. No engine produced them. Each one, and each of its
facets, names
`https://github.com/aimd54/saravus/tree/main/internal/fixtures/synthetic`
as its producer, and a test keeps it so, so that they cannot be mistaken
for recorded events. Recorded events from real engines will replace them.

- `team-ingest.ndjson`: a Flink job streaming a Kafka topic into an
  Iceberg table, sent by team-ingest.
- `team-sales.ndjson`: a daily Spark job reading that table and writing
  `gold.revenue`, with one failed run, a repeated event, an event older
  than one already received, and a run whose end arrives before its
  start; then a dashboard reading `gold.revenue`. Sent by team-sales.
- `other-team.json`: an event for team-ingest's job, for the test that
  team-sales cannot send it.
- `rejected/`: events the schema refuses.
