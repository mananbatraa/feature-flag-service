package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/mananbatraa/feature-flag-service/eval"
)

// SeedDemo creates a few example flags and a segment so a fresh install has
// something to look at. It does nothing if any flag exists. It returns an
// SDK key for the first environment ("" if nothing was seeded).
func (s *Service) SeedDemo(ctx context.Context, actor string) (string, error) {
	flags, err := s.ListFlags(ctx)
	if err != nil || len(flags) > 0 {
		return "", err
	}
	envs, err := s.ListEnvironments(ctx)
	if err != nil {
		return "", err
	}
	if len(envs) == 0 {
		return "", errors.New("no environments to seed")
	}
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

	for _, e := range envs {
		if _, err := s.SaveSegment(ctx, actor, e.Key, SegmentInput{
			Key: "beta-testers", Name: "Beta testers", Description: "Opted into early features",
			Included: []string{"user-ada", "user-grace"},
			Rules: []eval.SegmentRule{{ID: "staff", Clauses: []eval.Clause{
				{Attribute: "email", Op: eval.OpEndsWith, Values: []any{"@example.com"}},
			}}},
		}, true); err != nil {
			return "", err
		}
	}

	if _, err := s.CreateFlag(ctx, actor, CreateFlagInput{
		Key: "new-checkout", Name: "New checkout flow", Description: "Single-page checkout with saved cards",
		Kind: eval.KindBoolean, Tags: []string{"checkout", "web"},
	}); err != nil {
		return "", err
	}
	if _, err := s.CreateFlag(ctx, actor, CreateFlagInput{
		Key: "banner-text", Name: "Homepage banner", Kind: eval.KindString, Tags: []string{"marketing"},
		Variations: []eval.Variation{
			{Value: raw("Welcome!"), Name: "Default"},
			{Value: raw("Try the new checkout"), Name: "Beta"},
			{Value: raw("Winter sale: 20% off"), Name: "Sale"},
		},
	}); err != nil {
		return "", err
	}
	if _, err := s.CreateFlag(ctx, actor, CreateFlagInput{
		Key: "search-config", Name: "Search ranking config", Kind: eval.KindJSON, Tags: []string{"search"},
		Variations: []eval.Variation{
			{Value: raw(map[string]any{"algorithm": "bm25", "limit": 20}), Name: "BM25"},
			{Value: raw(map[string]any{"algorithm": "hybrid", "limit": 20, "rerank": true}), Name: "Hybrid"},
		},
	}); err != nil {
		return "", err
	}

	// Development: the new checkout is on for beta testers and 25% of
	// everyone else.
	dev := envs[0].Key
	f, err := s.GetFlag(ctx, "new-checkout")
	if err != nil {
		return "", err
	}
	c := f.Environments[dev]
	on := 0
	if _, err := s.UpdateConfig(ctx, actor, "new-checkout", dev, ConfigInput{
		Enabled: true, OffVariation: c.OffVariation, Version: c.Version,
		Rules: []eval.Rule{{ID: "beta", Description: "Beta testers always get it", Clauses: []eval.Clause{
			{Op: eval.OpSegmentMatch, Values: []any{"beta-testers"}},
		}, Serve: eval.Serve{Variation: &on}}},
		Fallthrough: eval.Serve{Rollout: &eval.Rollout{Variations: []eval.WeightedVariation{
			{Variation: 0, Weight: 25000}, {Variation: 1, Weight: 75000},
		}}},
		Comment: "demo data",
	}); err != nil {
		return "", err
	}
	if _, err := s.SetEnabled(ctx, actor, "banner-text", dev, true, "demo data"); err != nil {
		return "", err
	}
	_, secret, err := s.CreateAPIKey(ctx, actor, dev, "Demo key")
	return secret, err
}
