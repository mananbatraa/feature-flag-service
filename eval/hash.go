package eval

import (
	"encoding/binary"
	"math"
	"math/bits"
	"strconv"
)

// murmur3 computes MurmurHash3 x86_32 with seed 0. It is small enough to port
// byte-for-byte to TypeScript, which is the point: SDKs in both languages must
// put a context into the same bucket.
func murmur3(data []byte) uint32 {
	const (
		c1 = 0xcc9e2d51
		c2 = 0x1b873593
	)
	var h uint32
	n := len(data) / 4
	for i := range n {
		k := binary.LittleEndian.Uint32(data[i*4:])
		k *= c1
		k = bits.RotateLeft32(k, 15)
		k *= c2
		h ^= k
		h = bits.RotateLeft32(h, 13)
		h = h*5 + 0xe6546b64
	}
	tail := data[n*4:]
	var k uint32
	switch len(tail) {
	case 3:
		k ^= uint32(tail[2]) << 16
		fallthrough
	case 2:
		k ^= uint32(tail[1]) << 8
		fallthrough
	case 1:
		k ^= uint32(tail[0])
		k *= c1
		k = bits.RotateLeft32(k, 15)
		k *= c2
		h ^= k
	}
	h ^= uint32(len(data))
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	h ^= h >> 16
	return h
}

// bucketValue turns an attribute into the string that is hashed. Strings are
// used as-is and integral numbers in decimal; anything else cannot be bucketed.
func bucketValue(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return strconv.FormatInt(int64(x), 10), true
		}
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case int32:
		return strconv.FormatInt(int64(x), 10), true
	}
	return "", false
}

// Bucket returns the context's bucket in [0, TotalWeight) for a flag or
// segment key and salt: murmur3("<key>.<salt>.<value>") mod 100000. Contexts
// whose bucket-by attribute is missing or not bucketable get bucket 0 and ok
// false.
func Bucket(ctx Context, key, salt, bucketBy string) (int, bool) {
	if bucketBy == "" {
		bucketBy = "key"
	}
	raw, present := ctx.Get(bucketBy)
	if !present {
		return 0, false
	}
	s, ok := bucketValue(raw)
	if !ok {
		return 0, false
	}
	h := murmur3([]byte(key + "." + salt + "." + s))
	return int(h % TotalWeight), true
}
