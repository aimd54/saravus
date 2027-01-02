# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# One application per case, so that its own end is sent during it.
# shellcheck source=spark-app.sh
. "$TOKENS/spark-app.sh"
signed team-sales 3000
spark_case() {
  : > "$OUT/control/spark-$1"
  spark_both "$1" "$SARAVUS_URL" "$OTHER_URL" "$1"
  wait_for "the application $1 ends" 120 app_ended "$1"
  [[ "$(app_exit "$1")" == 0 ]] || die "the application $1 failed"
  app_logged "$1" "" || die "reading the log of $1"
}
picks() { echo "e['job']['name'].endswith('.tokens_$1')"; }
export TYPES="COMPLETE RUNNING RUNNING START"
three_times spark_case
