package native

import (
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Validate the supported JSON Schema subset before showing an approval.
// An unsupported constraint must never silently turn into a broader grant.
func validArgument(schema M, arg any, depth int) bool {
	if depth > 12 {
		return false
	}
	for key := range schema {
		switch key {
		case "$schema",
			"type",
			"title",
			"description",
			"default",
			"examples",
			"enum",
			"const",
			"properties",
			"required",
			"additionalProperties",
			"items",
			"minItems",
			"maxItems",
			"minimum",
			"maximum",
			"minLength",
			"maxLength",
			"pattern":
		default:
			return false
		}
	}
	if vals, ok := schema["enum"]; ok &&
		!slices.ContainsFunc(list(vals), func(v any) bool { return reflect.DeepEqual(v, arg) }) {
		return false
	}
	if val, ok := schema["const"]; ok && !reflect.DeepEqual(val, arg) {
		return false
	}
	within := func(n float64, a, b string) bool {
		if v, ok := schema[a]; ok {
			f, ok := v.(float64)
			if !ok || n < f {
				return false
			}
		}
		if v, ok := schema[b]; ok {
			f, ok := v.(float64)
			if !ok || n > f {
				return false
			}
		}
		return true
	}
	switch v := arg.(type) {
	case M:
		if schema["type"] != "object" {
			return false
		}
		required := list(schema["required"])
		if schema["required"] != nil && required == nil {
			return false
		}
		for _, key := range required {
			name, ok := key.(string)
			if !ok {
				return false
			}
			if _, ok = v[name]; !ok {
				return false
			}
		}
		props := obj(schema["properties"])
		for k, val := range v {
			if !validArgument(obj(props[k]), val, depth+1) {
				return false
			}
		}
		return true
	case []any:
		if schema["type"] != "array" || !within(float64(len(v)), "minItems", "maxItems") {
			return false
		}
		for _, item := range v {
			if !validArgument(obj(schema["items"]), item, depth+1) {
				return false
			}
		}
		return true
	case string:
		if schema["type"] != "string" || !within(float64(utf8.RuneCountInString(v)), "minLength", "maxLength") {
			return false
		}
		if schema["pattern"] != nil {
			pattern, ok := schema["pattern"].(string)
			matches, e := regexp.MatchString(pattern, v)
			return ok && e == nil && matches
		}
		return true
	case float64:
		return (schema["type"] == "number" || schema["type"] == "integer" && math.Trunc(v) == v) && within(v, "minimum", "maximum")
	case bool:
		return schema["type"] == "boolean"
	case nil:
		return schema["type"] == "null"
	}
	return false
}
func (t toolSpec) accepts(args M) bool {
	if strings.HasPrefix(t.source, "bqm-") {
		return validConnectorArgs(t.schema, args)
	}
	return validArgument(t.schema, args, 0)
}
