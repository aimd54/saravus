# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Prints, for each case of an engine, the events that reached each of the
two destinations, how often the client tried, and what the driver timed;
and checks the events against both.txt, and that every request to saravus
carried a token and none to the other did.

    both-report.py DIR both.txt ENGINE"""

import json
import sys
from collections import Counter, defaultdict
from pathlib import Path

folder, expected_file, engine = Path(sys.argv[1]), sys.argv[2], sys.argv[3]
timings = defaultdict(list)
for line in open(folder / "timings.txt"):
    name, what = line.rstrip("\n").split(" ", 1)
    timings[name].append(what)
want = {}
for line in open(expected_file):
    if line.strip() and not line.startswith("#"):
        name, outcome = line.rstrip("\n").split(" ", 1)
        if name.split("/")[0] == engine:
            want[name] = outcome

got, wrong = {}, 0
for side, token in (("saravus", True), ("other", False)):
    attempts = defaultdict(list)
    for a in map(json.loads, open(folder / side / "attempts.ndjson")):
        attempts[a["fault"]].append(a)
        if a["status"] != "refused" and a["token"] != token:
            print(f"{a['fault']}: a request to {side} came {'without a' if token else 'with a'} token")
            wrong += 1
    for name in (n for n in timings if n.split("/")[0] == engine):
        events, refused = defaultdict(Counter), 0
        for a in attempts[name]:
            if a["status"] == "refused":
                refused += 1
            else:
                events[(a["job"].split(".")[-1], a["type"], a["time"])][a["status"]] += 1
        arrived = sorted(f"{job}:{kind}" for (job, kind, _), c in events.items() for _ in range(c[200]))
        got[f"{name}/to-{side}"] = ",".join(arrived) or "-"
        tries = max((sum(c.values()) for c in events.values()), default=0)
        print(f"{name}/to-{side}: {','.join(arrived) or '-'} most-tries={tries} refused-connections={refused}")
for name, what in timings.items():
    if name.split("/")[0] == engine:
        print(f"{name}: {'; '.join(what)}")
for name in sorted(got.keys() | want.keys()):
    if got.get(name) != want.get(name):
        print(f"{name}: got {got.get(name)}, want {want.get(name)}")
        wrong += 1
sys.exit(1 if wrong or not got else 0)
