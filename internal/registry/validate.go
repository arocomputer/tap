package registry

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/arocomputer/tap/internal/wire"
	"github.com/google/jsonschema-go/jsonschema"
)

// Validate holds a JSON object of arguments against a tool's input schema. It fetches no
// schema from anywhere, changes no value, and names what is wrong by path without repeating
// what the agent sent.
func Validate(schema any, args json.RawMessage) error {
	b, err := wire.JSON(schema)
	var s jsonschema.Schema
	if err != nil || json.Unmarshal(b, &s) != nil {
		return fail("schema_unavailable", "the tool's input schema is malformed", "Only its server can fix that.")
	}
	switch strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s.Schema, "https://"), "http://"), "#") {
	case "", "json-schema.org/draft/2020-12/schema", "json-schema.org/draft-07/schema":
	default:
		return fail("schema_unavailable", "the tool's input schema uses a draft tap does not know", "tap reads draft-07 and draft 2020-12.")
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		return fail("schema_unavailable", "the tool's input schema refers to something outside itself", "tap does not fetch schemas; its server must include them.")
	}
	var values any
	if json.Unmarshal(args, &values) != nil {
		return fail("invalid_arguments", "the arguments are not JSON", "")
	}
	if _, ok := values.(map[string]any); !ok {
		return fail("invalid_arguments", "the arguments must be a JSON object", "")
	}
	if resolved.Validate(values) != nil {
		message := diagnose(&s, values, "")
		if message == "" {
			message = "the arguments do not fit the tool's input schema"
		}
		return fail("invalid_arguments", message, "")
	}
	return nil
}

// diagnose finds the first common mistake and names it by JSON Pointer. It gives nothing for
// a mistake only the whole schema explains.
func diagnose(s *jsonschema.Schema, v any, at string) string {
	if s == nil {
		return ""
	}
	label := at
	if label == "" {
		label = "/"
	}
	kind := "null"
	switch x := v.(type) {
	case map[string]any:
		kind = "object"
	case []any:
		kind = "array"
	case string:
		kind = "string"
	case bool:
		kind = "boolean"
	case float64:
		kind = "number"
		if x == float64(int64(x)) {
			kind = "integer"
		}
	}
	if s.Type != "" && kind != s.Type && !(s.Type == "number" && kind == "integer") {
		return fmt.Sprintf("%s: expected %s, received %s", label, s.Type, kind)
	}
	if s.Enum != nil && !slices.ContainsFunc(s.Enum, func(e any) bool { return reflect.DeepEqual(e, v) }) {
		b, _ := json.Marshal(s.Enum)
		return fmt.Sprintf("%s: expected one of %s", label, b)
	}
	child := func(key string) string {
		return at + "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	}
	if o, ok := v.(map[string]any); ok {
		for _, key := range s.Required {
			if _, ok := o[key]; !ok {
				return child(key) + ": required field is missing"
			}
		}
		for _, key := range slices.Sorted(maps.Keys(o)) {
			if property, ok := s.Properties[key]; ok {
				if message := diagnose(property, o[key], child(key)); message != "" {
					return message
				}
			} else if s.AdditionalProperties != nil && s.AdditionalProperties.Not != nil {
				return child(key) + ": there is no such field"
			}
		}
	}
	if list, ok := v.([]any); ok {
		for i, x := range list {
			if message := diagnose(s.Items, x, fmt.Sprintf("%s/%d", at, i)); message != "" {
				return message
			}
		}
	}
	return ""
}
