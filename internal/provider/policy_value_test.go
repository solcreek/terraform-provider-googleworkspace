// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"slices"
	"testing"
)

func mustDecode(t *testing.T, s string) map[string]any {
	t.Helper()
	v, err := decodeObject(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestProject(t *testing.T) {
	for name, tc := range map[string]struct{ managed, remote, want string }{
		"added by Google":        {`{"a":1}`, `{"a":1,"createTime":"x"}`, `{"a":1}`},
		"added inside a list":    {`{"l":[{"a":1}]}`, `{"l":[{"a":1,"b":2}]}`, `{"l":[{"a":1}]}`},
		"changed":                {`{"a":{"b":1}}`, `{"a":{"b":2,"c":3}}`, `{"a":{"b":2}}`},
		"zero left out":          {`{"a":1,"b":false,"c":"","d":[],"e":{"f":0}}`, `{"a":1}`, `{"a":1,"b":false,"c":"","d":[],"e":{"f":0}}`},
		"non-zero removed":       {`{"a":1,"b":true}`, `{"a":1}`, `{"a":1}`},
		"list got longer":        {`{"l":["a"]}`, `{"l":["a","b"]}`, `{"l":["a","b"]}`},
		"int64 as a string":      {`{"a":9007199254740993}`, `{"a":"9007199254740993"}`, `{"a":9007199254740993}`},
		"different kind":         {`{"a":{"b":1}}`, `{"a":"x"}`, `{"a":"x"}`},
		"large number, off by 1": {`{"a":9007199254740993}`, `{"a":9007199254740992}`, `{"a":9007199254740992}`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := encode(project(mustDecode(t, tc.managed), mustDecode(t, tc.remote))); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLeftovers(t *testing.T) {
	got := leftovers(
		mustDecode(t, `{"a":1,"b":2,"c":{"d":1,"e":1},"f":"","g":3}`),
		mustDecode(t, `{"a":1,"c":{"d":1}}`),
		mustDecode(t, `{"a":1,"b":2,"c":{"d":1,"e":1},"f":"","g":4}`), "")
	if want := []string{"b", "c.e"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
