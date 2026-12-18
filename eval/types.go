// Package eval holds the flag data model and the deterministic evaluation
// engine shared by the server (for its /evaluate endpoints) and the Go SDK
// (for local evaluation). The TypeScript SDK ports the same algorithm; both
// implementations are checked against testdata/eval-vectors.json.
package eval

import (
	"encoding/json"
)

// TotalWeight is the sum of all rollout weights: weights are expressed in
// thousandths of a percent, so 100000 means 100% and 1 means 0.001%.
const TotalWeight = 100000

// Kind is the type of a flag's variation values.
type Kind string

// Flag kinds.
const (
	KindBoolean Kind = "boolean"
	KindString  Kind = "string"
	KindNumber  Kind = "number"
	KindJSON    Kind = "json"
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	switch k {
	case KindBoolean, KindString, KindNumber, KindJSON:
		return true
	}
	return false
}

// Variation is one possible value of a flag.
type Variation struct {
	Value       json.RawMessage `json:"value"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
}

// Flag is everything needed to evaluate one flag in one environment: the
// environment-independent definition (key, kind, variations) merged with that
// environment's targeting configuration.
type Flag struct {
	Key           string         `json:"key"`
	Kind          Kind           `json:"kind"`
	Variations    []Variation    `json:"variations"`
	Enabled       bool           `json:"enabled"`
	OffVariation  int            `json:"offVariation"`
	Fallthrough   Serve          `json:"fallthrough"`
	Targets       []Target       `json:"targets,omitempty"`
	Rules         []Rule         `json:"rules,omitempty"`
	Prerequisites []Prerequisite `json:"prerequisites,omitempty"`
	Salt          string         `json:"salt"`
	Version       int64          `json:"version"`
	Archived      bool           `json:"archived,omitempty"`
}

// Serve says which variation to serve: either a fixed variation or a
// percentage rollout. Exactly one of the two must be set.
type Serve struct {
	Variation *int     `json:"variation,omitempty"`
	Rollout   *Rollout `json:"rollout,omitempty"`
}

// Rollout splits contexts between variations by a deterministic hash.
type Rollout struct {
	// BucketBy is the context attribute hashed to pick a bucket; "key" by default.
	BucketBy   string              `json:"bucketBy,omitempty"`
	Variations []WeightedVariation `json:"variations"`
}

// WeightedVariation is one slice of a rollout.
type WeightedVariation struct {
	Variation int `json:"variation"`
	Weight    int `json:"weight"`
}

// Target serves a variation to an explicit list of context keys.
type Target struct {
	Variation int      `json:"variation"`
	Values    []string `json:"values"`
}

// Rule serves a variation to contexts that match all of its clauses.
type Rule struct {
	ID          string   `json:"id"`
	Description string   `json:"description,omitempty"`
	Clauses     []Clause `json:"clauses"`
	Serve       Serve    `json:"serve"`
}

// Prerequisite requires another flag to be on and serve a given variation.
type Prerequisite struct {
	Key       string `json:"key"`
	Variation int    `json:"variation"`
}

// Op is a clause operator.
type Op string

// Clause operators.
const (
	OpIn           Op = "in"
	OpStartsWith   Op = "startsWith"
	OpEndsWith     Op = "endsWith"
	OpContains     Op = "contains"
	OpMatches      Op = "matches"
	OpLessThan     Op = "lessThan"
	OpLessEqual    Op = "lessThanOrEqual"
	OpGreaterThan  Op = "greaterThan"
	OpGreaterEqual Op = "greaterThanOrEqual"
	OpBefore       Op = "before"
	OpAfter        Op = "after"
	OpSemverEqual  Op = "semVerEqual"
	OpSemverLess   Op = "semVerLessThan"
	OpSemverGreat  Op = "semVerGreaterThan"
	OpSegmentMatch Op = "segmentMatch"
)

// Ops lists every supported operator.
var Ops = []Op{
	OpIn, OpStartsWith, OpEndsWith, OpContains, OpMatches,
	OpLessThan, OpLessEqual, OpGreaterThan, OpGreaterEqual,
	OpBefore, OpAfter, OpSemverEqual, OpSemverLess, OpSemverGreat, OpSegmentMatch,
}

// Valid reports whether o is a known operator.
func (o Op) Valid() bool {
	for _, k := range Ops {
		if o == k {
			return true
		}
	}
	return false
}

// Clause tests one context attribute against a list of values; it matches if
// any value matches (OR). Negate inverts the result, except that a missing
// attribute never matches.
type Clause struct {
	Attribute string `json:"attribute,omitempty"`
	Op        Op     `json:"op"`
	Values    []any  `json:"values"`
	Negate    bool   `json:"negate,omitempty"`
}

// Segment is a reusable, per-environment group of contexts.
type Segment struct {
	Key         string        `json:"key"`
	Name        string        `json:"name,omitempty"`
	Description string        `json:"description,omitempty"`
	Included    []string      `json:"included,omitempty"`
	Excluded    []string      `json:"excluded,omitempty"`
	Rules       []SegmentRule `json:"rules,omitempty"`
	Salt        string        `json:"salt"`
	Version     int64         `json:"version"`
}

// SegmentRule includes contexts that match all clauses and, if Weight is set,
// fall into the first Weight/100000 of the hash space.
type SegmentRule struct {
	ID       string   `json:"id"`
	Clauses  []Clause `json:"clauses"`
	Weight   *int     `json:"weight,omitempty"`
	BucketBy string   `json:"bucketBy,omitempty"`
}

// Ruleset is a full snapshot of one environment, as served to SDKs.
type Ruleset struct {
	Environment string             `json:"environment"`
	Version     int64              `json:"version"`
	Flags       map[string]Flag    `json:"flags"`
	Segments    map[string]Segment `json:"segments"`
}

// Context is the subject a flag is evaluated for (a user, device, org, ...).
type Context struct {
	Key        string         `json:"key"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

// Get returns an attribute; "key" is the context key.
func (c Context) Get(attr string) (any, bool) {
	if attr == "key" {
		return c.Key, c.Key != ""
	}
	v, ok := c.Attributes[attr]
	if v == nil {
		return nil, false
	}
	return v, ok
}

// ReasonKind explains why a value was served.
type ReasonKind string

// Reason kinds.
const (
	ReasonOff                ReasonKind = "OFF"
	ReasonTargetMatch        ReasonKind = "TARGET_MATCH"
	ReasonRuleMatch          ReasonKind = "RULE_MATCH"
	ReasonFallthrough        ReasonKind = "FALLTHROUGH"
	ReasonPrerequisiteFailed ReasonKind = "PREREQUISITE_FAILED"
	ReasonError              ReasonKind = "ERROR"
)

// ErrorKind classifies evaluation errors.
type ErrorKind string

// Error kinds.
const (
	ErrFlagNotFound  ErrorKind = "FLAG_NOT_FOUND"
	ErrMalformedFlag ErrorKind = "MALFORMED_FLAG"
	ErrWrongType     ErrorKind = "WRONG_TYPE"
	ErrNotReady      ErrorKind = "CLIENT_NOT_READY"
)

// Reason is the explanation attached to an evaluation result.
type Reason struct {
	Kind            ReasonKind `json:"kind"`
	RuleIndex       *int       `json:"ruleIndex,omitempty"`
	RuleID          string     `json:"ruleId,omitempty"`
	PrerequisiteKey string     `json:"prerequisiteKey,omitempty"`
	InRollout       bool       `json:"inRollout,omitempty"`
	ErrorKind       ErrorKind  `json:"errorKind,omitempty"`
}

// Result is the outcome of evaluating a flag. Variation is nil (and Value is
// nil) when the evaluation failed; callers then serve their default.
type Result struct {
	Value     json.RawMessage `json:"value"`
	Variation *int            `json:"variation"`
	Reason    Reason          `json:"reason"`
}
