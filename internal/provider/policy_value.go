// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// decodeObject parses a JSON object, keeping numbers exact.
func decodeObject(s string) (map[string]any, error) {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var out map[string]any
	if err := d.Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("expected a JSON object, got null")
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON object")
	}
	return out, nil
}

// encode writes JSON like Terraform's jsonencode: sorted keys, no spaces,
// with <, > and & escaped.
func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // v came out of a JSON decoder
	}
	return string(b)
}

// project reduces what Google returns to what the configuration manages.
// Google adds fields of its own to a setting (timestamps, defaults), and
// leaves out fields that hold their zero value; neither is drift.
func project(managed, remote any) any {
	switch managed := managed.(type) {
	case map[string]any:
		remote, ok := remote.(map[string]any)
		if !ok {
			break
		}
		out := make(map[string]any, len(managed))
		for k, v := range managed {
			if r, ok := remote[k]; ok {
				out[k] = project(v, r)
			} else if isZero(v) {
				out[k] = v
			}
		}
		return out
	case []any:
		remote, ok := remote.([]any)
		if !ok || len(remote) != len(managed) {
			break
		}
		out := make([]any, len(managed))
		for i := range managed {
			out[i] = project(managed[i], remote[i])
		}
		return out
	case json.Number:
		// Protocol buffers spell a 64-bit integer as a string.
		if fmt.Sprint(remote) == managed.String() {
			return managed
		}
	case string:
		if n, ok := remote.(json.Number); ok && n.String() == managed {
			return managed
		}
	}
	return remote
}

func isZero(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return v == ""
	case json.Number:
		return v.String() == "0"
	case []any:
		return len(v) == 0
	case map[string]any:
		for _, x := range v {
			if !isZero(x) {
				return false
			}
		}
		return true
	}
	return false
}

// leftovers lists the fields that the configuration dropped, but that Google
// still holds unchanged: whether a patch merges or replaces is not documented.
func leftovers(before, after, remote map[string]any, prefix string) []string {
	var out []string
	for k, old := range before {
		now, kept := remote[k]
		if !kept {
			continue
		}
		next, managed := after[k]
		if !managed {
			if !isZero(old) && encode(project(old, now)) == encode(old) {
				out = append(out, prefix+k)
			}
			continue
		}
		oldMap, ok1 := old.(map[string]any)
		nextMap, ok2 := next.(map[string]any)
		nowMap, ok3 := now.(map[string]any)
		if ok1 && ok2 && ok3 {
			out = append(out, leftovers(oldMap, nextMap, nowMap, prefix+k+".")...)
		}
	}
	slices.Sort(out)
	return out
}

type jsonObjectValidator struct{}

func (jsonObjectValidator) Description(context.Context) string { return "must be a JSON object" }
func (v jsonObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (jsonObjectValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := decodeObject(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON object", "Use jsonencode({ ... }): "+err.Error())
	}
}
