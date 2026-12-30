# Licensing

saravus is free software under the GNU Affero General Public License, version
3 only ([LICENSE](LICENSE)). The parts that people load, copy or edit beside
their own code are under the Apache License 2.0. This page is a summary: the
licence texts decide.

| What | Licence |
|---|---|
| Everything not listed below | [AGPL-3.0-only](LICENSE) |
| `senders/`: the code that Spark, Flink, Airflow and Superset load | [Apache-2.0](senders/LICENSE) |
| `charts/`: the Helm chart | [Apache-2.0](charts/saravus/LICENSE) |
| `alerts/`: the alert rules | [Apache-2.0](alerts/LICENSE) |
| The database migrations 0001 to 0012, which v0.2.0 released | [Apache-2.0](LICENSES/Apache-2.0.txt) |
| Third-party code | its own, as [NOTICE](NOTICE), [LICENSES/go-modules.txt](LICENSES/go-modules.txt) and the interface's `/licenses.md` say |

A file's header names its licence. Files that can hold none, such as JSON, are
under the licence of their folder, unless they come from a third party.

## What the AGPL asks

Anyone may run saravus, inside a company too, change it and pass it on. Whoever
passes it on, changed or not, does so under the AGPL and with its source.
Whoever changes it and lets others use it over a network offers those people
the source of the changed version.

The interface has a "Source code" link for that. It leads to the commit the
binary was built from. If you run a modified saravus, set `sourceURL` in its
[configuration](docs/saravus.example.yaml) to the address of your own source.

An engine that sends events to saravus, or a tool that reads its API over the
network, is a program of its own, and the senders it loads are under
Apache-2.0.

## Earlier versions

v0.1.0-rc.1, v0.1.0-rc.2, v0.1.0, v0.2.0 and every commit published before the
change to the AGPL were published under Apache-2.0, and remain available under
it.

## Commercial licences

Licences without the AGPL's conditions are not offered yet.

saravus uses elkjs, which is offered under the EPL-2.0 or the GPL-3.0 or later,
under the GPL. The EPL alone does not combine with the AGPL. A build under a
commercial licence would use elkjs under the EPL-2.0 instead.

## Name and logo

No licence here covers the name saravus or its logo. You may say that your
work is based on saravus or works with it. Give a modified version that you
publish another name and logo.

## Contributions

[CONTRIBUTING.md](CONTRIBUTING.md) says which contributions are accepted.
