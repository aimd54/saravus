-- Copyright The saravus Authors
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE datasets (
  namespace  text        NOT NULL,
  name       text        NOT NULL,
  team       text        NOT NULL,
  topic      boolean     NOT NULL,
  first_seen timestamptz NOT NULL,
  last_seen  timestamptz NOT NULL,
  PRIMARY KEY (namespace, name)
);

CREATE TABLE jobs (
  namespace   text        NOT NULL,
  name        text        NOT NULL,
  team        text        NOT NULL,
  kind        text        NOT NULL CHECK (kind IN ('batch', 'stream', 'dashboard')),
  integration text        NOT NULL,
  first_seen  timestamptz NOT NULL,
  last_seen   timestamptz NOT NULL,
  PRIMARY KEY (namespace, name)
);

CREATE TABLE edges (
  job_namespace     text        NOT NULL,
  job_name          text        NOT NULL,
  dataset_namespace text        NOT NULL,
  dataset_name      text        NOT NULL,
  access            text        NOT NULL CHECK (access IN ('reads', 'writes')),
  first_seen        timestamptz NOT NULL,
  last_seen         timestamptz NOT NULL,
  PRIMARY KEY (job_namespace, job_name, dataset_namespace, dataset_name, access),
  FOREIGN KEY (job_namespace, job_name) REFERENCES jobs ON DELETE CASCADE,
  FOREIGN KEY (dataset_namespace, dataset_name) REFERENCES datasets ON DELETE CASCADE
);

CREATE TABLE runs (
  id            uuid        PRIMARY KEY,
  job_namespace text        NOT NULL,
  job_name      text        NOT NULL,
  parent        text        NOT NULL DEFAULT '',
  parent_at     timestamptz,
  started_at    timestamptz,
  ended_at      timestamptz,
  outcome       text        NOT NULL DEFAULT '' CHECK (outcome IN ('', 'complete', 'fail', 'abort')),
  error         text        NOT NULL DEFAULT '',
  nominal_start timestamptz,
  nominal_at    timestamptz,
  output_rows   bigint,
  FOREIGN KEY (job_namespace, job_name) REFERENCES jobs ON DELETE CASCADE
);

CREATE INDEX runs_by_job ON runs (job_namespace, job_name, (coalesce(started_at, ended_at)) DESC NULLS LAST);

CREATE TABLE events (
  key         text        PRIMARY KEY,
  received_at timestamptz NOT NULL,
  event_time  timestamptz NOT NULL,
  sender      text        NOT NULL,
  team        text        NOT NULL,
  raw         bytea       NOT NULL
);

CREATE INDEX events_by_received ON events (received_at);
