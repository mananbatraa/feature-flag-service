package ffclient

import "github.com/mananbatraa/feature-flag-service/eval"

// NewCountingForTest is NewFromRuleset plus usage counting (never reported).
func NewCountingForTest(rs *eval.Ruleset) *Client {
	c := NewFromRuleset(rs)
	c.usage = newUsageCounter()
	return c
}
