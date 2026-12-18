package eval

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

// rfc3339 is the strict timestamp shape accepted by before/after. The
// TypeScript SDK uses the same pattern so both SDKs agree on what parses.
var rfc3339 = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)

var regexCache sync.Map // pattern -> *regexp.Regexp (nil if invalid)

func compileCached(pattern string) *regexp.Regexp {
	if re, ok := regexCache.Load(pattern); ok {
		return re.(*regexp.Regexp)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	regexCache.Store(pattern, re)
	return re
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint64:
		return float64(x), true
	case uint32:
		return float64(x), true
	}
	return 0, false
}

// toMillis reads a timestamp as Unix milliseconds: a number is taken as
// milliseconds, a string must be RFC 3339.
func toMillis(v any) (int64, bool) {
	if f, ok := toFloat(v); ok {
		return int64(f), true
	}
	s, ok := v.(string)
	if !ok || !rfc3339.MatchString(s) {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

func equal(a, b any) bool {
	if fa, ok := toFloat(a); ok {
		fb, ok := toFloat(b)
		return ok && fa == fb
	}
	switch x := a.(type) {
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	return false
}

// matchOne applies a non-segment operator to one attribute value and one
// clause value.
func matchOne(op Op, attr, want any) bool {
	switch op {
	case OpIn:
		return equal(attr, want)
	case OpStartsWith, OpEndsWith, OpContains, OpMatches:
		a, ok1 := attr.(string)
		w, ok2 := want.(string)
		if !ok1 || !ok2 {
			return false
		}
		switch op {
		case OpStartsWith:
			return strings.HasPrefix(a, w)
		case OpEndsWith:
			return strings.HasSuffix(a, w)
		case OpContains:
			return strings.Contains(a, w)
		default:
			re := compileCached(w)
			return re != nil && re.MatchString(a)
		}
	case OpLessThan, OpLessEqual, OpGreaterThan, OpGreaterEqual:
		a, ok1 := toFloat(attr)
		w, ok2 := toFloat(want)
		if !ok1 || !ok2 {
			return false
		}
		switch op {
		case OpLessThan:
			return a < w
		case OpLessEqual:
			return a <= w
		case OpGreaterThan:
			return a > w
		default:
			return a >= w
		}
	case OpBefore, OpAfter:
		a, ok1 := toMillis(attr)
		w, ok2 := toMillis(want)
		if !ok1 || !ok2 {
			return false
		}
		if op == OpBefore {
			return a < w
		}
		return a > w
	case OpSemverEqual, OpSemverLess, OpSemverGreat:
		as, ok1 := attr.(string)
		ws, ok2 := want.(string)
		if !ok1 || !ok2 {
			return false
		}
		a, ok1 := parseSemver(as)
		w, ok2 := parseSemver(ws)
		if !ok1 || !ok2 {
			return false
		}
		c := a.compare(w)
		switch op {
		case OpSemverEqual:
			return c == 0
		case OpSemverLess:
			return c < 0
		default:
			return c > 0
		}
	}
	return false
}
