# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Writes, reads and failures through Trino's own client. alice is in one
# team, bruno in two, chloe in none.

# Without a retry, an event the receiver misses does not come later. The
# recorder numbers from 1 again, so this comes before any case is kept.
dc stop recorder > "$RUN/recorder.log" 2>&1
sql alice "SELECT 'while the receiver is down'"
sleep 5
dc start recorder >> "$RUN/recorder.log" 2>&1
sleep 5
sql alice "SELECT 'once it is back'"
settle 1
(($(events completed) == 1)) || die "an event the receiver missed was sent again"
drop_recordings

insert="INSERT INTO lake.sales.daily SELECT order_day, sum(amount) FROM lake.sales.orders GROUP BY order_day"
failing="INSERT INTO lake.sales.daily SELECT order_day, sum(amount) / (count(*) - count(*)) FROM lake.sales.orders GROUP BY order_day"

sql alice "CREATE VIEW lake.sales.big_orders AS SELECT order_day, amount FROM lake.sales.orders WHERE amount > 10"
keep_case create-view 1
sql alice "CREATE TABLE lake.sales.empty (order_day date)"
keep_case create-table 1
sql alice "CREATE TABLE lake.sales.by_day AS SELECT order_day, sum(amount) AS amount FROM lake.sales.orders GROUP BY order_day"
keep_case ctas 1
sql alice "CREATE TABLE lake.sales.\"Daily.2026 \"\"x\"\"\" (order_day date)"
keep_case create-table-quoted-name 1
sql alice "$insert"
keep_case insert-one-team 1
sql bruno "$insert"
keep_case insert-two-teams 1
sql chloe "$insert"
keep_case insert-no-team 1
sql alice "MERGE INTO lake.sales.daily d USING lake.sales.by_day b ON d.order_day = b.order_day WHEN MATCHED THEN UPDATE SET amount = b.amount WHEN NOT MATCHED THEN INSERT VALUES (b.order_day, b.amount)"
keep_case merge 1
sql alice "DELETE FROM lake.sales.by_day"
keep_case delete-all 1
sql alice "INSERT INTO lake.sales.daily SELECT order_day, sum(amount) FROM lake.sales.big_orders GROUP BY order_day"
keep_case insert-through-view 1

sql alice "$insert"
sql alice "$insert"
keep_case insert-twice 2
refused insert-fails-then-succeeds alice "Division by zero" --execute "$failing"
sql alice "$insert"
keep_case insert-fails-then-succeeds 2

refused missing-source alice "does not exist" --execute "INSERT INTO lake.sales.daily SELECT order_day, amount FROM lake.sales.nothing"
keep_case missing-source 1
refused missing-target alice "does not exist" --execute "INSERT INTO lake.sales.nothing SELECT order_day, amount FROM lake.sales.orders"
keep_case missing-target 1
refused missing-column alice "cannot be resolved" --execute "INSERT INTO lake.sales.daily SELECT order_day, price FROM lake.sales.orders"
keep_case missing-column 1
refused syntax-error alice "mismatched input" --execute "INSERT INTO lake.sales.daily SELEC 1"
keep_case syntax-error 1

sql_as_alice() { cli superset --session-user alice --execute "$insert" > "$RUN/cli.log" 2>&1; }
sql_as_alice || die "superset could not write as alice (see $RUN/cli.log)"
keep_case impersonation-allowed 1
refused refused-impersonation alice "cannot impersonate" --session-user bruno --execute "$insert"
keep_case refused-impersonation 1

sql alice "SELECT order_day, amount FROM lake.sales.daily"
keep_case select-untagged 1
