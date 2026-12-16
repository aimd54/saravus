# Synthetic events

These OpenLineage events were written by hand from the 2-0-2
specification. No engine produced them. The dashboard's event, and each
of its facets, names
`https://github.com/aimd54/saravus/tree/main/internal/fixtures/synthetic`
as its producer, and a test keeps it so, so that it cannot be mistaken
for a recorded event. What engines really sent is in
`internal/fixtures/recorded`.

- `dashboard.json`: a dashboard reading `gold.revenue`, sent by
  team-sales. No dashboard is recorded.
- `rejected/`: events the schema refuses.
