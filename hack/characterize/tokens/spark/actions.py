# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
"""Runs one action per step in a single application. Each step waits until
the driver creates /control/spark-STEP, then writes /control/spark-STEP.done."""

import sys
import time
from pathlib import Path

from pyspark.sql import SparkSession

spark = SparkSession.builder.appName("token-actions").getOrCreate()
for step in sys.argv[1:]:
    go = Path(f"/control/spark-{step}")
    while not go.exists():
        time.sleep(0.5)
    spark.range(10).write.mode("overwrite").parquet(f"/tmp/tokens/{step}")
    Path(f"/control/spark-{step}.done").touch()
spark.stop()
