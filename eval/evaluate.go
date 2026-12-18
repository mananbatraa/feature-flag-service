package eval

import "slices"

// maxPrerequisiteDepth bounds prerequisite chains; deeper chains (or cycles)
// make the flag evaluate as malformed rather than recurse forever.
const maxPrerequisiteDepth = 16

// Evaluate evaluates flag key for ctx against a ruleset snapshot. It never
// panics on bad data: problems are reported as an ERROR reason and a nil
// variation so that callers fall back to their default value.
func Evaluate(rs *Ruleset, key string, ctx Context) Result {
	if rs == nil {
		return errorResult(ErrNotReady)
	}
	f, ok := rs.Flags[key]
	if !ok || f.Archived {
		return errorResult(ErrFlagNotFound)
	}
	e := evaluator{rs: rs}
	return e.flag(&f, ctx, 0, nil)
}

// EvaluateAll evaluates every non-archived flag in the ruleset.
func EvaluateAll(rs *Ruleset, ctx Context) map[string]Result {
	out := make(map[string]Result, len(rs.Flags))
	for k, f := range rs.Flags {
		if f.Archived {
			continue
		}
		out[k] = Evaluate(rs, k, ctx)
	}
	return out
}

type evaluator struct {
	rs *Ruleset
}

func errorResult(kind ErrorKind) Result {
	return Result{Reason: Reason{Kind: ReasonError, ErrorKind: kind}}
}

func (e *evaluator) variation(f *Flag, idx int, reason Reason) Result {
	if idx < 0 || idx >= len(f.Variations) {
		return errorResult(ErrMalformedFlag)
	}
	i := idx
	return Result{Value: f.Variations[idx].Value, Variation: &i, Reason: reason}
}

func (e *evaluator) flag(f *Flag, ctx Context, depth int, chain []string) Result {
	if !f.Enabled {
		return e.variation(f, f.OffVariation, Reason{Kind: ReasonOff})
	}
	if len(f.Prerequisites) > 0 {
		if depth >= maxPrerequisiteDepth || slices.Contains(chain, f.Key) {
			return errorResult(ErrMalformedFlag)
		}
		chain = append(chain, f.Key)
		for _, p := range f.Prerequisites {
			pf, ok := e.rs.Flags[p.Key]
			if !ok || pf.Archived {
				return e.variation(f, f.OffVariation, Reason{Kind: ReasonPrerequisiteFailed, PrerequisiteKey: p.Key})
			}
			pr := e.flag(&pf, ctx, depth+1, chain)
			if pr.Reason.Kind == ReasonError && pr.Reason.ErrorKind == ErrMalformedFlag {
				// A cycle or a broken prerequisite makes the dependent flag
				// malformed too, so the problem is visible instead of masked.
				return errorResult(ErrMalformedFlag)
			}
			if !pf.Enabled || pr.Variation == nil || *pr.Variation != p.Variation {
				return e.variation(f, f.OffVariation, Reason{Kind: ReasonPrerequisiteFailed, PrerequisiteKey: p.Key})
			}
		}
	}
	if ctx.Key != "" {
		for _, t := range f.Targets {
			if slices.Contains(t.Values, ctx.Key) {
				return e.variation(f, t.Variation, Reason{Kind: ReasonTargetMatch})
			}
		}
	}
	for i, r := range f.Rules {
		if e.clauses(r.Clauses, ctx, true) {
			idx := i
			return e.serve(f, r.Serve, ctx, Reason{Kind: ReasonRuleMatch, RuleIndex: &idx, RuleID: r.ID})
		}
	}
	return e.serve(f, f.Fallthrough, ctx, Reason{Kind: ReasonFallthrough})
}

func (e *evaluator) serve(f *Flag, s Serve, ctx Context, reason Reason) Result {
	switch {
	case s.Variation != nil:
		return e.variation(f, *s.Variation, reason)
	case s.Rollout != nil && len(s.Rollout.Variations) > 0:
		b, _ := Bucket(ctx, f.Key, f.Salt, s.Rollout.BucketBy)
		reason.InRollout = true
		sum := 0
		for _, wv := range s.Rollout.Variations {
			sum += wv.Weight
			if b < sum {
				return e.variation(f, wv.Variation, reason)
			}
		}
		// Weights summing to less than 100% (a misconfiguration the API
		// rejects) put the remainder in the last slice.
		last := s.Rollout.Variations[len(s.Rollout.Variations)-1]
		return e.variation(f, last.Variation, reason)
	}
	return errorResult(ErrMalformedFlag)
}

// clauses reports whether all clauses match (AND). allowSegments is false
// inside segment rules so that segments cannot reference each other.
func (e *evaluator) clauses(cs []Clause, ctx Context, allowSegments bool) bool {
	for _, c := range cs {
		if !e.clause(c, ctx, allowSegments) {
			return false
		}
	}
	return true
}

func (e *evaluator) clause(c Clause, ctx Context, allowSegments bool) bool {
	if c.Op == OpSegmentMatch {
		if !allowSegments {
			return false
		}
		m := false
		for _, v := range c.Values {
			if k, ok := v.(string); ok {
				if s, ok := e.rs.Segments[k]; ok && e.segment(&s, ctx) {
					m = true
					break
				}
			}
		}
		return m != c.Negate
	}
	attr, ok := ctx.Get(c.Attribute)
	if !ok {
		return false
	}
	values := []any{attr}
	if list, isList := attr.([]any); isList {
		values = list
	} else if list, isList := attr.([]string); isList {
		values = make([]any, len(list))
		for i, s := range list {
			values[i] = s
		}
	}
	m := false
outer:
	for _, a := range values {
		for _, w := range c.Values {
			if matchOne(c.Op, a, w) {
				m = true
				break outer
			}
		}
	}
	return m != c.Negate
}

func (e *evaluator) segment(s *Segment, ctx Context) bool {
	if ctx.Key != "" {
		if slices.Contains(s.Included, ctx.Key) {
			return true
		}
		if slices.Contains(s.Excluded, ctx.Key) {
			return false
		}
	}
	for _, r := range s.Rules {
		if !e.clauses(r.Clauses, ctx, false) {
			continue
		}
		if r.Weight == nil {
			return true
		}
		b, ok := Bucket(ctx, s.Key, s.Salt, r.BucketBy)
		if ok && b < *r.Weight {
			return true
		}
	}
	return false
}

// MatchesSegment reports whether ctx is in segment key of rs.
func MatchesSegment(rs *Ruleset, key string, ctx Context) bool {
	s, ok := rs.Segments[key]
	if !ok {
		return false
	}
	e := evaluator{rs: rs}
	return e.segment(&s, ctx)
}
