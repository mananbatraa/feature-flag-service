package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func boolFlag(key string) Flag {
	return Flag{
		Key:          key,
		Kind:         KindBoolean,
		Variations:   []Variation{{Value: json.RawMessage("true")}, {Value: json.RawMessage("false")}},
		Enabled:      true,
		OffVariation: 1,
		Fallthrough:  Serve{Variation: ptr(1)},
		Salt:         "salt-" + key,
	}
}

func rollout(pct int) *Rollout {
	on := pct * 1000
	return &Rollout{Variations: []WeightedVariation{{Variation: 0, Weight: on}, {Variation: 1, Weight: TotalWeight - on}}}
}

func TestRolloutDistribution(t *testing.T) {
	f := boolFlag("dist")
	f.Fallthrough = Serve{Rollout: rollout(30)}
	rs := &Ruleset{Flags: map[string]Flag{"dist": f}}
	const n = 20000
	on := 0
	for i := range n {
		r := Evaluate(rs, "dist", Context{Key: fmt.Sprintf("ctx-%d", i)})
		if *r.Variation == 0 {
			on++
		}
	}
	got := float64(on) / n
	if math.Abs(got-0.30) > 0.015 {
		t.Fatalf("30%% rollout served %.3f", got)
	}
}

// Raising a rollout must keep everyone who already had the feature: buckets
// are stable and slices grow from the start of the hash space.
func TestRolloutIsSticky(t *testing.T) {
	f := boolFlag("sticky")
	rs := &Ruleset{Flags: map[string]Flag{}}
	served := func(pct int) map[string]bool {
		f.Fallthrough = Serve{Rollout: rollout(pct)}
		rs.Flags["sticky"] = f
		out := map[string]bool{}
		for i := range 5000 {
			k := fmt.Sprintf("u%d", i)
			if *Evaluate(rs, "sticky", Context{Key: k}).Variation == 0 {
				out[k] = true
			}
		}
		return out
	}
	small, large := served(10), served(25)
	for k := range small {
		if !large[k] {
			t.Fatalf("%s lost the feature when the rollout grew", k)
		}
	}
	if len(large) <= len(small) {
		t.Fatal("rollout did not grow")
	}
}

func TestDifferentSaltsAreIndependent(t *testing.T) {
	a, b := 0, 0
	both := 0
	for i := range 10000 {
		ctx := Context{Key: fmt.Sprintf("u%d", i)}
		x, _ := Bucket(ctx, "f1", "s", "")
		y, _ := Bucket(ctx, "f2", "s", "")
		if x < 50000 {
			a++
		}
		if y < 50000 {
			b++
		}
		if x < 50000 && y < 50000 {
			both++
		}
	}
	// Independent 50% rollouts overlap on about a quarter of contexts.
	if r := float64(both) / 10000; math.Abs(r-0.25) > 0.02 {
		t.Fatalf("overlap %.3f, want about 0.25 (a=%d b=%d)", r, a, b)
	}
}

func TestSegmentWeightedRule(t *testing.T) {
	rs := &Ruleset{Segments: map[string]Segment{"s": {
		Key: "s", Salt: "x",
		Rules: []SegmentRule{{ID: "r", Clauses: []Clause{{Attribute: "plan", Op: OpIn, Values: []any{"free"}}}, Weight: ptr(20000)}},
	}}}
	in := 0
	for i := range 10000 {
		if MatchesSegment(rs, "s", Context{Key: fmt.Sprintf("u%d", i), Attributes: map[string]any{"plan": "free"}}) {
			in++
		}
	}
	if r := float64(in) / 10000; math.Abs(r-0.20) > 0.02 {
		t.Fatalf("20%% segment rule matched %.3f", r)
	}
	if MatchesSegment(rs, "s", Context{Key: "u", Attributes: map[string]any{"plan": "pro"}}) {
		t.Fatal("clause mismatch must not match")
	}
	if MatchesSegment(rs, "missing", Context{Key: "u"}) {
		t.Fatal("unknown segment matched")
	}
}

func TestSegmentsCannotNest(t *testing.T) {
	rs := &Ruleset{Segments: map[string]Segment{
		"inner": {Key: "inner", Included: []string{"u"}},
		"outer": {Key: "outer", Rules: []SegmentRule{{ID: "r", Clauses: []Clause{{Op: OpSegmentMatch, Values: []any{"inner"}}}}}},
	}}
	if MatchesSegment(rs, "outer", Context{Key: "u"}) {
		t.Fatal("segment rules must not follow segmentMatch")
	}
}

