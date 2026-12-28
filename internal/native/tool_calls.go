package native

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tailscale/hujson"
)

var errToolArguments = errors.New("工具参数不符合已授权的 JSON Schema")

type toolInvocation struct {
	spec        toolSpec
	id          string
	args        M
	fingerprint [32]byte
	repaired    bool
}

// Only syntax can be repaired. Never guess a tool, a missing field, a path
// or a data type. Validate the final object before the user sees a proposal.
func toolArguments(raw string, heal bool) (M, bool, error) {
	text := strings.TrimSpace(raw)
	if len(text) > 32768 {
		return nil, false, errToolArguments
	}
	repaired := false
	if heal {
		if strings.HasPrefix(text, "\"") {
			var inner string
			if json.Unmarshal([]byte(text), &inner) != nil {
				return nil, false, errToolArguments
			}
			text = strings.TrimSpace(inner)
			repaired = true
		}
		const fence = "\x60\x60\x60"
		if strings.HasPrefix(text, fence) && strings.HasSuffix(text, fence) {
			first, body, ok := strings.Cut(text, "\n")
			lang := strings.TrimSpace(strings.ToLower(first))
			if !ok || lang != fence && lang != fence+"json" {
				return nil, false, errToolArguments
			}
			text = strings.TrimSpace(strings.TrimSuffix(body, fence))
			repaired = true
		}
	}
	value, err := hujson.Parse([]byte(text))
	if err != nil {
		return nil, false, errToolArguments
	}
	if !value.IsStandard() {
		if !heal {
			return nil, false, errToolArguments
		}
		value.Standardize()
		repaired = true
	}
	// Ambiguous duplicate keys are rejected even if the last value would
	// satisfy the tool's schema.
	for v := range value.All() {
		if o, ok := v.Value.(*hujson.Object); ok {
			seen := map[string]bool{}
			for _, entry := range o.Members {
				k := entry.Name.Value.(hujson.Literal).String()
				if seen[k] {
					return nil, false, errToolArguments
				}
				seen[k] = true
			}
		}
	}
	var args M
	if json.Unmarshal(value.Pack(), &args) != nil || args == nil {
		return nil, false, errToolArguments
	}
	return args, repaired, nil
}

// Validate a whole response before executing its first call. This also
// prevents retrying a response that already made partial side effects.
func planCalls(raw []any, tools map[string]toolSpec, seen map[string]bool, heal bool) ([]toolInvocation, error) {
	proposed := make([]toolInvocation, len(raw))
	ids := make(map[string]bool, len(raw))
	for i, v := range raw {
		call := obj(v)
		id := str(call, "id")
		if id == "" {
			id = randomID()
			call["id"] = id
		}
		spec, ok := tools[str(obj(call["function"]), "name")]
		if !ok || len(id) > 256 || ids[id] || seen[id] {
			return nil, noAccess
		}
		ids[id] = true
		proposed[i].id = id
		proposed[i].spec = spec
	}
	for i, v := range raw {
		spec := proposed[i].spec
		f := obj(obj(v)["function"])
		args, repaired, e := toolArguments(str(f, "arguments"), heal)
		if e != nil || !spec.accepts(args) {
			return nil, errToolArguments
		}
		canonical := encode(args)
		if repaired {
			f["arguments"] = canonical
		}
		proposed[i].args = args
		proposed[i].repaired = repaired
		proposed[i].fingerprint = sha256.Sum256([]byte(spec.name + "\x00" + canonical))
	}
	for id := range ids {
		seen[id] = true
	}
	return proposed, nil
}
