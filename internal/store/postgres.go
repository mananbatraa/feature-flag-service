package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// notifyChannel carries committed Changes between server replicas.
const notifyChannel = "ff_changes"

// Postgres is the production Store. Changes are sent with pg_notify inside
// the writing transaction, so Postgres delivers them exactly when the write
// commits, to every server instance that LISTENs.
type Postgres struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// OpenPostgres connects, runs pending migrations and returns the store.
func OpenPostgres(ctx context.Context, url string, log *slog.Logger) (*Postgres, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	p := &Postgres{pool: pool, log: log}
	if err := p.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return p, nil
}

// migrate applies migrations/*.sql in name order, once each, under an
// advisory lock so concurrently starting replicas do not race.
func (p *Postgres) migrate(ctx context.Context) error {
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	const lockID = 727274201
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lockID); err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lockID) //nolint:errcheck // best effort; released with the session anyway
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		var done bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name = $1)", name).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sqlText, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sqlText)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migrations (name) VALUES ($1)", name)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
		p.log.Info("applied migration", "name", name)
	}
	return nil
}

// WithLock runs fn while holding a Postgres advisory lock, so that only one
// replica at a time runs startup work such as bootstrapping environments.
func (p *Postgres) WithLock(ctx context.Context, id int64, fn func() error) error {
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", id); err != nil {
		return fmt.Errorf("advisory lock: %w", err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", id) //nolint:errcheck // released with the session anyway
	return fn()
}

// InTx implements Store.
func (p *Postgres) InTx(ctx context.Context, fn func(Tx) error) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		return fn(&pgTx{tx: tx})
	})
}

// Listen implements Store. It reconnects with backoff and emits a
// ChangeResync after every reconnect.
func (p *Postgres) Listen(ctx context.Context, fn func(Change)) error {
	backoff := 100 * time.Millisecond
	first := true
	for ctx.Err() == nil {
		err := p.listenOnce(ctx, fn, !first)
		first = false
		if ctx.Err() != nil {
			break
		}
		p.log.Warn("change feed disconnected; reconnecting", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 5*time.Second)
	}
	return nil
}

func (p *Postgres) listenOnce(ctx context.Context, fn func(Change), resync bool) error {
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+notifyChannel); err != nil {
		return err
	}
	if resync {
		fn(Change{Kind: ChangeResync})
	}
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			// Drop a connection whose LISTEN state is unknown instead of
			// returning it to the pool.
			conn.Conn().Close(context.WithoutCancel(ctx)) //nolint:errcheck // already failing
			return err
		}
		var c Change
		if err := json.Unmarshal([]byte(n.Payload), &c); err != nil {
			p.log.Error("bad change notification", "payload", n.Payload, "err", err)
			continue
		}
		fn(c)
	}
}

// Ping implements Store.
func (p *Postgres) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }

// Close implements Store.
func (p *Postgres) Close() { p.pool.Close() }

// Truncate deletes all data. Tests only.
func (p *Postgres) Truncate(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, "TRUNCATE environments, flags, flag_configs, segments, api_keys, audit_log, flag_usage, scheduled_changes RESTART IDENTITY CASCADE")
	return err
}

type pgTx struct{ tx pgx.Tx }

// insert runs an INSERT inside a savepoint, so that a unique or foreign key
// violation is reported as ErrConflict/ErrNotFound while the transaction
// stays usable (matching the in-memory store).
func (t *pgTx) insert(ctx context.Context, sql string, args ...any) error {
	return mapErr(pgx.BeginFunc(ctx, t.tx, func(sp pgx.Tx) error {
		_, err := sp.Exec(ctx, sql, args...)
		return err
	}))
}

func mapErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return ErrConflict
		case "23503": // foreign_key_violation
			return ErrNotFound
		}
	}
	return err
}

func (t *pgTx) ListEnvironments(ctx context.Context) ([]Environment, error) {
	rows, err := t.tx.Query(ctx, "SELECT key, name, color, version, created_at FROM environments ORDER BY created_at, key")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Environment, error) {
		var e Environment
		err := r.Scan(&e.Key, &e.Name, &e.Color, &e.Version, &e.CreatedAt)
		return e, err
	})
}

func (t *pgTx) GetEnvironment(ctx context.Context, key string) (Environment, error) {
	var e Environment
	err := t.tx.QueryRow(ctx, "SELECT key, name, color, version, created_at FROM environments WHERE key = $1", key).
		Scan(&e.Key, &e.Name, &e.Color, &e.Version, &e.CreatedAt)
	return e, mapErr(err)
}

