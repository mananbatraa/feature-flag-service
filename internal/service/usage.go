package service

import (
	"context"
	"slices"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/store"
)

// MaxUsageDays is the longest usage report.
const MaxUsageDays = 30

// PermanentTag marks flags that are meant to stay (kill switches, operational
// limits): they are never suggested for removal.
const PermanentTag = "permanent"

// UsageStatus says whether a flag still earns its place in the code.
type UsageStatus string

// Usage statuses.
const (
	// UsageActive: evaluated, and still deciding something.
	UsageActive UsageStatus = "active"
	// UsageLaunched: evaluated, but everyone has received the same variation
	// for the whole window and the targeting allows no other. The check can
	// be replaced by that value.
	UsageLaunched UsageStatus = "launched"
	// UsageInactive: not evaluated during the window. Probably already gone
	// from the code.
	UsageInactive UsageStatus = "inactive"
	// UsageNew: not evaluated yet, but created during the window.
	UsageNew UsageStatus = "new"
	// UsageUnknown: not evaluated as far as we know, but SDKs in this
	// environment have not been reporting for the whole window.
	UsageUnknown UsageStatus = "unknown"
)

// VariationCount is how often a variation was served; a nil Variation means
// the caller's code default.
type VariationCount struct {
	Variation *int  `json:"variation"`
	Count     int64 `json:"count"`
}

// FlagUsageSummary is one flag's usage in one environment.
type FlagUsageSummary struct {
	Flag            string           `json:"flag"`
	Status          UsageStatus      `json:"status"`
	Total           int64            `json:"total"`
	LastEvaluatedAt *time.Time       `json:"lastEvaluatedAt"`
	Variations      []VariationCount `json:"variations"`
}

// EnvUsageReport summarises every flag in one environment.
type EnvUsageReport struct {
	Environment string `json:"environment"`
	Days        int    `json:"days"`
	// ReportingSince is the earliest usage on record (nil: none).
	ReportingSince *time.Time         `json:"reportingSince"`
	Items          []FlagUsageSummary `json:"items"`
}

// UsageBucket is one bar of a usage chart.
type UsageBucket struct {
	Start  time.Time        `json:"start"`
	Counts []VariationCount `json:"counts"`
}

// FlagEnvUsage is a flag's usage in one environment over time.
type FlagEnvUsage struct {
	FlagUsageSummary
	// Series has one bucket per interval, oldest first, without gaps.
	Series []UsageBucket `json:"series"`
}

// FlagUsageReport is one flag's usage in every environment.
type FlagUsageReport struct {
	Days         int                     `json:"days"`
	Interval     string                  `json:"interval"` // "hour" or "day" (UTC)
	Environments map[string]FlagEnvUsage `json:"environments"`
}

func variationPtr(v int) *int {
	if v == store.UsageDefault {
		return nil
	}
	return &v
}

// usageWindow is the span covered by a report: whole UTC hours for one day,
// whole UTC days otherwise, in both cases ending with the current one.
func usageWindow(now time.Time, days int) (since time.Time, step time.Duration, buckets int) {
	if days == 1 {
		return now.UTC().Truncate(time.Hour).Add(-23 * time.Hour), time.Hour, 24
	}
	const day = 24 * time.Hour
	return now.UTC().Truncate(day).Add(-time.Duration(days-1) * day), day, days
}

// constantVariation returns the one variation a config can serve, or false
// if the result depends on the context or on another flag.
func constantVariation(c store.EnvConfig) (int, bool) {
	if !c.Enabled {
		return c.OffVariation, true
	}
	if len(c.Prerequisites) > 0 || len(c.Rules) > 0 || len(c.Targets) > 0 {
		return 0, false
	}
	if c.Fallthrough.Variation != nil {
		return *c.Fallthrough.Variation, true
	}
	if r := c.Fallthrough.Rollout; r != nil {
		only, n := 0, 0
		for _, wv := range r.Variations {
			if wv.Weight > 0 {
				only, n = wv.Variation, n+1
			}
		}
		return only, n == 1
	}
	return 0, false
}

// summarize derives a flag's status in one environment. isPrereq means
// another flag there depends on it: SDKs do not report those evaluations, and
// removing the flag would break the dependent. isScheduled means a change to
// it is pending, so what it serves is about to be decided again.
func summarize(f store.FlagMeta, c store.EnvConfig, totals []store.UsageTotal, since time.Time, reportingSince *time.Time, isPrereq, isScheduled bool) FlagUsageSummary {
	s := FlagUsageSummary{Flag: f.Key, Variations: []VariationCount{}}
	served := []int{}
	for _, t := range totals {
		if s.LastEvaluatedAt == nil || t.LastAt.After(*s.LastEvaluatedAt) {
			at := t.LastAt.UTC()
			s.LastEvaluatedAt = &at
		}
		if t.Count > 0 {
			s.Total += t.Count
			s.Variations = append(s.Variations, VariationCount{Variation: variationPtr(t.Variation), Count: t.Count})
			served = append(served, t.Variation)
		}
	}
	permanent := slices.Contains(f.Tags, PermanentTag)
	switch {
	case permanent || isPrereq || isScheduled:
		s.Status = UsageActive
	case s.Total > 0:
		s.Status = UsageActive
		if v, ok := constantVariation(c); ok && c.UpdatedAt.Before(since) && len(served) == 1 && served[0] == v {
			s.Status = UsageLaunched
		}
	case !f.CreatedAt.Before(since):
		s.Status = UsageNew
	case reportingSince == nil || reportingSince.After(since):
		s.Status = UsageUnknown
	default:
		s.Status = UsageInactive
	}
	return s
}

