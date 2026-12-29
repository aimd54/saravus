# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Prints, for each fault of an engine, the events that arrived, those
the client gave up after an answer, and what the driver timed; and checks
the outcomes against outage.txt.

    outage-report.py attempts.ndjson timings.txt outage.txt ENGINE"""

import json
import sys
from collections import Counter, defaultdict

attempts_file, timings_file, expected_file, engine = sys.argv[1:]
attempts = defaultdict(list)
for line in open(attempts_file):
    a = json.loads(line)
    attempts[a["fault"]].append(a)
timings = defaultdict(list)
for line in open(timings_file):
    name, what = line.rstrip("\n").split(" ", 1)
    timings[name].append(what)

outcomes = {}
for name in timings:
    if name.split("/")[0] != engine:
        continue
    events, refused = defaultdict(Counter), 0
    for a in attempts[name]:
        if a["status"] == "refused":
            refused += 1
        else:
            events[(a["job"], a["type"], a["time"])][a["status"]] += 1

    def named(wanted):
        """The events whose attempts are as wanted, as job:TYPE, sorted."""
        kept = sorted(f"{job.split('.')[-1]}:{kind}" for (job, kind, _), c in events.items() if wanted(c))
        return ",".join(kept) or "-"

    tries = max((sum(c.values()) for c in events.values()), default=0)
    outcomes[name] = f"arrived={named(lambda c: c[200])} twice={named(lambda c: c[200] > 1)}"
    print(f"{name}: {outcomes[name]} given-up={named(lambda c: not c[200])} most-tries={tries} "
          f"refused-connections={refused}; {'; '.join(timings[name])}")

wrong = 0
for line in open(expected_file):
    if line.startswith("#") or not line.strip():
        continue
    name, want = line.rstrip("\n").split(" ", 1)
    if name.split("/")[0] == engine and outcomes.get(name) != want:
        print(f"{name}: want {want}")
        wrong += 1
missing = set(outcomes) - {line.split(" ", 1)[0] for line in open(expected_file)}
sys.exit(1 if wrong or missing or not outcomes else 0)
