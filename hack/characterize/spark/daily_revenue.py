# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
"""Sums one day's orders from ingest.orders into gold.revenue. With "fail"
as its second argument it raises an error while the job runs."""

import sys

from pyspark.sql import SparkSession
from pyspark.sql import functions as F

day, mode = sys.argv[1], sys.argv[2]
spark = SparkSession.builder.appName("daily-revenue").getOrCreate()
spark.sql("CREATE TABLE IF NOT EXISTS lake.gold.revenue (order_day STRING, revenue BIGINT) USING iceberg")
orders = spark.table("lake.ingest.orders").where(F.col("order_day") == day)
amount = F.raise_error(F.lit("deliberate failure")).cast("int") if mode == "fail" else F.col("amount")
revenue = orders.groupBy("order_day").agg(F.sum(amount).cast("bigint").alias("revenue"))
revenue.writeTo("lake.gold.revenue").append()
spark.stop()
