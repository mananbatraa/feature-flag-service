package eval

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"testing"
)

var update = flag.Bool("update", false, "regenerate testdata/bucket-vectors.json")

type vectorFile struct {
	Murmur3 []struct {
		Input string `json:"input"`
		Hash  uint32 `json:"hash"`
	} `json:"murmur3"`
	Ruleset Ruleset `json:"ruleset"`
	Cases   []struct {
		Name    string          `json:"name"`
		Flag    string          `json:"flag"`
		Context Context         `json:"context"`
		Expect  json.RawMessage `json:"expect"`
	} `json:"cases"`
}

type bucketVector struct {
	Key      string  `json:"key"`
	Salt     string  `json:"salt"`
	BucketBy string  `json:"bucketBy,omitempty"`
	Context  Context `json:"context"`
	Bucket   int     `json:"bucket"`
	OK       bool    `json:"ok"`
}

func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestVectors(t *testing.T) {
	raw, err := os.ReadFile("../testdata/eval-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vf vectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatal(err)
	}
	for _, m := range vf.Murmur3 {
		if got := murmur3([]byte(m.Input)); got != m.Hash {
			t.Errorf("murmur3(%q) = %d, want %d", m.Input, got, m.Hash)
		}
	}
	if len(vf.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vf.Cases {
		t.Run(c.Name, func(t *testing.T) {
			got := normalize(t, Evaluate(&vf.Ruleset, c.Flag, c.Context))
			var want any
			if err := json.Unmarshal(c.Expect, &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got  %v\nwant %v", got, want)
			}
		})
	}
}

func generateBucketVectors() []bucketVector {
	var out []bucketVector
	add := func(key, salt, by string, ctx Context) {
		b, ok := Bucket(ctx, key, salt, by)
		out = append(out, bucketVector{Key: key, Salt: salt, BucketBy: by, Context: ctx, Bucket: b, OK: ok})
	}
	for i := range 40 {
		add("checkout", "s1", "", Context{Key: fmt.Sprintf("user-%d", i)})
	}
	for i := range 10 {
		add("new-ui", "8f2c", "orgId", Context{Key: "u", Attributes: map[string]any{"orgId": float64(1000 + i)}})
	}
	add("unicode", "ß", "", Context{Key: "日本語-ключ-🚀"})
	add("negative", "n", "n", Context{Key: "u", Attributes: map[string]any{"n": float64(-42)}})
	add("fraction", "f", "n", Context{Key: "u", Attributes: map[string]any{"n": 1.5}})
	add("bool", "b", "flag", Context{Key: "u", Attributes: map[string]any{"flag": true}})
	add("missing", "m", "nope", Context{Key: "u"})
	add("empty-key", "e", "", Context{})
	return out
}

func TestBucketVectors(t *testing.T) {
	const path = "../testdata/bucket-vectors.json"
	gen := generateBucketVectors()
	if *update {
		b, err := json.MarshalIndent(gen, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want []bucketVector
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalize(t, gen), normalize(t, want)) {
		t.Fatal("bucket vectors changed: hashing is a compatibility contract with every SDK; if this is intended, rerun with -update")
	}
}