func TestGoNativeAttributeTypes(t *testing.T) {
	f := boolFlag("native")
	f.Rules = []Rule{
		{ID: "n", Clauses: []Clause{{Attribute: "age", Op: OpGreaterThan, Values: []any{float64(20)}}}, Serve: Serve{Variation: ptr(0)}},
		{ID: "s", Clauses: []Clause{{Attribute: "tags", Op: OpIn, Values: []any{"x"}}}, Serve: Serve{Variation: ptr(0)}},
	}
	rs := &Ruleset{Flags: map[string]Flag{"native": f}}
	for _, ctx := range []Context{
		{Key: "a", Attributes: map[string]any{"age": 30}},
		{Key: "b", Attributes: map[string]any{"age": int64(30)}},
		{Key: "c", Attributes: map[string]any{"tags": []string{"y", "x"}}},
	} {
		if r := Evaluate(rs, "native", ctx); r.Reason.Kind != ReasonRuleMatch {
			t.Errorf("%s: %+v", ctx.Key, r.Reason)
		}
	}
}

func TestNilRuleset(t *testing.T) {
	r := Evaluate(nil, "x", Context{Key: "u"})
	if r.Reason.ErrorKind != ErrNotReady || r.Variation != nil {
		t.Fatalf("%+v", r)
	}
}

func TestEvaluateAllSkipsArchived(t *testing.T) {
	a, b := boolFlag("a"), boolFlag("b")
	b.Archived = true
	all := EvaluateAll(&Ruleset{Flags: map[string]Flag{"a": a, "b": b}}, Context{Key: "u"})
	if len(all) != 1 || all["a"].Variation == nil {
		t.Fatalf("%+v", all)
	}
}

func TestLongPrerequisiteChainIsMalformed(t *testing.T) {
	rs := &Ruleset{Flags: map[string]Flag{}}
	for i := range maxPrerequisiteDepth + 2 {
		f := boolFlag(fmt.Sprintf("f%d", i))
		f.Fallthrough = Serve{Variation: ptr(0)}
		if i > 0 {
			f.Prerequisites = []Prerequisite{{Key: fmt.Sprintf("f%d", i-1), Variation: 0}}
		}
		rs.Flags[f.Key] = f
	}
	if r := Evaluate(rs, "f3", Context{Key: "u"}); r.Reason.Kind != ReasonFallthrough {
		t.Fatalf("short chain: %+v", r.Reason)
	}
	top := fmt.Sprintf("f%d", maxPrerequisiteDepth+1)
	if r := Evaluate(rs, top, Context{Key: "u"}); r.Reason.ErrorKind != ErrMalformedFlag {
		t.Fatalf("deep chain: %+v", r.Reason)
	}
}

