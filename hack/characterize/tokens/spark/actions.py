# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Runs one action per step in a single application. Each step waits until
the driver creates /control/spark-STEP, then writes the seconds it took to
/control/spark-STEP.done. The step stop also ends the application, right
after its action."""

import sys
import time
from pathlib import Path

from pyspark.sql import SparkSession

spark = SparkSession.builder.getOrCreate()
for step in sys.argv[1:]:
    go = Path(f"/control/spark-{step}")
    while not go.exists():
        time.sleep(0.5)
    start = time.monotonic()
    spark.range(10).write.mode("overwrite").parquet(f"/tmp/tokens/{step}")
    if step == "stop":
        spark.stop()
    Path(f"/control/spark-{step}.done").write_text(f"{time.monotonic() - start:.1f}")
spark.stop()
