// Package store persists environments, flags, segments, API keys and the
// audit log. Business rules live in internal/service; a store only offers
// transactional reads and writes plus a change feed, so the in-memory and
// Postgres implementations stay small and are checked by one contract suite
// (internal/store/storetest).
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
)

// Errors returned by stores.
var (
	ErrNotFound = errors.New("not found")
	// ErrConflict means a resource with that key already exists.
	ErrConflict = errors.New("already exists")
	// ErrStale means an optimistic version check failed.
	ErrStale = errors.New("version mismatch")
)

// Environment is a deployment stage such as development or production.
// Version increases on every change to anything in the environment, and an
// item's version is the environment version at its last change, so SDKs can
// order updates by a single counter.
type Environment struct {
	Key       string    `json:"key"`
	Name      string    `json:"name"`
	Color     string    `json:"color,omitempty"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
}

// FlagMeta is the environment-independent part of a flag.
type FlagMeta struct {
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Kind        eval.Kind        `json:"kind"`
	Variations  []eval.Variation `json:"variations"`
	Tags        []string         `json:"tags"`
	Archived    bool             `json:"archived"`
	CreatedAt   time.Time        `json:"createdAt"`
	UpdatedAt   time.Time        `json:"updatedAt"`
}

// EnvConfig is a flag's targeting in one environment.
type EnvConfig struct {
	Enabled       bool                `json:"enabled"`
	OffVariation  int                 `json:"offVariation"`
	Fallthrough   eval.Serve          `json:"fallthrough"`
	Targets       []eval.Target       `json:"targets"`
	Rules         []eval.Rule         `json:"rules"`
	Prerequisites []eval.Prerequisite `json:"prerequisites"`
	Salt          string              `json:"salt"`
	Version       int64               `json:"version"`
	UpdatedAt     time.Time           `json:"updatedAt"`
}

// ToEval merges a flag definition and its environment config into the
// evaluable form served to SDKs.
func ToEval(m FlagMeta, c EnvConfig) eval.Flag {
	return eval.Flag{
		Key:           m.Key,
		Kind:          m.Kind,
		Variations:    m.Variations,
		Enabled:       c.Enabled,
		OffVariation:  c.OffVariation,
		Fallthrough:   c.Fallthrough,
		Targets:       c.Targets,
		Rules:         c.Rules,
		Prerequisites: c.Prerequisites,
		Salt:          c.Salt,
		Version:       c.Version,
		Archived:      m.Archived,
	}
}

// Segment is a segment stored in one environment.
type Segment struct {
	eval.Segment
	Env       string    `json:"env"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// APIKey authenticates SDKs for one environment. Only a SHA-256 hash of the
// secret is stored; Prefix is kept to recognise a key in the dashboard.
type APIKey struct {
	ID        string     `json:"id"`
	Env       string     `json:"env"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	Hash      string     `json:"-"`
	CreatedAt time.Time  `json:"createdAt"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// AuditEntry records one change: who, what, and the state before and after.
type AuditEntry struct {
	ID           int64           `json:"id"`
	At           time.Time       `json:"at"`
	Actor        string          `json:"actor"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resourceType"`
	ResourceKey  string          `json:"resourceKey"`
	Env          string          `json:"env,omitempty"`
	Comment      string          `json:"comment,omitempty"`
	Before       json.RawMessage `json:"before,omitempty"`
	After        json.RawMessage `json:"after,omitempty"`
}

// AuditFilter narrows ListAudit. Zero fields match everything; results are
// newest first, and BeforeID pages backwards.
type AuditFilter struct {
	ResourceType string
	ResourceKey  string
	Env          string
	Actor        string
	BeforeID     int64
	Limit        int
}

// UsageDefault is the UsageRow variation for evaluations that returned the
// caller's code default (an archived or malformed flag, or a wrong type).
const UsageDefault = -1

// UsageRow counts evaluations of one flag that served one variation during
// one hour (UTC) in one environment.
type UsageRow struct {
	Env       string
	Flag      string
	Variation int
	Hour      time.Time
	Count     int64
	// LastAt is when the latest of them was reported.
	LastAt time.Time
}

// UsageTotal sums a flag variation's usage.
type UsageTotal struct {
	Env       string
	Flag      string
	Variation int
	// Count covers the hours since the requested time only; FirstHour and
	// LastAt cover everything retained.
	Count     int64
	FirstHour time.Time
	LastAt    time.Time
}

// ScheduleStatus is where a scheduled change is in its life.
type ScheduleStatus string

// Schedule statuses. Only a pending change can move to another one.
const (
	SchedulePending   ScheduleStatus = "pending"
	ScheduleApplied   ScheduleStatus = "applied"
	ScheduleFailed    ScheduleStatus = "failed"
	ScheduleCancelled ScheduleStatus = "cancelled"
)

// ScheduledChange is an edit to a flag's targeting in one environment that
// the server makes at RunAt. A nil Enabled or Fallthrough leaves that part of
// the targeting as it is at that moment.
type ScheduledChange struct {
	ID          string         `json:"id"`
	Flag        string         `json:"flag"`
	Env         string         `json:"env"`
	RunAt       time.Time      `json:"runAt"`
	Enabled     *bool          `json:"enabled,omitempty"`
	Fallthrough *eval.Serve    `json:"fallthrough,omitempty"`
	Comment     string         `json:"comment,omitempty"`
	Status      ScheduleStatus `json:"status"`
	// Error says why a failed change was not applied.
	Error      string     `json:"error,omitempty"`
	CreatedBy  string     `json:"createdBy"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// ScheduleFilter narrows ListScheduledChanges. Zero fields match everything.
type ScheduleFilter struct {
	Flag string
	Env  string
	// Finished selects changes that are no longer pending, latest first.
	// Otherwise pending ones are returned in the order they must run.
	Finished bool
	// DueBy, if set, selects changes with RunAt at or before it.
	DueBy time.Time
	Limit int // 0: no limit
}

// ChangeKind says what a Change is about.
type ChangeKind string

// Change kinds.
const (
	ChangeFlag    ChangeKind = "flag"
	ChangeSegment ChangeKind = "segment"
	ChangeAPIKey  ChangeKind = "apikey"
	// ChangeSchedule: the scheduled changes of flag Key were added to,
	// cancelled or run. It concerns dashboards only; the edit a scheduled
	// change makes is published as a ChangeFlag.
	ChangeSchedule ChangeKind = "schedule"
	// ChangeResync is delivered by Listen after the change feed reconnects:
	// notifications may have been missed, so consumers reload everything.
	ChangeResync ChangeKind = "resync"
)

// Change is published, after commit, for every write that SDKs must see.
type Change struct {
	Env        string     `json:"env"`
	Kind       ChangeKind `json:"kind"`
	Key        string     `json:"key"`
	Deleted    bool       `json:"deleted,omitempty"`
	EnvVersion int64      `json:"envVersion"`
}

// Tx is a unit of work. Writes become visible, and their Changes are
// delivered to listeners, only if the function passed to InTx returns nil.
type Tx interface {
	ListEnvironments(ctx context.Context) ([]Environment, error)
	GetEnvironment(ctx context.Context, key string) (Environment, error)
	InsertEnvironment(ctx context.Context, e Environment) error
	// BumpEnvironment increments and returns the environment version. Call
	// it first in a write: it also serialises writers per environment.
	BumpEnvironment(ctx context.Context, key string) (int64, error)

	ListFlags(ctx context.Context) ([]FlagMeta, error)
	GetFlag(ctx context.Context, key string) (FlagMeta, error)
	InsertFlag(ctx context.Context, f FlagMeta) error
	UpdateFlag(ctx context.Context, f FlagMeta) error
	DeleteFlag(ctx context.Context, key string) error

	GetConfig(ctx context.Context, flag, env string) (EnvConfig, error)
	// ConfigsByEnv returns every flag's config in env, keyed by flag key.
	ConfigsByEnv(ctx context.Context, env string) (map[string]EnvConfig, error)
	// ConfigsByFlag returns a flag's config in every environment, keyed by env.
	ConfigsByFlag(ctx context.Context, flag string) (map[string]EnvConfig, error)
	// PutConfig inserts (prevVersion 0) or replaces a config whose stored
	// version is prevVersion; otherwise it returns ErrStale.
	PutConfig(ctx context.Context, flag, env string, c EnvConfig, prevVersion int64) error

	ListSegments(ctx context.Context, env string) ([]Segment, error)
	GetSegment(ctx context.Context, env, key string) (Segment, error)
	// PutSegment inserts (prevVersion 0, ErrConflict if it exists) or
	// replaces a segment whose stored version is prevVersion (else ErrStale).
	PutSegment(ctx context.Context, s Segment, prevVersion int64) error
	DeleteSegment(ctx context.Context, env, key string) error

	InsertAPIKey(ctx context.Context, k APIKey) error
	ListAPIKeys(ctx context.Context, env string) ([]APIKey, error)
	GetAPIKey(ctx context.Context, id string) (APIKey, error)
	GetAPIKeyByHash(ctx context.Context, hash string) (APIKey, error)
	RevokeAPIKey(ctx context.Context, id string, at time.Time) error

	InsertAudit(ctx context.Context, e AuditEntry) error
	ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, error)

	// InsertScheduledChange returns ErrNotFound if the flag or environment
	// does not exist. Deleting a flag deletes its scheduled changes.
	InsertScheduledChange(ctx context.Context, c ScheduledChange) error
	GetScheduledChange(ctx context.Context, id string) (ScheduledChange, error)
	ListScheduledChanges(ctx context.Context, f ScheduleFilter) ([]ScheduledChange, error)
	// FinishScheduledChange moves a pending change to its final status, or
	// returns ErrStale if it is no longer pending. Of several transactions
	// finishing the same change, exactly one succeeds.
	FinishScheduledChange(ctx context.Context, id string, status ScheduleStatus, errMsg string, at time.Time) error

	// AddUsage adds counts to the hourly rollup. Rows for flags or
	// environments that do not exist are ignored.
	AddUsage(ctx context.Context, rows []UsageRow) error
	// UsageTotals sums usage per environment, flag and variation, in that
	// order. An empty env or flag matches all.
	UsageTotals(ctx context.Context, env, flag string, since time.Time) ([]UsageTotal, error)
	// UsageHours returns a flag's hourly rows since the given time, oldest first.
	UsageHours(ctx context.Context, flag string, since time.Time) ([]UsageRow, error)
	// PruneUsage deletes hours before the given time, except each flag's
	// newest hour per environment, so "last evaluated" is never forgotten.
	PruneUsage(ctx context.Context, before time.Time) (int64, error)

	// Publish queues a change for delivery after commit.
	Publish(ctx context.Context, c Change) error
}

// Locker is implemented by stores shared between processes (Postgres) to
// serialise startup work across replicas.
type Locker interface {
	WithLock(ctx context.Context, id int64, fn func() error) error
}

// StartupLockID identifies the advisory lock held while bootstrapping.
const StartupLockID = 727274202

// WithStartupLock runs fn under the store's cross-process lock if it has
// one; an in-process store needs none.
func WithStartupLock(ctx context.Context, s Store, fn func() error) error {
	if l, ok := s.(Locker); ok {
		return l.WithLock(ctx, StartupLockID, fn)
	}
	return fn()
}

// Store is a transactional repository with a change feed.
type Store interface {
	InTx(ctx context.Context, fn func(Tx) error) error
	// Listen calls fn for every committed Change, from this process or (for
	// Postgres) any other server sharing the database, until ctx ends.
	Listen(ctx context.Context, fn func(Change)) error
	Ping(ctx context.Context) error
	Close()
}
