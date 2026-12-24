-- node-performance analytics read model (ADR 0014).
--
-- This is the ANALYTICAL database, separate from the OLTP database. It is
-- written only by cmd/np-projector and read (read-only) by cmd/np-reports.
-- Everything here is a projection of this context's own two topics
-- (retailnetwork.node-performance.events and .analytics), not a source of
-- truth, and can be dropped and rebuilt from them.
--
-- NO PII, no free text: node ids, codes, rates, counts and instants only.

-- Idempotency: every applied CloudEvents id is recorded here exactly once, in
-- the SAME transaction as its effect on a fact table. occurred_at is the
-- event's CloudEvents `time` (the basis of /reports/freshness).
CREATE TABLE analytics_processed_events (
    event_id    TEXT        PRIMARY KEY,
    event_type  TEXT        NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    applied_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per NodeScorecardUpdated. grade is stored normalised (A, B, C, D,
-- PROVISIONAL, UNRECOGNISED). The reports keep the last row of each node,
-- window and UTC day; the aggregate in the OLTP database keeps only the latest.
CREATE TABLE scorecard_observations (
    event_id                     TEXT             PRIMARY KEY,
    node_id                      TEXT             NOT NULL CHECK (node_id <> ''),
    score_window                 TEXT             NOT NULL CHECK (score_window IN ('7d', '30d')),
    grade                        TEXT             NOT NULL CHECK (grade <> ''),
    on_time_handover_rate        DOUBLE PRECISION NOT NULL CHECK (on_time_handover_rate BETWEEN 0 AND 1),
    late_ack_rate                DOUBLE PRECISION NOT NULL CHECK (late_ack_rate BETWEEN 0 AND 1),
    reject_rate                  DOUBLE PRECISION NOT NULL CHECK (reject_rate BETWEEN 0 AND 1),
    expiry_rate                  DOUBLE PRECISION NOT NULL CHECK (expiry_rate BETWEEN 0 AND 1),
    promise_kept_rate            DOUBLE PRECISION NOT NULL CHECK (promise_kept_rate BETWEEN 0 AND 1),
    feed_freshness_p95_minutes   INTEGER          NOT NULL CHECK (feed_freshness_p95_minutes >= 0),
    observations                 INTEGER          NOT NULL CHECK (observations >= 0),
    computed_at                  TIMESTAMPTZ      NOT NULL
);

-- One row per NodeTierEligibilityChanged (two per flip, one per tier). tier and
-- metric are stored normalised.
CREATE TABLE tier_changes (
    event_id     TEXT             PRIMARY KEY,
    node_id      TEXT             NOT NULL CHECK (node_id <> ''),
    tier         TEXT             NOT NULL CHECK (tier <> ''),
    eligible     BOOLEAN          NOT NULL,
    metric       TEXT             NOT NULL CHECK (metric <> ''),
    value        DOUBLE PRECISION NOT NULL CHECK (value >= 0),
    threshold    DOUBLE PRECISION NOT NULL CHECK (threshold >= 0),
    score_window TEXT             NOT NULL CHECK (score_window IN ('7d', '30d')),
    changed_at   TIMESTAMPTZ      NOT NULL
);

-- One row per NodeThresholdBreached (analytics topic only). Its payload has no
-- instant: breached_at is the CloudEvents time. metric is stored normalised.
CREATE TABLE threshold_breaches (
    event_id     TEXT             PRIMARY KEY,
    node_id      TEXT             NOT NULL CHECK (node_id <> ''),
    metric       TEXT             NOT NULL CHECK (metric <> ''),
    value        DOUBLE PRECISION NOT NULL CHECK (value >= 0),
    threshold    DOUBLE PRECISION NOT NULL CHECK (threshold >= 0),
    score_window TEXT             NOT NULL CHECK (score_window IN ('7d', '30d')),
    breached_at  TIMESTAMPTZ      NOT NULL
);

-- The reports filter each fact on its business instant.
CREATE INDEX idx_scorecard_observations_computed_at ON scorecard_observations (computed_at);
CREATE INDEX idx_scorecard_observations_node ON scorecard_observations (node_id, score_window, computed_at);
CREATE INDEX idx_tier_changes_changed_at ON tier_changes (changed_at);
CREATE INDEX idx_tier_changes_node_tier ON tier_changes (node_id, tier, changed_at);
CREATE INDEX idx_threshold_breaches_breached_at ON threshold_breaches (breached_at);
CREATE INDEX idx_analytics_processed_events_occurred_at ON analytics_processed_events (occurred_at);
