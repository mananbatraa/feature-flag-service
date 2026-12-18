package eval

import (
	"encoding/json"
	"testing"
)

// FuzzEvaluate feeds arbitrary flag/segment JSON and contexts to the engine:
// it must never panic or loop, and must either return a declared variation
// or an ERROR with no variation.
func FuzzEvaluate(f *testing.F) {
	f.Add([]byte(`{"key":"f","kind":"boolean","variations":[{"value":true},{"value":false}],"enabled":true,"offVariation":1,"fallthrough":{"rollout":{"variations":[{"variation":0,"weight":50000},{"variation":1,"weight":50000}]}},"salt":"s"}`),
		[]byte(`{"key":"s","rules":[{"id":"r","clauses":[{"attribute":"plan","op":"in","values":["pro"]}],"weight":5000}]}`),
		[]byte(`{"key":"u","attributes":{"plan":"pro","age":30,"tags":["a"]}}`))
	f.Add([]byte(`{"key":"f","variations":[{"value":1}],"enabled":true,"rules":[{"id":"x","clauses":[{"attribute":"v","op":"semVerLessThan","values":["1.0.0-rc.1"]},{"op":"segmentMatch","values":["s"]}],"serve":{"variation":0}}],"prerequisites":[{"key":"f","variation":0}]}`),
		[]byte(`{"key":"s","included":["u"]}`),
		[]byte(`{"key":"u","attributes":{"v":"0.9"}}`))
	f.Add([]byte(`{"key":"f","variations":[{"value":"a"}],"enabled":true,"rules":[{"id":"x","clauses":[{"attribute":"d","op":"before","values":["2024-01-01T00:00:00Z"]},{"attribute":"r","op":"matches","values":["^a+$"]}],"serve":{"variation":0}}]}`),
		[]byte(`{}`),
		[]byte(`{"key":"","attributes":{"d":1,"r":"aaa"}}`))
	f.Fuzz(func(t *testing.T, flagJSON, segJSON, ctxJSON []byte) {
		var fl Flag
		var sg Segment
		var ctx Context
		if json.Unmarshal(flagJSON, &fl) != nil || json.Unmarshal(segJSON, &sg) != nil || json.Unmarshal(ctxJSON, &ctx) != nil {
			return
		}
		rs := &Ruleset{Flags: map[string]Flag{fl.Key: fl}, Segments: map[string]Segment{sg.Key: sg}}
		r := Evaluate(rs, fl.Key, ctx)
		if r.Variation == nil {
			if r.Reason.Kind != ReasonError || r.Value != nil {
				t.Fatalf("no variation without an error: %+v", r)
			}
			return
		}
		if *r.Variation < 0 || *r.Variation >= len(fl.Variations) {
			t.Fatalf("variation %d out of range", *r.Variation)
		}
		_ = ValidateFlag(&fl)
		_ = ValidateSegment(&sg)
	})
}
