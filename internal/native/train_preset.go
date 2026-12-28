package native

import (
	"encoding/json"
	"errors"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

var invalidPreset = errors.New("请提供单个训练配置，使用字符串键和普通数值、文本、布尔值或列表")

// Reject YAML extensions and aliases: presets only contain the JSON-compatible
// training form and never convey credentials, execution grants or action IDs.
func validatePresetNode(n *yaml.Node, depth int) error {
	if depth > 40 || n.Anchor != "" || n.Alias != nil || n.Style&yaml.TaggedStyle != 0 {
		return invalidPreset
	}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.ShortTag() != "!!str" || k.Value == "__proto__" || k.Value == "constructor" || k.Value == "prototype" {
				return invalidPreset
			}
		}
	case yaml.SequenceNode:
	case yaml.ScalarNode:
		switch n.ShortTag() {
		case "!!bool", "!!int", "!!float", "!!null", "!!str":
		default:
			return invalidPreset
		}
	default:
		return invalidPreset
	}
	for _, v := range n.Content {
		if e := validatePresetNode(v, depth+1); e != nil {
			return e
		}
	}
	return nil
}

func trainingPreset(m M) (M, error) {
	var config M
	if raw, ok := m["yaml"].(string); ok {
		if len(raw) > 1<<20 {
			return nil, errors.New("预设文件不能超过 1 MiB")
		}
		d := yaml.NewDecoder(strings.NewReader(raw))
		var doc yaml.Node
		if d.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode ||
			d.Decode(new(yaml.Node)) != io.EOF {
			return nil, invalidPreset
		}
		if e := validatePresetNode(doc.Content[0], 0); e != nil {
			return nil, e
		}
		if e := doc.Decode(&config); e != nil {
			return nil, invalidPreset
		}
	} else {
		config = obj(m["config"])
	}
	// Normalize numbers and reject non-finite values before returning JSON.
	raw, e := json.Marshal(config)
	if e != nil || len(raw) > 1<<20 || len(config) == 0 {
		return nil, invalidPreset
	}
	config = nil
	if json.Unmarshal(raw, &config) != nil {
		return nil, invalidPreset
	}
	config = safeTrainingConfig(config)
	for _, key := range []string{"resume_from_checkpoint", "resumed_from_job_id", "op_id", "release_models"} {
		delete(config, key)
	}
	b, e := yaml.Marshal(config)
	if e != nil {
		return nil, e
	}
	return M{"config": config, "yaml": string(b)}, nil
}