func (t *pgTx) InsertEnvironment(ctx context.Context, e Environment) error {
	return t.insert(ctx, "INSERT INTO environments (key, name, color, version, created_at) VALUES ($1, $2, $3, $4, $5)",
		e.Key, e.Name, e.Color, e.Version, e.CreatedAt)
}

func (t *pgTx) BumpEnvironment(ctx context.Context, key string) (int64, error) {
	var v int64
	err := t.tx.QueryRow(ctx, "UPDATE environments SET version = version + 1 WHERE key = $1 RETURNING version", key).Scan(&v)
	return v, mapErr(err)
}

const flagCols = "key, name, description, kind, variations, tags, archived, created_at, updated_at"

func scanFlag(r pgx.Row) (FlagMeta, error) {
	var f FlagMeta
	var vars []byte
	err := r.Scan(&f.Key, &f.Name, &f.Description, &f.Kind, &vars, &f.Tags, &f.Archived, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return f, mapErr(err)
	}
	return f, json.Unmarshal(vars, &f.Variations)
}

func (t *pgTx) ListFlags(ctx context.Context) ([]FlagMeta, error) {
	rows, err := t.tx.Query(ctx, "SELECT "+flagCols+" FROM flags ORDER BY key")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (FlagMeta, error) { return scanFlag(r) })
}

func (t *pgTx) GetFlag(ctx context.Context, key string) (FlagMeta, error) {
	return scanFlag(t.tx.QueryRow(ctx, "SELECT "+flagCols+" FROM flags WHERE key = $1", key))
}

func tagsOf(f FlagMeta) []string {
	if f.Tags == nil {
		return []string{}
	}
	return f.Tags
}

func (t *pgTx) InsertFlag(ctx context.Context, f FlagMeta) error {
	vars, err := json.Marshal(f.Variations)
	if err != nil {
		return err
	}
	return t.insert(ctx, "INSERT INTO flags ("+flagCols+") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
		f.Key, f.Name, f.Description, string(f.Kind), vars, tagsOf(f), f.Archived, f.CreatedAt, f.UpdatedAt)
}

func (t *pgTx) UpdateFlag(ctx context.Context, f FlagMeta) error {
	vars, err := json.Marshal(f.Variations)
	if err != nil {
		return err
	}
	tag, err := t.tx.Exec(ctx, `UPDATE flags SET name = $2, description = $3, kind = $4, variations = $5, tags = $6,
		archived = $7, updated_at = $8 WHERE key = $1`,
		f.Key, f.Name, f.Description, string(f.Kind), vars, tagsOf(f), f.Archived, f.UpdatedAt)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (t *pgTx) DeleteFlag(ctx context.Context, key string) error {
	tag, err := t.tx.Exec(ctx, "DELETE FROM flags WHERE key = $1", key)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func scanConfig(raw []byte, version int64, updated time.Time) (EnvConfig, error) {
	var c EnvConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, err
	}
	c.Version, c.UpdatedAt = version, updated
	return c, nil
}

func (t *pgTx) GetConfig(ctx context.Context, flag, env string) (EnvConfig, error) {
	var raw []byte
	var v int64
	var at time.Time
	err := t.tx.QueryRow(ctx, "SELECT config, version, updated_at FROM flag_configs WHERE env_key = $1 AND flag_key = $2", env, flag).
		Scan(&raw, &v, &at)
	if err != nil {
		return EnvConfig{}, mapErr(err)
	}
	return scanConfig(raw, v, at)
}

func (t *pgTx) configsWhere(ctx context.Context, col, val, keyCol string) (map[string]EnvConfig, error) {
	rows, err := t.tx.Query(ctx, "SELECT "+keyCol+", config, version, updated_at FROM flag_configs WHERE "+col+" = $1", val)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]EnvConfig{}
	for rows.Next() {
		var k string
		var raw []byte
		var v int64
		var at time.Time
		if err := rows.Scan(&k, &raw, &v, &at); err != nil {
			return nil, err
		}
		c, err := scanConfig(raw, v, at)
		if err != nil {
			return nil, err
		}
		out[k] = c
	}
	return out, rows.Err()
}

func (t *pgTx) ConfigsByEnv(ctx context.Context, env string) (map[string]EnvConfig, error) {
	return t.configsWhere(ctx, "env_key", env, "flag_key")
}

