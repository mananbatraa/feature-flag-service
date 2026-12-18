CREATE TABLE environments (
    key        text PRIMARY KEY,
    name       text NOT NULL,
    color      text NOT NULL DEFAULT '',
    version    bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE flags (
    key         text PRIMARY KEY,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    kind        text NOT NULL CHECK (kind IN ('boolean', 'string', 'number', 'json')),
    variations  jsonb NOT NULL,
    tags        text[] NOT NULL DEFAULT '{}',
    archived    boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- One row per flag per environment. The targeting itself is a JSON document
-- (rules, targets, rollouts) because it is always read and written whole.
CREATE TABLE flag_configs (
    env_key    text NOT NULL REFERENCES environments (key) ON DELETE CASCADE,
    flag_key   text NOT NULL REFERENCES flags (key) ON DELETE CASCADE,
    config     jsonb NOT NULL,
    version    bigint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (env_key, flag_key)
);
CREATE INDEX flag_configs_flag ON flag_configs (flag_key);

CREATE TABLE segments (
    env_key    text NOT NULL REFERENCES environments (key) ON DELETE CASCADE,
    key        text NOT NULL,
    data       jsonb NOT NULL,
    version    bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (env_key, key)
);

CREATE TABLE api_keys (
    id         text PRIMARY KEY,
    env_key    text NOT NULL REFERENCES environments (key) ON DELETE CASCADE,
    name       text NOT NULL,
    prefix     text NOT NULL,
    hash       text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE INDEX api_keys_env ON api_keys (env_key);

CREATE TABLE audit_log (
    id            bigserial PRIMARY KEY,
    at            timestamptz NOT NULL DEFAULT now(),
    actor         text NOT NULL,
    action        text NOT NULL,
    resource_type text NOT NULL,
    resource_key  text NOT NULL,
    env_key       text NOT NULL DEFAULT '',
    comment       text NOT NULL DEFAULT '',
    before        jsonb,
    after         jsonb
);
CREATE INDEX audit_log_resource ON audit_log (resource_type, resource_key, id DESC);
CREATE INDEX audit_log_env ON audit_log (env_key, id DESC);
