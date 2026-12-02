-- Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
-- Apply as the database owner after creating the cedrazeka_snapshot_service role.
BEGIN;
CREATE SCHEMA IF NOT EXISTS cedrazeka_snapshot;
REVOKE ALL ON SCHEMA cedrazeka_snapshot FROM PUBLIC;

CREATE TABLE IF NOT EXISTS cedrazeka_snapshot.snapshots (
    scope text NOT NULL DEFAULT 'default',
    snapshot_id text COLLATE "C" NOT NULL,
    kind text NOT NULL CHECK (kind IN ('connections', 'channels')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at),
    nodes_known text[] NOT NULL,
    nodes_responded text[] NOT NULL CHECK (nodes_responded <@ nodes_known),
    partial boolean NOT NULL,
    PRIMARY KEY (scope, snapshot_id)
);

CREATE INDEX IF NOT EXISTS snapshots_created ON cedrazeka_snapshot.snapshots
    (scope, created_at DESC, snapshot_id DESC);
CREATE INDEX IF NOT EXISTS snapshots_expiring ON cedrazeka_snapshot.snapshots
    (scope, expires_at, snapshot_id);

ALTER TABLE cedrazeka_snapshot.snapshots ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS snapshot_service_read ON cedrazeka_snapshot.snapshots;
CREATE POLICY snapshot_service_read ON cedrazeka_snapshot.snapshots
    FOR SELECT TO cedrazeka_snapshot_service USING (scope = 'default');
DROP POLICY IF EXISTS snapshot_service_create ON cedrazeka_snapshot.snapshots;
CREATE POLICY snapshot_service_create ON cedrazeka_snapshot.snapshots
    FOR INSERT TO cedrazeka_snapshot_service WITH CHECK (scope = 'default');
DROP POLICY IF EXISTS snapshot_service_expire ON cedrazeka_snapshot.snapshots;
CREATE POLICY snapshot_service_expire ON cedrazeka_snapshot.snapshots
    FOR DELETE TO cedrazeka_snapshot_service USING (scope = 'default' AND expires_at <= now());

REVOKE ALL ON TABLE cedrazeka_snapshot.snapshots FROM PUBLIC;
GRANT USAGE ON SCHEMA cedrazeka_snapshot TO cedrazeka_snapshot_service;
GRANT SELECT, INSERT, DELETE ON TABLE cedrazeka_snapshot.snapshots TO cedrazeka_snapshot_service;
COMMIT;