func (t *pgTx) ConfigsByFlag(ctx context.Context, flag string) (map[string]EnvConfig, error) {
	return t.configsWhere(ctx, "flag_key", flag, "env_key")
}

func (t *pgTx) PutConfig(ctx context.Context, flag, env string, c EnvConfig, prev int64) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if prev == 0 {
		return t.insert(ctx, "INSERT INTO flag_configs (env_key, flag_key, config, version, updated_at) VALUES ($1, $2, $3, $4, $5)",
			env, flag, raw, c.Version, c.UpdatedAt)
	}
	tag, err := t.tx.Exec(ctx, `UPDATE flag_configs SET config = $3, version = $4, updated_at = $5
		WHERE env_key = $1 AND flag_key = $2 AND version = $6`, env, flag, raw, c.Version, c.UpdatedAt, prev)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrStale
	}
	return nil
}

func scanSegment(env string, raw []byte, v int64, created, updated time.Time) (Segment, error) {
	s := Segment{Env: env, CreatedAt: created, UpdatedAt: updated}
	if err := json.Unmarshal(raw, &s.Segment); err != nil {
		return s, err
	}
	s.Version = v
	return s, nil
}

func (t *pgTx) ListSegments(ctx context.Context, env string) ([]Segment, error) {
	rows, err := t.tx.Query(ctx, "SELECT data, version, created_at, updated_at FROM segments WHERE env_key = $1 ORDER BY key", env)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Segment, error) {
		var raw []byte
		var v int64
		var c, u time.Time
		if err := r.Scan(&raw, &v, &c, &u); err != nil {
			return Segment{}, err
		}
		return scanSegment(env, raw, v, c, u)
	})
}

func (t *pgTx) GetSegment(ctx context.Context, env, key string) (Segment, error) {
	var raw []byte
	var v int64
	var c, u time.Time
	err := t.tx.QueryRow(ctx, "SELECT data, version, created_at, updated_at FROM segments WHERE env_key = $1 AND key = $2", env, key).
		Scan(&raw, &v, &c, &u)
	if err != nil {
		return Segment{}, mapErr(err)
	}
	return scanSegment(env, raw, v, c, u)
}

func (t *pgTx) PutSegment(ctx context.Context, s Segment, prev int64) error {
	raw, err := json.Marshal(s.Segment)
	if err != nil {
		return err
	}
	if prev == 0 {
		return t.insert(ctx, "INSERT INTO segments (env_key, key, data, version, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)",
			s.Env, s.Key, raw, s.Version, s.CreatedAt, s.UpdatedAt)
	}
	tag, err := t.tx.Exec(ctx, `UPDATE segments SET data = $3, version = $4, updated_at = $5
		WHERE env_key = $1 AND key = $2 AND version = $6`, s.Env, s.Key, raw, s.Version, s.UpdatedAt, prev)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrStale
	}
	return nil
}

func (t *pgTx) DeleteSegment(ctx context.Context, env, key string) error {
	tag, err := t.tx.Exec(ctx, "DELETE FROM segments WHERE env_key = $1 AND key = $2", env, key)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const keyCols = "id, env_key, name, prefix, hash, created_at, revoked_at"

func scanKey(r pgx.Row) (APIKey, error) {
	var k APIKey
	err := r.Scan(&k.ID, &k.Env, &k.Name, &k.Prefix, &k.Hash, &k.CreatedAt, &k.RevokedAt)
	return k, mapErr(err)
}

func (t *pgTx) InsertAPIKey(ctx context.Context, k APIKey) error {
	return t.insert(ctx, "INSERT INTO api_keys ("+keyCols+") VALUES ($1, $2, $3, $4, $5, $6, $7)",
		k.ID, k.Env, k.Name, k.Prefix, k.Hash, k.CreatedAt, k.RevokedAt)
}

func (t *pgTx) ListAPIKeys(ctx context.Context, env string) ([]APIKey, error) {
	rows, err := t.tx.Query(ctx, "SELECT "+keyCols+" FROM api_keys WHERE env_key = $1 ORDER BY created_at, id", env)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (APIKey, error) { return scanKey(r) })
}

func (t *pgTx) GetAPIKey(ctx context.Context, id string) (APIKey, error) {
	return scanKey(t.tx.QueryRow(ctx, "SELECT "+keyCols+" FROM api_keys WHERE id = $1", id))
}

