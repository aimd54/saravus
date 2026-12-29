# Architecture decision records

Each record follows the same template: Status, Date, Deciders; Context;
Decision; Alternatives; Consequences. A record is fixed once merged and
changes only through a new record superseding it.

| Record | Title | Status |
|---|---|---|
| [0001](0001-one-go-binary.md) | One Go binary with the interface embedded | accepted |
| [0002](0002-interface-stack.md) | The interface stack | accepted, superseded in part by 0042 |
| [0003](0003-journey-api.md) | The journey API, JSON with Server-Sent Events | accepted, extended by 0008, 0020 and 0041 |
| [0004](0004-openlineage-intake.md) | OpenLineage intake | accepted, superseded in part by 0023 |
| [0005](0005-the-store.md) | The store, in Postgres and in memory | accepted, superseded in part by 0010, 0021, 0023, 0026 and 0028, extended by 0018, 0027, 0034 and 0035 |
| [0006](0006-senders-and-ownership.md) | Senders' tokens and ownership | accepted, superseded in part by 0040, extended by 0019 |
| [0007](0007-configuration.md) | Configuration in one file, the database URL apart | accepted |
| [0008](0008-a-quiet-stream-and-an-absent-store.md) | A quiet stream, and a store that cannot be reached | accepted, superseded in part by 0022 and 0026 |
| [0009](0009-recorded-fixtures.md) | Recorded events from a harness, tied to their pins | accepted |
| [0010](0010-a-failed-run-stays-failed.md) | A failed run stays failed | accepted, extended by 0018 |
| [0011](0011-dataset-aliases.md) | Configured aliases give a table one name | accepted |
| [0012](0012-health-judged-on-read.md) | Health is judged on read, from a job's outermost runs | accepted, superseded in part by 0022, extended by 0013 |
| [0013](0013-live-state-read-on-view.md) | Live state is read while a journey is viewed | accepted, superseded in part by 0016 and 0017 |
| [0014](0014-login-and-sessions.md) | Login through OpenID Connect, sessions in memory | accepted |
| [0015](0015-what-a-viewer-sees.md) | What a viewer sees of other teams | accepted, superseded in part by 0020 |
| [0016](0016-live-state-read-as-the-viewer.md) | Live state is read as the person viewing | accepted, extended by 0041 |
| [0017](0017-maintenance-snapshots.md) | A table's writes are told from its rewrites by the snapshot's operation | accepted |
| [0018](0018-tied-events.md) | Events with one time are settled by what they say | accepted, superseded in part by 0023, extended by 0027 |
| [0019](0019-senders-for-many-teams.md) | Senders that act for many teams, and renewed tokens | accepted |
| [0020](0020-a-journey-stops-at-another-teams-box.md) | A journey stops at another team's box | accepted |
| [0021](0021-the-change-list.md) | Changes are a list in Postgres, read once a second | accepted, superseded in part by 0022 |
| [0022](0022-the-graph-in-memory.md) | The graph is kept in memory | accepted, superseded in part by 0026 and 0029 |
| [0023](0023-a-run-is-its-job-and-its-id.md) | A run is its job and its ID | accepted |
| [0024](0024-the-image-and-releases.md) | One small image, and releases that can be checked | accepted, extended by 0042 |
| [0025](0025-metrics-that-name-nobody.md) | Metrics on an address of their own, naming nobody | accepted |
| [0026](0026-upgrades-one-release-at-a-time.md) | Ready means started, and upgrades go one release at a time | accepted, extended by 0040 |
| [0027](0027-dates-to-the-minute.md) | Jobs and datasets are dated to the minute | accepted |
| [0028](0028-events-saved-in-groups.md) | Intake saves events in groups | accepted |
| [0029](0029-the-first-load-does-not-wait.md) | The first load does not wait for hops that cannot be read | accepted |
| [0030](0030-open-journeys-share-their-drawings.md) | Open journeys share their drawings | accepted |
| [0031](0031-links-to-other-tools.md) | Links to other tools come from the configuration alone | accepted |
| [0032](0032-a-helm-chart-that-opens-nothing.md) | A Helm chart that opens nothing by itself | accepted |
| [0033](0033-dataset-kinds-from-the-configuration.md) | What a dataset is comes from the configuration, when it is read | accepted |
| [0034](0034-what-a-journey-needs-stays.md) | What a journey needs stays, however old | accepted |
| [0035](0035-raw-events-by-day.md) | Raw events are kept by day, and go a day at a time | accepted |
| [0036](0036-the-browser-groups-hops.md) | The browser groups hops that are alike | accepted |
| [0037](0037-journeys-are-not-compressed.md) | Journeys are not compressed | accepted |
| [0038](0038-an-open-journey-is-sent-as-changes.md) | An open journey is sent as changes | accepted |
| [0039](0039-a-migration-lets-go-of-a-table.md) | A migration lets go of a table it cannot have | accepted |
| [0040](0040-keys-before-the-first-event.md) | Intake fetches the issuers' keys before its first event | accepted |
| [0041](0041-a-refused-read-ends-a-freeze.md) | A refused read ends a freeze | accepted |
| [0042](0042-the-agpl.md) | saravus is under the AGPL, what others load is not | accepted |
