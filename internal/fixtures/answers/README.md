# Recorded answers

What a Prometheus API (VictoriaMetrics, with vmalert writing alert states
back to it) and an Iceberg REST catalog (Polaris) answered while a Flink
job wrote `ingest.orders`. `make characterize-answers` makes them; edit
nothing here by hand.

- `http/`: one query per file, with its status, type and size in the
  `.meta.json` beside it.
- `catalog/`: the catalog's configuration and one table, read whole, with
  `snapshots=refs`, under a name that does not exist and without a valid
  token. A refused request has an empty body.
- `manifest.json`: the pins they were made with and each file's SHA-256.

The job is `ingest-orders` in lineage. Flink's Prometheus reporter writes
it as `ingest_orders`, so a query by the lineage name answers 200 with no
series.