func (t *pgTx) GetAPIKeyByHash(ctx context.Context, hash string) (APIKey, error) {
	return scanKey(t.tx.QueryRow(ctx, "SELECT "+keyCols+" FROM api_keys WHERE hash = $1", hash))
}

func (t *pgTx) RevokeAPIKey(ctx context.Context, id string, at time.Time) error {
	tag, err := t.tx.Exec(ctx, "UPDATE api_keys SET revoked_at = COALESCE(revoked_at, $2) WHERE id = $1", id, at)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return []byte(b)
}

func (t *pgTx) InsertAudit(ctx context.Context, e AuditEntry) error {
	_, err := t.tx.Exec(ctx, `INSERT INTO audit_log (at, actor, action, resource_type, resource_key, env_key, comment, before, after)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		e.At, e.Actor, e.Action, e.ResourceType, e.ResourceKey, e.Env, e.Comment, nullJSON(e.Before), nullJSON(e.After))
	return mapErr(err)
}

func (t *pgTx) ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.ResourceType != "" {
		add("resource_type = $%d", f.ResourceType)
	}
	if f.ResourceKey != "" {
		add("resource_key = $%d", f.ResourceKey)
	}
	if f.Env != "" {
		add("env_key = $%d", f.Env)
	}
	if f.Actor != "" {
		add("lower(actor) = lower($%d)", f.Actor)
	}
	if f.BeforeID > 0 {
		add("id < $%d", f.BeforeID)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	q := "SELECT id, at, actor, action, resource_type, resource_key, env_key, comment, before, after FROM audit_log"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := t.tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditEntry, error) {
		var e AuditEntry
		var before, after []byte
		err := r.Scan(&e.ID, &e.At, &e.Actor, &e.Action, &e.ResourceType, &e.ResourceKey, &e.Env, &e.Comment, &before, &after)
		e.Before, e.After = before, after
		return e, err
	})
}

func (t *pgTx) Publish(ctx context.Context, c Change) error {
	payload, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(ctx, "SELECT pg_notify($1, $2)", notifyChannel, string(payload))
	return err
}

const scheduleCols = "id, flag_key, env_key, run_at, enabled, fallthrough, comment, status, error, created_by, created_at, finished_at"

func scanSchedule(r pgx.Row) (ScheduledChange, error) {
	var c ScheduledChange
	var serve []byte
	err := r.Scan(&c.ID, &c.Flag, &c.Env, &c.RunAt, &c.Enabled, &serve, &c.Comment, &c.Status, &c.Error, &c.CreatedBy, &c.CreatedAt, &c.FinishedAt)
	if err != nil {
		return c, mapErr(err)
	}
	if serve != nil {
		err = json.Unmarshal(serve, &c.Fallthrough)
	}
	return c, err
}

func (t *pgTx) InsertScheduledChange(ctx context.Context, c ScheduledChange) error {
	var serve json.RawMessage
	if c.Fallthrough != nil {
		b, err := json.Marshal(c.Fallthrough)
		if err != nil {
			return err
		}
		serve = b
	}
	return t.insert(ctx, "INSERT INTO scheduled_changes ("+scheduleCols+") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)",
		c.ID, c.Flag, c.Env, c.RunAt, c.Enabled, nullJSON(serve), c.Comment, string(c.Status), c.Error, c.CreatedBy, c.CreatedAt, c.FinishedAt)
}

func (t *pgTx) GetScheduledChange(ctx context.Context, id string) (ScheduledChange, error) {
	return scanSchedule(t.tx.QueryRow(ctx, "SELECT "+scheduleCols+" FROM scheduled_changes WHERE id = $1", id))
}

func (t *pgTx) ListScheduledChanges(ctx context.Context, f ScheduleFilter) ([]ScheduledChange, error) {
	where, order := "status = 'pending'", "run_at, created_at, id"
	if f.Finished {
		where, order = "status <> 'pending'", "finished_at DESC, id DESC"
	}
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(" AND "+cond, len(args))
	}
	if f.Flag != "" {
		add("flag_key = $%d", f.Flag)
	}
	if f.Env != "" {
		add("env_key = $%d", f.Env)
	}
	if !f.DueBy.IsZero() {
		add("run_at <= $%d", f.DueBy)
	}
	q := "SELECT " + scheduleCols + " FROM scheduled_changes WHERE " + where + " ORDER BY " + order
	if f.Limit > 0 {
		args = append(args, f.Limit)
		q += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := t.tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ScheduledChange, error) { return scanSchedule(r) })
}

func (t *pgTx) FinishScheduledChange(ctx context.Context, id string, status ScheduleStatus, errMsg string, at time.Time) error {
	// A concurrent finisher holds the row lock; once it commits, this UPDATE
	// re-checks the status and matches nothing.
	tag, err := t.tx.Exec(ctx, `UPDATE scheduled_changes SET status = $2, error = $3, finished_at = $4
		WHERE id = $1 AND status = 'pending'`, id, string(status), errMsg, at)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrStale
	}
	return nil
}

func (t *pgTx) AddUsage(ctx context.Context, rows []UsageRow) error {
	if len(rows) == 0 {
		return nil
	}
	n := len(rows)
	envs, flags, variations := make([]string, n), make([]string, n), make([]int32, n)
	hours, counts, lasts := make([]time.Time, n), make([]int64, n), make([]time.Time, n)
	for i, r := range rows {
		envs[i], flags[i], variations[i] = r.Env, r.Flag, int32(r.Variation) //nolint:gosec // validated to be small
		hours[i], counts[i], lasts[i] = r.Hour, r.Count, r.LastAt
	}
	// Lock the flags first (in key order): a flag deleted at the same moment
	// is then either gone before the join below or deleted after this commits,
	// never a foreign key error or a deadlock.
	if _, err := t.tx.Exec(ctx, "SELECT 1 FROM flags WHERE key = ANY($1) ORDER BY key FOR KEY SHARE", flags); err != nil {
		return err
	}
	// Grouped because one INSERT cannot upsert the same row twice; ordered so
	// that replicas flushing at the same time lock rows in the same order.
	_, err := t.tx.Exec(ctx, `
		INSERT INTO flag_usage AS f (env_key, flag_key, variation, hour, count, last_at)
		SELECT u.env, u.flag, u.variation, u.hour, sum(u.count), max(u.last_at)
		FROM unnest($1::text[], $2::text[], $3::int[], $4::timestamptz[], $5::bigint[], $6::timestamptz[])
			AS u (env, flag, variation, hour, count, last_at)
		JOIN environments e ON e.key = u.env
		JOIN flags ON flags.key = u.flag
		GROUP BY 1, 2, 3, 4
		ORDER BY 1, 2, 3, 4
		ON CONFLICT (env_key, flag_key, hour, variation) DO UPDATE
		SET count = f.count + EXCLUDED.count, last_at = greatest(f.last_at, EXCLUDED.last_at)`,
		envs, flags, variations, hours, counts, lasts)
	return mapErr(err)
}

func (t *pgTx) UsageTotals(ctx context.Context, env, flag string, since time.Time) ([]UsageTotal, error) {
	rows, err := t.tx.Query(ctx, `
		SELECT env_key, flag_key, variation, coalesce(sum(count) FILTER (WHERE hour >= $3), 0)::bigint, min(hour), max(last_at)
		FROM flag_usage
		WHERE ($1 = '' OR env_key = $1) AND ($2 = '' OR flag_key = $2)
		GROUP BY env_key, flag_key, variation
		ORDER BY env_key COLLATE "C", flag_key COLLATE "C", variation`, env, flag, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UsageTotal, error) {
		var u UsageTotal
		err := r.Scan(&u.Env, &u.Flag, &u.Variation, &u.Count, &u.FirstHour, &u.LastAt)
		return u, err
	})
}

func (t *pgTx) UsageHours(ctx context.Context, flag string, since time.Time) ([]UsageRow, error) {
	rows, err := t.tx.Query(ctx, `
		SELECT env_key, flag_key, variation, hour, count, last_at FROM flag_usage
		WHERE flag_key = $1 AND hour >= $2
		ORDER BY hour, env_key COLLATE "C", variation`, flag, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UsageRow, error) {
		var u UsageRow
		err := r.Scan(&u.Env, &u.Flag, &u.Variation, &u.Hour, &u.Count, &u.LastAt)
		return u, err
	})
}

func (t *pgTx) PruneUsage(ctx context.Context, before time.Time) (int64, error) {
	tag, err := t.tx.Exec(ctx, `
		DELETE FROM flag_usage u
		WHERE u.hour < $1 AND EXISTS (
			SELECT 1 FROM flag_usage n
			WHERE n.env_key = u.env_key AND n.flag_key = u.flag_key AND n.hour > u.hour)`, before)
	return tag.RowsAffected(), mapErr(err)
}
