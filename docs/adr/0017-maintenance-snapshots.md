# ADR-0017: A table's writes are told from its rewrites by the snapshot's operation

- Status: accepted
- Date: 2026-12-21
- Deciders: aimd54

## Context

ADR-0013 judges a table the catalog knows by its current snapshot and
learns its cadence from the time of every snapshot in the log. Table
maintenance commits snapshots too: compaction and manifest rewrites run
on a schedule whether or not anything writes the table. A table whose
writer stopped then looks written by its latest compaction, and the
compaction's own rhythm stands in for a cadence, so the table stays on
time while no data arrives.

ADR-0013 asks the catalog with `snapshots=refs`, which keeps the whole
log but gives the summary only of the snapshots a branch or tag points
at. Telling maintenance apart takes the summary of every snapshot in the
log.

### What maintenance reports

Read from the source at the pinned versions: Iceberg 1.12.0 (commit
`212aa894e919`), its Spark 4.1 and Flink 2.3 runtimes, and Trino 484
(commit `e2d50bb733e1`, which bundles Iceberg 1.12.0).

Iceberg defines four operations in `DataOperations`: `append`, `replace`
("files are removed and replaced, without changing the data in the
table"), `overwrite` and `delete`. The producers report:

| Producer | Operation | Source |
|---|---|---|
| `RewriteFiles` | always `replace` | `BaseRewriteFiles.java` |
| `RewriteManifests` | always `replace` | `BaseRewriteManifests.java` |
| `AppendFiles`, fast or merge | `append` | `FastAppend.java`, `MergeAppend.java` |
| `OverwriteFiles` | `delete` if it only removes, `append` if it only adds, else `overwrite` | `BaseOverwriteFiles.java` |
| `ReplacePartitions` | `overwrite` | `BaseReplacePartitions.java` |
| `RowDelta` | `append` for data only, `delete` for deletes only, else `overwrite` | `BaseRowDelta.java` |
| `DeleteFiles` | `delete` | `StreamingDelete.java` |
| `ExpireSnapshots` | commits no snapshot | `RemoveSnapshots.java` |

Each engine's maintenance commits through one of them:

| Engine | Maintenance | Commits through | Operation |
|---|---|---|---|
| Spark | `rewrite_data_files` | `RewriteDataFilesCommitManager`, `newRewrite()` | `replace` |
| Spark | `rewrite_manifests` | `RewriteManifestsSparkAction`, `rewriteManifests()` | `replace` |
| Spark | `rewrite_position_delete_files` | `RewritePositionDeletesCommitManager` | `replace` |
| Spark, core | removing dangling deletes | `RemoveDanglingDeleteFilesAction`, `newRewrite()` | `replace` |
| Spark | `expire_snapshots`, `remove_orphan_files` | no snapshot | none |
| Flink | `TableMaintenance` with `RewriteDataFiles` | `DataFileRewriteCommitter` -> `RewriteDataFilesCommitManager` | `replace` |
| Flink | `ExpireSnapshots`, `DeleteOrphanFiles` | no snapshot | none |
| Flink | `ConvertEqualityDeletes`, in place | `EqualityConvertCommitter`, `newRowDelta()`: adds deletion vectors, removes equality deletes | `delete` |
| Flink | `ConvertEqualityDeletes`, through a staging branch | the same, adding the staged data files | `append` or `overwrite` |
| Trino | `ALTER TABLE ... EXECUTE optimize` | `IcebergMetadata`, `newRewrite()` | `replace` |
| Trino | `optimize_manifests` | `OptimizeManifests`, `rewriteManifests()` | `replace` |
| Trino | `expire_snapshots`, `remove_orphan_files` | no snapshot | none |

Writers report the other three: Flink's sink commits an `append` per
checkpoint, or a `RowDelta` when it writes deletes, and an empty
`append` after `flink.max-continuous-empty-commits` checkpoints without
data (10 by default). Spark and Trino inserts are `append`; `MERGE`,
`UPDATE`, `DELETE` and `INSERT OVERWRITE` are `overwrite` or `delete`.

`replace` is therefore exactly maintenance that did not change the data,
in all three engines. Flink's in-place equality-delete conversion is the
one maintenance commit reporting something else.

The log of `main` (`TableMetadata`) gains an entry each time the branch
moves: a new snapshot at its own time, or a rollback, cherry-pick or
fast-forward at the time of the change, naming the older snapshot.
Expiring a snapshot clears every log entry before it, so the log covers
only what is kept; Iceberg's default retention is 5 days and at least
one snapshot, applied when someone runs expiry. Snapshots on other
branches are never in the log of `main`.

### What every snapshot costs

Measured on 2026-12-21, linux/amd64, Go 1.27.4, against Polaris at the
pinned commit `87adc3c` with in-memory persistence, on the same host.
Each table was registered from a constructed metadata file repeating a
recorded Flink `append` snapshot once a minute, and read six times in
each mode. Bytes are the uncompressed answer; times are the whole
request.

| Snapshots | `all`, bytes | `refs`, bytes | `all`, best / worst | `refs`, best / worst | Decoding `all` |
|---|---|---|---|---|---|
| 25 | 25,205 | 3,518 | 12 / 14 ms | 12 / 19 ms | 0.13 ms |
| 1,000 | 972,888 | 66,903 | 18 / 20 ms | 16 / 18 ms | 5.2 ms |
| 7,200 | 7,005,488 | 469,903 | 50 / 67 ms | 36 / 60 ms | 38 ms |
| 14,400 | 14,029,892 | 937,908 | 84 / 141 ms | 56 / 94 ms | not measured |

- Each snapshot adds 974 bytes with `all` and 65 with `refs`.
- 1 MiB holds about 1,075 snapshots with `all`, under 18 hours of
  one-minute commits, and about 16,100 with `refs`. 16 MiB holds about
  17,200 with `all`.
- A stream committing each minute under the default retention keeps
  7,200 snapshots, 7 MB.
- Polaris compresses its answer with gzip when asked. Go's transport
  asks and decompresses, so the size limit counts uncompressed bytes.

## Decision

This replaces, for the catalog, how ADR-0013 reads a table, and its
rejection of the full snapshot list.

- The catalog is asked for a table with `snapshots=all`.
- Each entry of the log of `main` is resolved to its snapshot's
  operation. A `replace` is a rewrite; every other entry is a write.
- A write's time is the log's, so a rollback is a write at the time it
  happened.
- What cannot be told is a write: a log entry whose snapshot the answer
  lacks, and a summary without an operation.
- A catalog that keeps no log gives its current snapshot as the last
  write, unless it is a `replace`.
- The last write, not the current snapshot, gives the table's time, rows
  and writer, and the times of the writes alone teach its cadence.
- The catalog's answer is limited to 16 MiB, with no setting. An answer
  over it is an error, and the runs judge the table as for any catalog
  that cannot be read.

## Alternatives

- **`snapshots=refs` with the current snapshot's operation only:** one
  small answer, but it cannot see past the newest rewrite, so neither the
  last write nor the cadence of the writes is known.
- **Asking again with `snapshots=refs` when the answer is over the
  limit:** two requests for the largest tables on every refresh, and a
  stopped writer stays on time for exactly those tables.
- **A configurable limit:** one more setting, for a size no table is
  known to reach.
- **Recognizing maintenance by engine name**, or Flink's conversion by
  its `equality-convert-staging-snapshot` summary key: the engine that
  writes a table can also compact it, and the key is one engine's
  invention in its newest release.
- **`ETag` and `If-None-Match` to skip unchanged answers:** Polaris sends
  a weak `ETag`, but a cache of answers is a change of its own.

## Consequences

- A table whose writer stopped turns late after one interval of its
  cadence while compaction goes on.
- A table whose kept snapshots are all rewrites is `unknown`, saying how
  many it keeps: expiry has removed every write, so the time of the last
  one is not known.
- Flink's in-place equality-delete conversion counts as a write, so a
  stream whose only remaining commits are conversions stays on time.
- Each table read in flight may hold up to 16 MiB in memory. The
  5-second timeout keeps a wide margin over the times measured.
- The full snapshot list rejected in ADR-0013 is now the way a table is
  read; the rest of ADR-0013 holds.
