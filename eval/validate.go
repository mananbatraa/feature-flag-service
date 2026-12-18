package eval

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// ValidationError lists every problem found in a flag or segment, keyed by a
// JSON-path-like field name, so the dashboard can point at the bad input.
type ValidationError struct {
	Problems []Problem `json:"problems"`
}

// Problem is one validation failure.
type Problem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		parts[i] = p.Field + ": " + p.Message
	}
	return "invalid: " + strings.Join(parts, "; ")
}

type validator struct{ problems []Problem }

func (v *validator) add(field, format string, args ...any) {
	v.problems = append(v.problems, Problem{Field: field, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) err() error {
	if len(v.problems) == 0 {
		return nil
	}
	return &ValidationError{Problems: v.problems}
}

// KeyPattern is the allowed shape of flag, segment and environment keys.
var KeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)

// ValidateKey checks a resource key.
func ValidateKey(key string) error {
	if !KeyPattern.MatchString(key) {
		return &ValidationError{Problems: []Problem{{Field: "key", Message: "must be 1-100 chars of a-z, 0-9, '.', '_' or '-', starting with a letter or digit"}}}
	}
	return nil
}

// ValidateVariations checks that variations fit the kind.
func ValidateVariations(kind Kind, vars []Variation) error {
	v := &validator{}
	v.variations(kind, vars)
	return v.err()
}

func (v *validator) variations(kind Kind, vars []Variation) {
	if !kind.Valid() {
		v.add("kind", "must be one of boolean, string, number, json")
		return
	}
	if len(vars) < 2 {
		v.add("variations", "a flag needs at least two variations")
	}
	if kind == KindBoolean && len(vars) != 2 {
		v.add("variations", "a boolean flag has exactly two variations")
	}
	seen := map[string]bool{}
	for i, va := range vars {
		field := fmt.Sprintf("variations[%d].value", i)
		var x any
		if err := json.Unmarshal(va.Value, &x); err != nil || len(va.Value) == 0 {
			v.add(field, "must be valid JSON")
			continue
		}
		ok := true
		switch kind {
		case KindBoolean:
			_, ok = x.(bool)
		case KindString:
			_, ok = x.(string)
		case KindNumber:
			_, ok = x.(float64)
		}
		if !ok {
			v.add(field, "must be a %s", kind)
		}
		canon, _ := json.Marshal(x)
		if seen[string(canon)] {
			v.add(field, "duplicate variation value")
		}
		seen[string(canon)] = true
	}
}

// ValidateFlag checks a flag's per-environment configuration against its
// variations. It does not check that prerequisite flags exist; the store does.
func ValidateFlag(f *Flag) error {
	v := &validator{}
	if err := ValidateKey(f.Key); err != nil {
		v.add("key", "invalid flag key")
	}
	v.variations(f.Kind, f.Variations)
	n := len(f.Variations)
	v.index("offVariation", f.OffVariation, n)
	v.serve("fallthrough", f.Fallthrough, n)
	targeted := map[string]bool{}
	for i, t := range f.Targets {
		field := fmt.Sprintf("targets[%d]", i)
		v.index(field+".variation", t.Variation, n)
		for _, val := range t.Values {
			if targeted[val] {
				v.add(field+".values", "context key %q is targeted more than once", val)
			}
			targeted[val] = true
		}
	}
	ids := map[string]bool{}
	for i, r := range f.Rules {
		field := fmt.Sprintf("rules[%d]", i)
		if r.ID == "" {
			v.add(field+".id", "required")
		} else if ids[r.ID] {
			v.add(field+".id", "duplicate rule id")
		}
		ids[r.ID] = true
		if len(r.Clauses) == 0 {
			v.add(field+".clauses", "a rule needs at least one clause")
		}
		for j, c := range r.Clauses {
			v.clause(fmt.Sprintf("%s.clauses[%d]", field, j), c, true)
		}
		v.serve(field+".serve", r.Serve, n)
	}
	for i, p := range f.Prerequisites {
		field := fmt.Sprintf("prerequisites[%d]", i)
		if p.Key == f.Key {
			v.add(field+".key", "a flag cannot be its own prerequisite")
		}
		if p.Variation < 0 {
			v.add(field+".variation", "must be >= 0")
		}
	}
	return v.err()
}

// ValidateSegment checks a segment definition.
func ValidateSegment(s *Segment) error {
	v := &validator{}
	if err := ValidateKey(s.Key); err != nil {
		v.add("key", "invalid segment key")
	}
	ids := map[string]bool{}
	for i, r := range s.Rules {
		field := fmt.Sprintf("rules[%d]", i)
		if r.ID == "" {
			v.add(field+".id", "required")
		} else if ids[r.ID] {
			v.add(field+".id", "duplicate rule id")
		}
		ids[r.ID] = true
		if len(r.Clauses) == 0 {
			v.add(field+".clauses", "a rule needs at least one clause")
		}
		for j, c := range r.Clauses {
			v.clause(fmt.Sprintf("%s.clauses[%d]", field, j), c, false)
		}
		if r.Weight != nil && (*r.Weight < 0 || *r.Weight > TotalWeight) {
			v.add(field+".weight", "must be between 0 and %d", TotalWeight)
		}
	}
	return v.err()
}

func (v *validator) index(field string, i, n int) {
	if i < 0 || i >= n {
		v.add(field, "variation index %d out of range", i)
	}
}

func (v *validator) serve(field string, s Serve, n int) {
	switch {
	case s.Variation != nil && s.Rollout != nil:
		v.add(field, "set either variation or rollout, not both")
	case s.Variation != nil:
		v.index(field+".variation", *s.Variation, n)
	case s.Rollout != nil:
		if len(s.Rollout.Variations) == 0 {
			v.add(field+".rollout", "needs at least one variation")
		}
		sum := 0
		for i, wv := range s.Rollout.Variations {
			v.index(fmt.Sprintf("%s.rollout.variations[%d].variation", field, i), wv.Variation, n)
			if wv.Weight < 0 {
				v.add(fmt.Sprintf("%s.rollout.variations[%d].weight", field, i), "must be >= 0")
			}
			sum += wv.Weight
		}
		if sum != TotalWeight {
			v.add(field+".rollout", "weights must sum to %d (100%%), got %d", TotalWeight, sum)
		}
	default:
		v.add(field, "set a variation or a rollout")
	}
}

func (v *validator) clause(field string, c Clause, allowSegments bool) {
	if !c.Op.Valid() {
		v.add(field+".op", "unknown operator %q", c.Op)
		return
	}
	if len(c.Values) == 0 {
		v.add(field+".values", "at least one value is required")
	}
	if c.Op == OpSegmentMatch {
		if !allowSegments {
			v.add(field+".op", "segments cannot reference other segments")
		}
		for i, val := range c.Values {
			if s, ok := val.(string); !ok || ValidateKey(s) != nil {
				v.add(fmt.Sprintf("%s.values[%d]", field, i), "must be a segment key")
			}
		}
		return
	}
	if c.Attribute == "" {
		v.add(field+".attribute", "required")
	}
	for i, val := range c.Values {
		vf := fmt.Sprintf("%s.values[%d]", field, i)
		switch c.Op {
		case OpStartsWith, OpEndsWith, OpContains:
			if _, ok := val.(string); !ok {
				v.add(vf, "must be a string")
			}
		case OpMatches:
			s, ok := val.(string)
			if !ok {
				v.add(vf, "must be a string")
			} else if _, err := regexp.Compile(s); err != nil {
				v.add(vf, "invalid regular expression: %v", err)
			}
		case OpLessThan, OpLessEqual, OpGreaterThan, OpGreaterEqual:
			if _, ok := toFloat(val); !ok {
				v.add(vf, "must be a number")
			}
		case OpBefore, OpAfter:
			if _, ok := toMillis(val); !ok {
				v.add(vf, "must be Unix milliseconds or an RFC 3339 timestamp")
			}
		case OpSemverEqual, OpSemverLess, OpSemverGreat:
			s, ok := val.(string)
			if _, valid := parseSemver(s); !ok || !valid {
				v.add(vf, "must be a semantic version")
			}
		case OpIn:
			switch val.(type) {
			case string, float64, bool, int, int64:
			default:
				v.add(vf, "must be a string, number or boolean")
			}
		}
	}
}
