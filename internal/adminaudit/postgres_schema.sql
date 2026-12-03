-- Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
-- Apply once per audit database as the dedicated schema owner.
-- The cluster administrator first creates the NOLOGIN role cedrazeka_audit_service.

BEGIN;

CREATE SCHEMA cedrazeka_audit;
REVOKE ALL ON SCHEMA cedrazeka_audit FROM PUBLIC;

CREATE TABLE cedrazeka_audit.events (
    scope      TEXT NOT NULL DEFAULT 'default',
    id         BIGINT GENERATED ALWAYS AS IDENTITY,
    event_time TIMESTAMPTZ NOT NULL,
    request_id TEXT NOT NULL CHECK (octet_length(request_id) <= 128),
    action     TEXT COLLATE "C" NOT NULL CHECK (octet_length(action) <= 128),
    actor      TEXT COLLATE "C" NOT NULL CHECK (octet_length(actor) <= 1024),
    auth       TEXT NOT NULL CHECK (octet_length(auth) <= 128),
    role       TEXT NOT NULL CHECK (octet_length(role) <= 128),
    ip         TEXT NOT NULL CHECK (octet_length(ip) <= 128),
    channel    TEXT NOT NULL CHECK (octet_length(channel) <= 4096),
    user_id    TEXT NOT NULL CHECK (octet_length(user_id) <= 4096),
    client     TEXT NOT NULL CHECK (octet_length(client) <= 4096),
    channels   TEXT[] CHECK (
        cardinality(channels) <= 16 AND octet_length(array_to_string(channels, '')) <= 4096
        AND array_position(channels, NULL) IS NULL
    ),
    users      TEXT[] CHECK (
        cardinality(users) <= 16 AND octet_length(array_to_string(users, '')) <= 4096
        AND array_position(users, NULL) IS NULL
    ),
    target_count BIGINT NOT NULL DEFAULT 0 CHECK (target_count >= 0),
    all_users  BOOLEAN NOT NULL DEFAULT false,
    result     TEXT NOT NULL CHECK (octet_length(result) <= 128),
    PRIMARY KEY (scope, id)
);

CREATE INDEX events_actor_id ON cedrazeka_audit.events (scope, actor, id);
CREATE INDEX events_action_id ON cedrazeka_audit.events (scope, action, id);
CREATE INDEX events_actor_action_id ON cedrazeka_audit.events (scope, actor, action, id);
CREATE INDEX events_time ON cedrazeka_audit.events (scope, event_time);

ALTER TABLE cedrazeka_audit.events ENABLE ROW LEVEL SECURITY;
CREATE POLICY service_default_scope ON cedrazeka_audit.events FOR SELECT TO cedrazeka_audit_service
    USING (scope = 'default');

-- Serialize service appends before assigning their IDs. An ascending cursor
-- cannot skip a lower ID that would otherwise commit after a higher one.
CREATE FUNCTION cedrazeka_audit.append_event(
    TIMESTAMPTZ, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT[], TEXT[], BIGINT, BOOLEAN, TEXT
) RETURNS VOID
LANGUAGE sql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
    SELECT pg_advisory_xact_lock(hashtext('cedrazeka_audit.events'), hashtext('default'));
    INSERT INTO cedrazeka_audit.events
        (scope, event_time, request_id, action, actor, auth, role, ip, channel, user_id, client,
         channels, users, target_count, all_users, result)
    VALUES ('default', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15);
$$;

REVOKE ALL ON TABLE cedrazeka_audit.events FROM PUBLIC;
REVOKE ALL ON FUNCTION cedrazeka_audit.append_event(
    TIMESTAMPTZ, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT[], TEXT[], BIGINT, BOOLEAN, TEXT
) FROM PUBLIC;
GRANT USAGE ON SCHEMA cedrazeka_audit TO cedrazeka_audit_service;
GRANT SELECT ON TABLE cedrazeka_audit.events TO cedrazeka_audit_service;
GRANT EXECUTE ON FUNCTION cedrazeka_audit.append_event(
    TIMESTAMPTZ, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT, TEXT[], TEXT[], BIGINT, BOOLEAN, TEXT
) TO cedrazeka_audit_service;

COMMIT;