// envUsage computes what summarize needs to know about an environment.
type envUsage struct {
	configs        map[string]store.EnvConfig
	prereqs        map[string]bool
	scheduled      map[string]bool
	totals         map[string][]store.UsageTotal
	reportingSince *time.Time
}

func loadEnvUsage(ctx context.Context, tx store.Tx, env string, archived map[string]bool, since time.Time) (envUsage, error) {
	u := envUsage{prereqs: map[string]bool{}, scheduled: map[string]bool{}, totals: map[string][]store.UsageTotal{}}
	var err error
	if u.configs, err = tx.ConfigsByEnv(ctx, env); err != nil {
		return u, err
	}
	for key, c := range u.configs {
		if archived[key] {
			continue
		}
		for _, p := range c.Prerequisites {
			u.prereqs[p.Key] = true
		}
	}
	pending, err := tx.ListScheduledChanges(ctx, store.ScheduleFilter{Env: env})
	if err != nil {
		return u, err
	}
	for _, c := range pending {
		u.scheduled[c.Flag] = true
	}
	totals, err := tx.UsageTotals(ctx, env, "", since)
	if err != nil {
		return u, err
	}
	var inWindow int64
	for _, t := range totals {
		u.totals[t.Flag] = append(u.totals[t.Flag], t)
		inWindow += t.Count
		if u.reportingSince == nil || t.FirstHour.Before(*u.reportingSince) {
			at := t.FirstHour.UTC()
			u.reportingSince = &at
		}
	}
	if inWindow == 0 {
		// Nothing at all was reported lately: the SDKs stopped reporting (or
		// the environment is idle), which says nothing about single flags.
		u.reportingSince = nil
	}
	return u, nil
}

func archivedSet(flags []store.FlagMeta) map[string]bool {
	out := map[string]bool{}
	for _, f := range flags {
		if f.Archived {
			out[f.Key] = true
		}
	}
	return out
}

// EnvUsage summarises the last days of usage of every flag in env, archived
// ones included (code may still be asking for them).
func (s *Service) EnvUsage(ctx context.Context, env string, days int) (EnvUsageReport, error) {
	since, _, _ := usageWindow(s.now(), days)
	out := EnvUsageReport{Environment: env, Days: days, Items: []FlagUsageSummary{}}
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.GetEnvironment(ctx, env); err != nil {
			return err
		}
		flags, err := tx.ListFlags(ctx)
		if err != nil {
			return err
		}
		u, err := loadEnvUsage(ctx, tx, env, archivedSet(flags), since)
		if err != nil {
			return err
		}
		out.ReportingSince = u.reportingSince
		for _, f := range flags {
			out.Items = append(out.Items, summarize(f, u.configs[f.Key], u.totals[f.Key], since, u.reportingSince, u.prereqs[f.Key], u.scheduled[f.Key]))
		}
		return nil
	})
	return out, err
}

// FlagUsage returns the last days of usage of one flag in every environment.
func (s *Service) FlagUsage(ctx context.Context, key string, days int) (FlagUsageReport, error) {
	since, step, n := usageWindow(s.now(), days)
	out := FlagUsageReport{Days: days, Interval: "day", Environments: map[string]FlagEnvUsage{}}
	if step == time.Hour {
		out.Interval = "hour"
	}
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		f, err := tx.GetFlag(ctx, key)
		if err != nil {
			return err
		}
		flags, err := tx.ListFlags(ctx)
		if err != nil {
			return err
		}
		envs, err := tx.ListEnvironments(ctx)
		if err != nil {
			return err
		}
		archived := archivedSet(flags)
		for _, e := range envs {
			u, err := loadEnvUsage(ctx, tx, e.Key, archived, since)
			if err != nil {
				return err
			}
			series := make([]UsageBucket, n)
			for i := range series {
				series[i] = UsageBucket{Start: since.Add(time.Duration(i) * step), Counts: []VariationCount{}}
			}
			out.Environments[e.Key] = FlagEnvUsage{
				FlagUsageSummary: summarize(f, u.configs[key], u.totals[key], since, u.reportingSince, u.prereqs[key], u.scheduled[key]),
				Series:           series,
			}
		}
		rows, err := tx.UsageHours(ctx, key, since)
		if err != nil {
			return err
		}
		for _, r := range rows {
			i := int(r.Hour.Sub(since) / step)
			eu, ok := out.Environments[r.Env]
			if !ok || i < 0 || i >= n {
				continue
			}
			counts := &eu.Series[i].Counts
			v := variationPtr(r.Variation)
			j := slices.IndexFunc(*counts, func(c VariationCount) bool {
				return (c.Variation == nil) == (v == nil) && (v == nil || *c.Variation == *v)
			})
			if j < 0 {
				*counts = append(*counts, VariationCount{Variation: v, Count: r.Count})
			} else {
				(*counts)[j].Count += r.Count
			}
		}
		return nil
	})
	return out, err
}
