-- Hourly rollup of flag evaluations reported by SDKs. variation is the index
-- that was served, or -1 when the caller got its code default. Replicas add
-- to the same rows, so counts are upserted, never overwritten.
CREATE TABLE flag_usage (
    env_key   text NOT NULL REFERENCES environments (key) ON DELETE CASCADE,
    flag_key  text NOT NULL REFERENCES flags (key) ON DELETE CASCADE,
    variation integer NOT NULL,
    hour      timestamptz NOT NULL,
    count     bigint NOT NULL,
    last_at   timestamptz NOT NULL,
    PRIMARY KEY (env_key, flag_key, hour, variation)
);
CREATE INDEX flag_usage_flag ON flag_usage (flag_key);
CREATE INDEX flag_usage_hour ON flag_usage (hour);