func TestSemverCompare(t *testing.T) {
	order := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1", "2"}
	for i := 0; i+1 < len(order); i++ {
		a, ok1 := parseSemver(order[i])
		b, ok2 := parseSemver(order[i+1])
		if !ok1 || !ok2 {
			t.Fatalf("parse %s / %s", order[i], order[i+1])
		}
		if a.compare(b) != -1 || b.compare(a) != 1 || a.compare(a) != 0 {
			t.Errorf("%s should sort before %s", order[i], order[i+1])
		}
	}
	a, _ := parseSemver("1.2.3+build.5")
	b, _ := parseSemver("v1.2.3")
	if a.compare(b) != 0 {
		t.Error("build metadata must not affect precedence")
	}
	for _, bad := range []string{"", "1.2.3.4", "01.2.3", "1.x", "1.2.3-", "1.2.3-a..b", "-1"} {
		if _, ok := parseSemver(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestValidateFlag(t *testing.T) {
	good := boolFlag("good")
	good.Rules = []Rule{{ID: "r1", Clauses: []Clause{{Attribute: "email", Op: OpEndsWith, Values: []any{"@x.io"}}}, Serve: Serve{Rollout: rollout(40)}}}
	good.Targets = []Target{{Variation: 0, Values: []string{"a"}}}
	if err := ValidateFlag(&good); err != nil {
		t.Fatalf("valid flag rejected: %v", err)
	}

	bad := boolFlag("Bad Key")
	bad.Variations = append(bad.Variations, Variation{Value: json.RawMessage(`"x"`)})
	bad.OffVariation = 9
	bad.Fallthrough = Serve{Rollout: &Rollout{Variations: []WeightedVariation{{Variation: 0, Weight: 10}}}}
	bad.Targets = []Target{{Variation: 0, Values: []string{"dup"}}, {Variation: 1, Values: []string{"dup"}}}
	bad.Rules = []Rule{
		{ID: "", Clauses: nil, Serve: Serve{}},
		{ID: "r", Clauses: []Clause{{Attribute: "x", Op: "bogus", Values: []any{1}}}, Serve: Serve{Variation: ptr(0), Rollout: rollout(1)}},
		{ID: "r", Clauses: []Clause{
			{Attribute: "x", Op: OpMatches, Values: []any{"("}},
			{Attribute: "x", Op: OpLessThan, Values: []any{"ten"}},
			{Attribute: "x", Op: OpAfter, Values: []any{"yesterday"}},
			{Attribute: "x", Op: OpSemverEqual, Values: []any{"one"}},
			{Attribute: "", Op: OpIn, Values: []any{map[string]any{}}},
			{Op: OpSegmentMatch, Values: []any{"Not A Key"}},
			{Attribute: "x", Op: OpContains, Values: []any{}},
		}, Serve: Serve{Variation: ptr(0)}},
	}
	bad.Prerequisites = []Prerequisite{{Key: "Bad Key", Variation: -1}}
	err := ValidateFlag(&bad)
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
	fields := map[string]bool{}
	for _, p := range ve.Problems {
		fields[p.Field] = true
	}
	for _, want := range []string{
		"key", "variations", "variations[2].value", "offVariation", "fallthrough.rollout",
		"targets[1].values", "rules[0].id", "rules[0].clauses", "rules[0].serve", "rules[1].clauses[0].op",
		"rules[1].serve", "rules[2].id", "rules[2].clauses[0].values[0]", "rules[2].clauses[1].values[0]",
		"rules[2].clauses[2].values[0]", "rules[2].clauses[3].values[0]", "rules[2].clauses[4].attribute",
		"rules[2].clauses[4].values[0]", "rules[2].clauses[5].values[0]", "rules[2].clauses[6].values",
		"prerequisites[0].key", "prerequisites[0].variation",
	} {
		if !fields[want] {
			t.Errorf("missing problem for %s (got %v)", want, err)
		}
	}
}

func TestValidateVariationsKinds(t *testing.T) {
	cases := []struct {
		kind Kind
		vals []string
		ok   bool
	}{
		{KindString, []string{`"a"`, `"b"`, `"c"`}, true},
		{KindString, []string{`"a"`, `1`}, false},
		{KindNumber, []string{`1`, `2.5`}, true},
		{KindNumber, []string{`1`, `1`}, false},
		{KindJSON, []string{`{"a":1}`, `[1,2]`, `null`}, true},
		{KindJSON, []string{`{"a":1}`, `{`}, false},
		{KindBoolean, []string{`true`}, false},
		{"weird", []string{`1`, `2`}, false},
	}
	for _, c := range cases {
		vars := make([]Variation, len(c.vals))
		for i, v := range c.vals {
			vars[i] = Variation{Value: json.RawMessage(v)}
		}
		if err := ValidateVariations(c.kind, vars); (err == nil) != c.ok {
			t.Errorf("%s %v: err=%v", c.kind, c.vals, err)
		}
	}
}

func TestValidateSegment(t *testing.T) {
	s := Segment{Key: "seg", Rules: []SegmentRule{{ID: "a", Clauses: []Clause{{Attribute: "p", Op: OpIn, Values: []any{"x"}}}, Weight: ptr(5000)}}}
	if err := ValidateSegment(&s); err != nil {
		t.Fatal(err)
	}
	s.Rules = append(s.Rules,
		SegmentRule{ID: "a", Clauses: []Clause{{Op: OpSegmentMatch, Values: []any{"other"}}}, Weight: ptr(TotalWeight + 1)},
		SegmentRule{ID: "", Clauses: nil},
	)
	err := ValidateSegment(&s)
	if err == nil {
		t.Fatal("expected errors")
	}
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
	if n := len(ve.Problems); n != 5 {
		t.Fatalf("want 5 problems, got %d: %v", n, err)
	}
}

func BenchmarkEvaluateRules(b *testing.B) {
	f := boolFlag("bench")
	for i := range 20 {
		f.Rules = append(f.Rules, Rule{ID: fmt.Sprint(i), Clauses: []Clause{
			{Attribute: "email", Op: OpEndsWith, Values: []any{fmt.Sprintf("@corp%d.com", i)}},
			{Attribute: "plan", Op: OpIn, Values: []any{"pro", "enterprise"}},
		}, Serve: Serve{Variation: ptr(0)}})
	}
	f.Fallthrough = Serve{Rollout: rollout(50)}
	rs := &Ruleset{Flags: map[string]Flag{"bench": f}}
	ctx := Context{Key: "user-123", Attributes: map[string]any{"email": "a@b.com", "plan": "pro"}}
	b.ReportAllocs()
	for b.Loop() {
		Evaluate(rs, "bench", ctx)
	}
}

func BenchmarkBucket(b *testing.B) {
	ctx := Context{Key: "user-123456"}
	b.ReportAllocs()
	for b.Loop() {
		Bucket(ctx, "checkout", "s1", "")
	}
}
