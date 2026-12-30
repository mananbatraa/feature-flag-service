-- Changes to a flag's targeting that the server applies at run_at. A NULL
-- enabled or fallthrough leaves that part of the targeting as it is. Finished
-- rows are kept as history and go away with their flag.
CREATE TABLE scheduled_changes (
    id          text PRIMARY KEY,
    flag_key    text NOT NULL REFERENCES flags (key) ON DELETE CASCADE,
    env_key     text NOT NULL REFERENCES environments (key) ON DELETE CASCADE,
    run_at      timestamptz NOT NULL,
    enabled     boolean,
    fallthrough jsonb,
    comment     text NOT NULL DEFAULT '',
    status      text NOT NULL CHECK (status IN ('pending', 'applied', 'failed', 'cancelled')),
    error       text NOT NULL DEFAULT '',
    created_by  text NOT NULL,
    created_at  timestamptz NOT NULL,
    finished_at timestamptz,
    CHECK (enabled IS NOT NULL OR fallthrough IS NOT NULL)
);
-- Every replica asks "what is due?" about once a second.
CREATE INDEX scheduled_changes_due ON scheduled_changes (run_at) WHERE status = 'pending';
CREATE INDEX scheduled_changes_flag ON scheduled_changes (flag_key);
